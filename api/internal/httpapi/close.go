package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"sync"

	"opsvision/internal/auth"
	"opsvision/internal/closing"
	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

const closeAssignRetries = 3

const closeSizeLimit = "this would make the close config larger than its size limit"

type closeIndex struct {
	cfg domain.CloseConfig
	dir closing.Directory
	cal period.Calendar
}

// closeConfig returns the scorecard's stored close config, or the empty
// revision 0 config when none was ever stored.
func (s *Server) closeConfig(ctx context.Context, tenantID, scorecardID string) (domain.CloseConfig, error) {
	cfg, err := s.store.GetCloseConfig(ctx, tenantID, scorecardID)
	if errors.Is(err, store.ErrNotFound) {
		return domain.CloseConfig{ScorecardID: scorecardID}, nil
	}
	return cfg, err
}

// loadCloseIndex loads what resolving owners and due dates for p needs.
// Owner names fall back to member emails only for tenant admins, who alone
// may list members.
func (s *Server) loadCloseIndex(ctx context.Context, p auth.Principal, scorecardID string) (closeIndex, error) {
	tenant := *p.Tenant
	cfg, err := s.closeConfig(ctx, tenant.ID, scorecardID)
	if err != nil {
		return closeIndex{}, err
	}
	ms, err := s.store.ListMemberships(ctx, tenant.ID)
	if err != nil {
		return closeIndex{}, err
	}
	emails := auth.Can(p, auth.ActionTenantAdmin, auth.Resource{}, nil, period.Period{})
	return closeIndex{cfg: cfg, dir: closing.NewDirectory(ms, emails), cal: s.calendar(tenant)}, nil
}

// startCloseIndex runs loadCloseIndex in the background, so its reads
// overlap the caller's other loading, and returns a func that waits for it.
func (s *Server) startCloseIndex(ctx context.Context, p auth.Principal, scorecardID string) func() (closeIndex, error) {
	type result struct {
		ci  closeIndex
		err error
	}
	ch := make(chan result, 1)
	go func() {
		ci, err := s.loadCloseIndex(ctx, p, scorecardID)
		ch <- result{ci, err}
	}()
	return sync.OnceValues(func() (closeIndex, error) {
		r := <-ch
		return r.ci, r.err
	})
}

// awaitCloseIndex waits for wait. A failed load is logged and reported as
// not ok, so the caller serves its page without owners and due dates; only
// the caller's own cancellation is an error.
func awaitCloseIndex(ctx context.Context, wait func() (closeIndex, error), p auth.Principal, scorecardID string) (closeIndex, bool, error) {
	ci, err := wait()
	if err == nil {
		return ci, true, nil
	}
	if ctx.Err() != nil {
		return closeIndex{}, false, ctx.Err()
	}
	slog.Warn("httpapi: owners and due dates could not be loaded", "tenant", p.Tenant.ID, "scorecard", scorecardID, "err", err)
	return closeIndex{}, false, nil
}

func (ci closeIndex) resolve(m domain.Metric, subjectID string, month period.Period) (closing.Assignment, bool) {
	return closing.Resolve(ci.cfg, ci.dir, ci.cal, m, subjectID, month)
}

func apiOwner(o closing.Owner) OwnerRef {
	if o.State == closing.OwnerActive {
		return OwnerRef{UserId: o.UserID, Name: o.Name, State: OwnerStateActive}
	}
	return OwnerRef{UserId: o.UserID, State: OwnerStateFormer}
}

func apiDueRule(r domain.DueRule) *DueRule {
	if r.IsZero() {
		return nil
	}
	return &DueRule{Kind: DueRuleKind(r.Kind), Days: r.Days}
}

type closeFilter struct {
	metric        func(key string) bool
	subject       func(subjectID, key string) bool
	showUpdatedBy bool
}

var adminCloseView = closeFilter{
	metric:        func(string) bool { return true },
	subject:       func(string, string) bool { return true },
	showUpdatedBy: true,
}

