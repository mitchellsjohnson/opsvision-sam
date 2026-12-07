package httpapi

import (
	"context"
	"errors"
	"slices"
	"sort"

	"opsvision/internal/auth"
	"opsvision/internal/closing"
	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

const closeAssignRetries = 3

type closeIndex struct {
	cfg domain.CloseConfig
	dir closing.Directory
	cal period.Calendar
}

// loadCloseIndex loads what resolving owners and due dates for p needs.
// Owner names fall back to member emails only for tenant admins, who alone
// may list members.
func (s *Server) loadCloseIndex(ctx context.Context, p auth.Principal, scorecardID string) (closeIndex, error) {
	tenant := *p.Tenant
	cfg, err := s.store.GetCloseConfig(ctx, tenant.ID, scorecardID)
	if errors.Is(err, store.ErrNotFound) {
		cfg, err = domain.CloseConfig{ScorecardID: scorecardID}, nil
	}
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

func (ci closeIndex) resolve(m domain.Metric, subjectID string, month period.Period) (closing.Assignment, bool) {
	return closing.Resolve(ci.cfg, ci.dir, ci.cal, m, subjectID, month)
}

func ownerRef(dir closing.Directory, userID string) OwnerRef {
	if name, ok := dir.Name(userID); ok {
		return OwnerRef{UserId: userID, Name: name, State: OwnerStateActive}
	}
	return OwnerRef{UserId: userID, State: OwnerStateFormer}
}

func resolvedOwner(o closing.Owner) (OwnerRef, bool) {
	switch o.State {
	case closing.OwnerActive:
		return OwnerRef{UserId: o.UserID, Name: o.Name, State: OwnerStateActive}, true
	case closing.OwnerFormer:
		return OwnerRef{UserId: o.UserID, State: OwnerStateFormer}, true
	}
	return OwnerRef{}, false
}

func apiDueRule(r domain.DueRule) *DueRule {
	if r.IsZero() {
		return nil
	}
	return &DueRule{Kind: DueRuleKind(r.Kind), Days: r.Days}
}

type closeFilter struct {
	metric  func(key string) bool
	subject func(subjectID, key string) bool
}

func apiCloseConfig(cfg domain.CloseConfig, dir closing.Directory, f *closeFilter) CloseConfig {
	out := CloseConfig{DueRule: apiDueRule(cfg.Due), Metrics: []MetricCloseConfig{}, Revision: cfg.Revision}
	if cfg.UpdatedBy != "" {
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
		if f == nil || f.metric(k) {
			row.DueRule = apiDueRule(mc.Due)
			if mc.Owner != "" {
				o := ownerRef(dir, mc.Owner)
				row.Owner = &o
			}
		}
		subjects := make([]string, 0, len(mc.BySubject))
		for sub := range mc.BySubject {
			if f == nil || f.subject(sub, k) {
				subjects = append(subjects, sub)
			}
		}
		sort.Strings(subjects)
		for _, sub := range subjects {
			row.SubjectOwners = append(row.SubjectOwners, SubjectOwner{SubjectId: sub, Owner: ownerRef(dir, mc.BySubject[sub])})
		}
		if row.DueRule == nil && row.Owner == nil && len(row.SubjectOwners) == 0 {
			continue
		}
		out.Metrics = append(out.Metrics, row)
	}
	return out
}

func readFilter(p auth.Principal, in *engine.Input, month period.Period) *closeFilter {
	if p.Membership.Role == domain.RoleAdmin {
		return nil
	}
	acc := newAccess(p, in)
	scope := p.Membership.Scope.MetricKeys
	return &closeFilter{
		metric: func(k string) bool {
			return p.Membership.Role == domain.RoleContributor || len(scope) == 0 || slices.Contains(scope, k)
		},
		subject: func(sub, k string) bool { return acc.canRead(sub, []string{k}, month) },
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
	ci, err := s.loadCloseIndex(ctx, p, sc.ID)
	if err != nil {
		return nil, err
	}
	var f *closeFilter
	if p.Membership.Role != domain.RoleAdmin {
		in, err := s.loadInput(ctx, *p.Tenant, sc.ID, nil)
		if err != nil {
			return nil, err
		}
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
func validClose(cfg domain.CloseConfig, path, tooLarge string) error {
	err := cfg.Validate()
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrCloseConfigTooLarge):
		return badRequest("request validation failed", detail{Path: path, Message: tooLarge})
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

	cur, err := s.store.GetCloseConfig(ctx, p.Tenant.ID, sc.ID)
	if errors.Is(err, store.ErrNotFound) {
		cur, err = domain.CloseConfig{ScorecardID: sc.ID}, nil
	}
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
	if err := validClose(next, "metricDueRules", "this would make the close config larger than its size limit"); err != nil {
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
	return PutCloseConfig200JSONResponse(apiCloseConfig(stored, closing.NewDirectory(ms, true), nil)), nil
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
		cur, err = s.store.GetCloseConfig(ctx, p.Tenant.ID, sc.ID)
		if errors.Is(err, store.ErrNotFound) {
			cur, err = domain.CloseConfig{ScorecardID: sc.ID}, nil
		}
		if err != nil {
			return nil, err
		}
		var next domain.CloseConfig
		next, changed = closing.Apply(cur, bulk)
		if changed == 0 {
			stored = cur
			break
		}
		if err := validClose(next, "orgUnitId", "this would store more than the limit of subject owners; set a metric default owner instead"); err != nil {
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
	return AssignCloseOwners200JSONResponse{Config: apiCloseConfig(stored, dir, nil), Changed: changed}, nil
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
		levels, kinds := map[string]bool{}, map[string]bool{}
		for _, r := range m.ReportedAt {
			switch r.Kind {
			case domain.SubjectLevel:
				levels[r.ID] = true
			case domain.SubjectItemKind:
				kinds[r.ID] = true
			}
		}
		subjects := []string{}
		for _, id := range units {
			if u, ok := in.Tree.Unit(id); ok && levels[u.LevelID] {
				subjects = append(subjects, id)
			}
		}
		for _, it := range items {
			if kinds[it.KindID] {
				subjects = append(subjects, it.ID)
			}
		}
		out[m.Key] = subjects
	}
	return out
}

// entryClose sets row's owners and due date from the row's metrics that
// acc may read at the row's subject, as GET close-config filters them.
func (ci closeIndex) entryClose(row *EntryRow, metrics map[string]domain.Metric, month period.Period, acc *access) {
	seen := map[string]bool{}
	var due domain.Date
	for _, k := range row.MetricKeys {
		if !acc.canRead(row.SubjectId, []string{k}, month) {
			continue
		}
		a, ok := ci.resolve(metrics[k], row.SubjectId, month)
		if !ok {
			continue
		}
		if o, ok := resolvedOwner(a.Owner); ok && !seen[o.UserId] {
			seen[o.UserId] = true
			row.Owners = append(row.Owners, o)
		}
		if a.Due.Source != closing.DueNone && (due.IsZero() || a.Due.Date.Before(due)) {
			due = a.Due.Date
		}
	}
	if !due.IsZero() {
		row.DueDate = &Date{Time: due.Time}
	}
}

func (ci closeIndex) viewClose(v *ScorecardView, asOf period.Period) {
	for i := range v.Rows {
		row := &v.Rows[i]
		m := domain.Metric{Key: row.MetricKey, Frequency: domain.Frequency(row.Frequency)}
		g, ok := m.Frequency.Grain()
		if !ok {
			continue
		}
		if asOf.Grain == period.Month {
			if last, ok := lastMonth(ci.cal, ci.cal.Parent(asOf, g)); ok {
				if a, ok := ci.resolve(m, row.SubjectId, last); ok {
					if o, ok := resolvedOwner(a.Owner); ok {
						row.Owner = &o
					}
				}
			}
		}
		for j := range row.Cells {
			c := &row.Cells[j]
			if c.Ytd {
				continue
			}
			p, err := period.Parse(c.Period)
			if err != nil || p.Grain != g {
				continue
			}
			last, ok := lastMonth(ci.cal, p)
			if !ok {
				continue
			}
			if a, ok := ci.resolve(m, row.SubjectId, last); ok && a.Due.Source != closing.DueNone {
				c.DueDate = &Date{Time: a.Due.Date.Time}
			}
		}
	}
}