func apiCloseConfig(cfg domain.CloseConfig, dir closing.Directory, f closeFilter) CloseConfig {
	out := CloseConfig{DueRule: apiDueRule(cfg.Due), Metrics: []MetricCloseConfig{}, Revision: cfg.Revision}
	if cfg.UpdatedBy != "" && f.showUpdatedBy {
		by := cfg.UpdatedBy
		out.UpdatedBy = &by
	}
	if !cfg.UpdatedAt.IsZero() {
		at := cfg.UpdatedAt
		out.UpdatedAt = &at
	}
	keys := make([]string, 0, len(cfg.Metrics))
	for k := range cfg.Metrics {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		mc := cfg.Metrics[k]
		row := MetricCloseConfig{MetricKey: k, SubjectOwners: []SubjectOwner{}}
		if f.metric(k) {
			row.DueRule = apiDueRule(mc.Due)
			if mc.Owner != "" {
				o := apiOwner(dir.Owner(mc.Owner))
				row.Owner = &o
			}
		}
		subjects := make([]string, 0, len(mc.BySubject))
		for sub := range mc.BySubject {
			if f.subject(sub, k) {
				subjects = append(subjects, sub)
			}
		}
		sort.Strings(subjects)
		for _, sub := range subjects {
			row.SubjectOwners = append(row.SubjectOwners, SubjectOwner{SubjectId: sub, Owner: apiOwner(dir.Owner(mc.BySubject[sub]))})
		}
		if row.DueRule == nil && row.Owner == nil && len(row.SubjectOwners) == 0 {
			continue
		}
		out.Metrics = append(out.Metrics, row)
	}
	return out
}

func readFilter(p auth.Principal, in *engine.Input, month period.Period) closeFilter {
	acc := newAccess(p, in)
	readable := map[string]bool{}
	if vi, ok := newVersionLookup(in).at(month); ok {
		subjects := entrySubjects(in, month)
		for _, m := range vi.v.Content.Metrics {
			readable[m.Key] = slices.ContainsFunc(subjects, func(sub entrySubject) bool {
				return sub.reports(m) && acc.canRead(sub.id, []string{m.Key}, month)
			})
		}
	}
	return closeFilter{
		metric:  func(k string) bool { return readable[k] },
		subject: func(sub, k string) bool { return readable[k] && acc.canRead(sub, []string{k}, month) },
	}
}

// GetCloseConfig returns a scorecard's owners and due rules, filtered to
// what the caller may read.
func (s *Server) GetCloseConfig(ctx context.Context, req GetCloseConfigRequestObject) (GetCloseConfigResponseObject, error) {
	p, err := member(ctx)
	if err != nil {
		return nil, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return nil, err
	}
	admin := p.Membership.Role == domain.RoleAdmin
	waitClose := s.startCloseIndex(ctx, p, sc.ID)
	var in *engine.Input
	if !admin {
		if in, err = s.loadInput(ctx, *p.Tenant, sc.ID, nil); err != nil {
			return nil, err
		}
	}
	ci, err := waitClose()
	if err != nil {
		return nil, err
	}
	f := adminCloseView
	if !admin {
		f = readFilter(p, in, ci.cal.MonthOf(s.now()))
	}
	return GetCloseConfig200JSONResponse(apiCloseConfig(ci.cfg, ci.dir, f)), nil
}

func checkDueRule(pr *problems, path string, r DueRule) domain.DueRule {
	d := domain.DueRule{Kind: domain.DueRuleKind(r.Kind), Days: r.Days}
	for _, fp := range d.Problems() {
		pr.add(path+"."+fp.Field, "%s", fp.Message)
	}
	return d
}

// validClose refuses, with a 400 at path, a config the store would refuse.
func validClose(cfg domain.CloseConfig, path, limitMessage string) error {
	err := cfg.Validate()
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrCloseConfigTooLarge):
		return badRequest("request validation failed", detail{Path: path, Message: limitMessage})
	}
	return badRequest("request validation failed", detail{Path: path, Message: err.Error()})
}

type closeDueAudit struct {
	DueRule        *DueRule        `json:"dueRule,omitempty"`
	MetricDueRules []MetricDueRule `json:"metricDueRules"`
}

func dueAudit(cfg domain.CloseConfig) closeDueAudit {
	out := closeDueAudit{DueRule: apiDueRule(cfg.Due), MetricDueRules: []MetricDueRule{}}
	keys := make([]string, 0, len(cfg.Metrics))
	for k, mc := range cfg.Metrics {
		if !mc.Due.IsZero() {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		out.MetricDueRules = append(out.MetricDueRules, MetricDueRule{MetricKey: k, DueRule: *apiDueRule(cfg.Metrics[k].Due)})
	}
	return out
}

// PutCloseConfig sets the scorecard's due rules: the default and every
// per-metric override. Owners are kept as stored.
func (s *Server) PutCloseConfig(ctx context.Context, req PutCloseConfigRequestObject) (PutCloseConfigResponseObject, error) {
	p, err := tenantAdmin(ctx)
	if err != nil {
		return nil, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return nil, err
	}
	if err := strictBodyError(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("request body is required")
	}
	body := *req.Body
	versions, err := s.store.ListVersions(ctx, p.Tenant.ID, sc.ID)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, v := range versions {
		for _, m := range v.Content.Metrics {
			known[m.Key] = true
		}
	}

	var pr problems
	var def domain.DueRule
	if body.DueRule != nil {
		def = checkDueRule(&pr, "dueRule", *body.DueRule)
	}
	if body.ExpectedRevision < 0 {
		pr.add("expectedRevision", "must be 0 or more")
	}
	overrides := map[string]domain.DueRule{}
	for i, md := range body.MetricDueRules {
		path := indexPath("metricDueRules", i)
		switch {
		case !validKey(md.MetricKey):
			pr.add(path+".metricKey", "%s", keyRule)
		case !known[md.MetricKey]:
			pr.add(path+".metricKey", "not a metric of this scorecard")
		default:
			if _, dup := overrides[md.MetricKey]; dup {
				pr.add(path+".metricKey", "duplicate metric %q", md.MetricKey)
			}
		}
		overrides[md.MetricKey] = checkDueRule(&pr, path+".dueRule", md.DueRule)
	}
	if err := pr.err(); err != nil {
		return nil, err
	}

	cur, err := s.closeConfig(ctx, p.Tenant.ID, sc.ID)
	if err != nil {
		return nil, err
	}
	if cur.Revision != body.ExpectedRevision {
		return nil, conflict("the close config changed; reload and try again")
	}
	next := cur.Clone()
	next.Due = def
	for k, mc := range next.Metrics {
		mc.Due = domain.DueRule{}
		next.Metrics[k] = mc
	}
	if next.Metrics == nil {
		next.Metrics = map[string]domain.MetricClose{}
	}
	for k, r := range overrides {
		mc := next.Metrics[k]
		mc.Due = r
		next.Metrics[k] = mc
	}
	next = next.Normalize()
	if err := validClose(next, "metricDueRules", closeSizeLimit); err != nil {
		return nil, err
	}
	next.UpdatedBy, next.UpdatedAt = p.UserID, s.now()
	stored, err := s.store.PutCloseConfig(ctx, p.Tenant.ID, next, body.ExpectedRevision)
	if err != nil {
		return nil, err
	}
	if err := s.audit(ctx, p, p.Tenant.ID, "close_config.update", "scorecard", sc.ID, dueAudit(cur), dueAudit(stored)); err != nil {
		return nil, err
	}
	ms, err := s.store.ListMemberships(ctx, p.Tenant.ID)
	if err != nil {
		return nil, err
	}
	return PutCloseConfig200JSONResponse(apiCloseConfig(stored, closing.NewDirectory(ms, true), adminCloseView)), nil
}

type closeAssignAudit struct {
	OwnerUserID  *string  `json:"ownerUserId"`
	MetricKeys   []string `json:"metricKeys"`
	OrgUnitID    *string  `json:"orgUnitId"`
	IncludeItems bool     `json:"includeItems"`
	Changed      int      `json:"changed"`
}

// AssignCloseOwners sets or clears owners for the selected metrics: their
// default owners, or with orgUnitId their owners at each subject of the
// subtree they are reported at.
func (s *Server) AssignCloseOwners(ctx context.Context, req AssignCloseOwnersRequestObject) (AssignCloseOwnersResponseObject, error) {
	p, err := tenantAdmin(ctx)
	if err != nil {
		return nil, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return nil, err
	}
	if err := strictBodyError(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("request body is required")
	}
	body := *req.Body
	month := s.calendar(*p.Tenant).MonthOf(s.now())
	in, err := s.loadInput(ctx, *p.Tenant, sc.ID, nil)
	if err != nil {
		return nil, err
	}
	ms, err := s.store.ListMemberships(ctx, p.Tenant.ID)
	if err != nil {
		return nil, err
	}
	dir := closing.NewDirectory(ms, true)
	var metrics []domain.Metric
	if vi, ok := newVersionLookup(in).at(month); ok {
		metrics = vi.v.Content.Metrics
	}

	var pr problems
	owner := ""
	if body.OwnerUserId != nil {
		owner = *body.OwnerUserId
		if _, ok := dir.Name(owner); !ok {
			pr.add("ownerUserId", "not a member of this tenant")
		}
	}
	want := map[string]bool{}
	if body.CategoryIds != nil {
		for i, c := range *body.CategoryIds {
			found := false
			for _, m := range metrics {
				if m.CategoryID == c {
					want[m.Key], found = true, true
				}
			}
			if !found {
				pr.add(indexPath("categoryIds", i), "not a category with metrics in the version in force")
			}
		}
	}
	if body.MetricKeys != nil {
		for i, k := range *body.MetricKeys {
			if !slices.ContainsFunc(metrics, func(m domain.Metric) bool { return m.Key == k }) {
				pr.add(indexPath("metricKeys", i), "not a metric of the version in force")
				continue
			}
			want[k] = true
		}
	}
	if len(want) == 0 && len(pr.list) == 0 {
		pr.add("metricKeys", "select at least one metric or category")
	}
	if body.OrgUnitId != nil {
		if _, ok := in.Tree.Unit(*body.OrgUnitId); !ok || !in.Tree.ActiveAt(*body.OrgUnitId, month) {
			pr.add("orgUnitId", "not an active org unit")
		}
	}
	if err := pr.err(); err != nil {
		return nil, err
	}
	includeItems := body.IncludeItems == nil || *body.IncludeItems
	limitPath, limitMessage := "orgUnitId", "this would store more than the limit of subject owners; set a metric default owner instead"
	if body.OrgUnitId == nil {
		limitPath, limitMessage = "metricKeys", closeSizeLimit
		if body.MetricKeys == nil {
			limitPath = "categoryIds"
		}
	}

	bulk := closing.Bulk{Owner: owner}
	var selected []domain.Metric
	for _, m := range metrics {
		if want[m.Key] {
			selected = append(selected, m)
			bulk.Metrics = append(bulk.Metrics, m.Key)
		}
	}
	if body.OrgUnitId != nil {
		bulk.Subjects = subtreeSubjects(in, *body.OrgUnitId, month, includeItems, selected)
	}

	var cur, stored domain.CloseConfig
	changed := 0
	for attempt := 0; ; attempt++ {
		cur, err = s.closeConfig(ctx, p.Tenant.ID, sc.ID)
		if err != nil {
			return nil, err
		}
		var next domain.CloseConfig
		next, changed = closing.Apply(cur, bulk)
		if changed == 0 {
			stored = cur
			break
		}
		if err := validClose(next, limitPath, limitMessage); err != nil {
			return nil, err
		}
		next.UpdatedBy, next.UpdatedAt = p.UserID, s.now()
		stored, err = s.store.PutCloseConfig(ctx, p.Tenant.ID, next, cur.Revision)
		if err == nil {
			break
		}
		if !errors.Is(err, store.ErrConflict) {
			return nil, err
		}
		if attempt+1 == closeAssignRetries {
			return nil, conflict("the close config kept changing; try again")
		}
	}
	if changed > 0 {
		var ownerID *string
		if owner != "" {
			ownerID = &owner
		}
		after := closeAssignAudit{OwnerUserID: ownerID, MetricKeys: bulk.Metrics, OrgUnitID: body.OrgUnitId, IncludeItems: includeItems, Changed: changed}
		if err := s.audit(ctx, p, p.Tenant.ID, "close_owners.assign", "scorecard", sc.ID, map[string]int{"revision": cur.Revision}, after); err != nil {
			return nil, err
		}
	}
	return AssignCloseOwners200JSONResponse{Config: apiCloseConfig(stored, dir, adminCloseView), Changed: changed}, nil
}

func subtreeSubjects(in *engine.Input, unitID string, month period.Period, includeItems bool, metrics []domain.Metric) map[string][]string {
	units := append([]string{unitID}, in.Tree.DescendantsAt(unitID, month)...)
	inTree := make(map[string]bool, len(units))
	for _, u := range units {
		inTree[u] = true
	}
	var items []domain.TrackedItem
	if includeItems {
		for _, it := range in.Items {
			if inTree[it.OrgUnitID] {
				items = append(items, it)
			}
		}
	}
	out := make(map[string][]string, len(metrics))
	for _, m := range metrics {
		subjects := []string{}
		for _, id := range units {
			if u, ok := in.Tree.Unit(id); ok && m.ReportsAt(domain.SubjectLevel, u.LevelID) {
				subjects = append(subjects, id)
			}
		}
		for _, it := range items {
			if m.ReportsAt(domain.SubjectItemKind, it.KindID) {
				subjects = append(subjects, it.ID)
			}
		}
		out[m.Key] = subjects
	}
	return out
}

func (ci closeIndex) entryClose(rows []EntryRow, metrics map[string]domain.Metric, month period.Period, acc *access) {
	type metricDue struct {
		due closing.Due
		ok  bool
	}
	dues := map[string]metricDue{}
	for i := range rows {
		row := &rows[i]
		seen := map[string]bool{}
		var due domain.Date
		for _, k := range row.MetricKeys {
			md, known := dues[k]
			if !known {
				a, ok := ci.resolve(metrics[k], "", month)
				md = metricDue{a.Due, ok}
				dues[k] = md
			}
			if !md.ok || !acc.canRead(row.SubjectId, []string{k}, month) {
				continue
			}
			if o := closing.OwnerOf(ci.cfg, ci.dir, k, row.SubjectId); o.Source != closing.FromNone && !seen[o.UserID] {
				seen[o.UserID] = true
				row.Owners = append(row.Owners, apiOwner(o))
			}
			if md.due.Source != closing.DueNone && (due.IsZero() || md.due.Date.Before(due)) {
				due = md.due.Date
			}
		}
		if !due.IsZero() {
			row.DueDate = &Date{Time: due.Time}
		}
	}
}

// viewClose sets each row's owner, when the view is as of a month, and the
// due date of each cell whose period is one the row's metric is reported
// for. The due date depends only on the metric and the period, so it is
// computed once per pair.
func (ci closeIndex) viewClose(v *ScorecardView, asOf period.Period) {
	type cellKey struct{ metric, period string }
	dues := map[cellKey]closing.Due{}
	for i := range v.Rows {
		row := &v.Rows[i]
		g, ok := domain.Frequency(row.Frequency).Grain()
		if !ok {
			continue
		}
		if asOf.Grain == period.Month {
			if o := closing.OwnerOf(ci.cfg, ci.dir, row.MetricKey, row.SubjectId); o.Source != closing.FromNone {
				ref := apiOwner(o)
				row.Owner = &ref
			}
		}
		for j := range row.Cells {
			c := &row.Cells[j]
			if c.Ytd {
				continue
			}
			k := cellKey{row.MetricKey, c.Period}
			due, seen := dues[k]
			if !seen {
				if p, err := period.Parse(c.Period); err == nil && p.Grain == g {
					due = closing.DueOf(ci.cfg, ci.cal, row.MetricKey, p)
				}
				dues[k] = due
			}
			if due.Source != closing.DueNone {
				c.DueDate = &Date{Time: due.Date.Time}
			}
		}
	}
}
