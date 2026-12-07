package httpapi

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"opsvision/internal/auth"
	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/period"
	"opsvision/internal/rca"
	"opsvision/internal/records"
)

// Attribution pages and excerpts (spec §6.6, §9.2). A page stays under
// attributionResponseBytes: the rest of a first page (3 summary links at
// the 2,048-byte URL and 80-rune title limits, the excerpt, 3 children, the
// gap) is under 10 KB, inside firstPageRestBytes, and its incidents and
// records share what is left, attributionPageBytes.
const (
	firstIncidents           = 5
	firstRecords             = 10
	attributionPage          = 50
	attributionResponseBytes = 32 << 10
	firstPageRestBytes       = 12 << 10
	attributionPageBytes     = attributionResponseBytes - firstPageRestBytes
	maxChildren              = 3
	maxEvidence              = 5
	linksShown               = 3
	excerptRunes             = 60
)

// explainOpts reuse what the request already loaded and say whether stale
// is judged. in must be the live (not restated) input; view, when set, a
// live, as-of view over in with every subject and metric.
type explainOpts struct {
	in   *engine.Input
	view *engine.View
	// noStale reads every stored summary as written (restated views).
	noStale bool
}

type colRef struct {
	rows []engine.Row
	col  int
}

type summaryKey struct {
	metric string
	p      period.Period
}

type factsKey struct {
	metric   string
	p, month period.Period
}

type deriveKey struct {
	version, measure string
	p                period.Period
}

// explainer answers attribution and exec summary questions for one request
// (spec §9.5): it loads the engine input and computes the view for its
// periods once, reads the summaries with one ListRCAsRange, loads incidents
// only for the metrics that need them, and derives records lazily, once per
// measure and period.
type explainer struct {
	s      *Server
	ctx    context.Context
	p      auth.Principal
	tenant domain.Tenant
	sc     string
	in     *engine.Input
	acc    *access
	opts   explainOpts
	admin  bool
	base   *summaryContext
	names  map[string]string

	cols      map[period.Period]colRef
	stored    map[summaryKey]domain.CellRCA
	facts     map[factsKey]summaryFacts
	incidents map[string]map[string][]rca.Incident
	loaded    map[string]bool
	din       *records.DeriveInput
	derived   map[deriveKey][]records.Derived
}

// newExplainer prepares the explainer for periods (months, or coarse
// periods) of scorecard sc, as read by p.
func (s *Server) newExplainer(ctx context.Context, p auth.Principal, sc string, periods []period.Period, opts explainOpts) (*explainer, error) {
	if p.Tenant == nil {
		return nil, forbidden("this endpoint requires an organization")
	}
	e := &explainer{s: s, ctx: ctx, p: p, tenant: *p.Tenant, sc: sc, opts: opts, in: opts.in,
		cols: map[period.Period]colRef{}, stored: map[summaryKey]domain.CellRCA{}, facts: map[factsKey]summaryFacts{},
		incidents: map[string]map[string][]rca.Incident{}, loaded: map[string]bool{}, derived: map[deriveKey][]records.Derived{}}
	if e.in == nil {
		in, err := s.loadInput(ctx, e.tenant, sc, fiscalYears(true, periods...))
		if err != nil {
			return nil, err
		}
		e.in = in
	}
	e.acc = newAccess(p, e.in)
	e.admin = p.Membership != nil && auth.Can(p, auth.ActionTenantAdmin, auth.Resource{}, nil, period.Period{})
	e.names = map[string]string{}
	for _, id := range e.in.Tree.UnitIDs() {
		u, _ := e.in.Tree.Unit(id)
		e.names[id] = u.Name
	}
	for _, it := range e.in.Items {
		e.names[it.ID] = it.Name
	}

	need := e.needed(periods)
	if opts.view != nil {
		for i, q := range opts.view.Periods {
			if slices.Contains(need, q) {
				e.cols[q] = colRef{rows: opts.view.Rows, col: i}
			}
		}
	}
	if err := e.compute(need); err != nil {
		return nil, err
	}
	base, err := s.newSummaryContext(ctx, e.tenant, sc, e.in, "")
	if err != nil {
		return nil, err
	}
	e.base = base
	if len(need) > 0 {
		from, to := need[0], need[0]
		for _, q := range need {
			if first := e.in.Cal.Months(q); len(first) > 0 && monthBefore(first[0], e.in.Cal.Months(from)[0]) {
				from = q
			}
			if last, ok := lastMonth(e.in.Cal, q); ok {
				if cur, _ := lastMonth(e.in.Cal, to); monthBefore(cur, last) {
					to = q
				}
			}
		}
		rs, err := s.store.ListRCAsRange(ctx, e.tenant.ID, sc, from, to)
		if err != nil {
			return nil, err
		}
		for _, r := range rs {
			if last, ok := lastMonth(e.in.Cal, r.Period); ok && r.SubjectID == reportRoot(e.in, last) {
				e.stored[summaryKey{r.MetricKey, r.Period}] = r
			}
		}
	}
	return e, nil
}

// needed is periods plus, for each month, the coarse periods the metrics in
// force that month may count (periodOf's candidates), in a stable order.
func (e *explainer) needed(periods []period.Period) []period.Period {
	var out []period.Period
	add := func(q period.Period) {
		if !slices.Contains(out, q) {
			out = append(out, q)
		}
	}
	for _, q := range periods {
		add(q)
		if q.Grain != period.Month {
			continue
		}
		v, ok := engine.VersionFor(e.in.Versions, q, e.in.Cal)
		if !ok {
			continue
		}
		for _, m := range v.Content.Metrics {
			if g, ok := frequencyGrain(m.Frequency); ok && g != period.Month {
				last := closedBy(e.in.Cal, q, g)
				add(last)
				if inGrace(e.in.Cal, last, q) {
					add(e.in.Cal.Prev(last))
				}
			}
		}
	}
	return out
}

// compute computes, in one view, the periods not yet computed.
func (e *explainer) compute(ps []period.Period) error {
	var missing []period.Period
	for _, q := range ps {
		if _, ok := e.cols[q]; !ok && !slices.Contains(missing, q) {
			missing = append(missing, q)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	v, err := engine.Compute(e.in, engine.ViewRequest{Periods: missing, Structure: engine.StructureAsOf})
	if err != nil {
		return err
	}
	for i, q := range missing {
		e.cols[q] = colRef{rows: v.Rows, col: i}
	}
	return nil
}

func (e *explainer) column(q period.Period) (colRef, error) {
	if err := e.compute([]period.Period{q}); err != nil {
		return colRef{}, err
	}
	return e.cols[q], nil
}

// ctxFor is the summary context with the company root of month.
func (e *explainer) ctxFor(root string) *summaryContext {
	c := *e.base
	c.root = root
	return &c
}

// periodOf is the period whose summary slot metric m shows in month (spec
// §4.1): the month, or for a coarse metric its counted period as the
// Overview counts it: the latest period of its grain that month has closed
// (the one month closes, when it closes one); in that period's closing month
// and the month after, while nothing is reported for it, the one before it.
// Only a period month closes can be required in month, so the publish gate
// judges the same slots.
func (e *explainer) periodOf(m domain.Metric, month period.Period) (period.Period, error) {
	g, ok := frequencyGrain(m.Frequency)
	if !ok || g == period.Month {
		return month, nil
	}
	last := closedBy(e.in.Cal, month, g)
	if !inGrace(e.in.Cal, last, month) {
		return last, nil
	}
	for _, q := range []period.Period{last, e.in.Cal.Prev(last)} {
		ref, err := e.column(q)
		if err != nil {
			return period.Period{}, err
		}
		if accounted(ref, m.Key) {
			return q, nil
		}
	}
	return last, nil
}

// closedBy is the latest period of grain g that month has closed.
func closedBy(cal period.Calendar, month period.Period, g period.Grain) period.Period {
	p := cal.Parent(month, g)
	if last, ok := lastMonth(cal, p); ok && last == month {
		return p
	}
	return cal.Prev(p)
}

// inGrace reports whether month is the month that closes p or the one after
// it, when p's report may still be outstanding.
func inGrace(cal period.Calendar, p, month period.Period) bool {
	last, ok := lastMonth(cal, p)
	return ok && (last == month || monthAfter(cal, last) == month)
}

// accounted reports whether metric has anything reported in the column, or
// a cell marked not applicable, at any subject.
func accounted(ref colRef, metric string) bool {
	for _, r := range ref.rows {
		if r.MetricKey != metric || ref.col >= len(r.Cells) {
			continue
		}
		if c := r.Cells[ref.col]; c.Display != "" || c.Status != "" || c.Value != nil || c.NAReason != "" {
			return true
		}
	}
	return false
}

// factsOf judges metric m (of version v) at company scope for period per, as
// month sees it: a coarse period is required only in the month that closes
// it.
func (e *explainer) factsOf(v domain.MethodologyVersion, m domain.Metric, per, month period.Period) (summaryFacts, error) {
	k := factsKey{m.Key, per, month}
	if f, ok := e.facts[k]; ok {
		return f, nil
	}
	ref, err := e.column(per)
	if err != nil {
		return summaryFacts{}, err
	}
	last, _ := lastMonth(e.in.Cal, per)
	f := e.ctxFor(reportRoot(e.in, last)).facts(v, m, per, ref.rows, ref.col, per != month, last == month)
	e.facts[k] = f
	return f, nil
}

// metricItem is one metric's summary slot in a month: its facts, its stored
// summary (if any), its state and, when stale, why.
type metricItem struct {
	v       domain.MethodologyVersion
	m       domain.Metric
	per     period.Period
	month   period.Period
	root    string
	facts   summaryFacts
	stored  *domain.CellRCA
	state   SummaryState
	reasons []string
}

// item judges metric m of version v in month (or, for a coarse column, the
// month that closes it).
func (e *explainer) item(v domain.MethodologyVersion, m domain.Metric, per, month period.Period) (metricItem, error) {
	f, err := e.factsOf(v, m, per, month)
	if err != nil {
		return metricItem{}, err
	}
	last, _ := lastMonth(e.in.Cal, per)
	it := metricItem{v: v, m: m, per: per, month: month, root: reportRoot(e.in, last), facts: f, state: SummaryStateOptional, reasons: []string{}}
	r, ok := e.stored[summaryKey{m.Key, per}]
	switch {
	case ok:
		it.stored, it.state = &r, SummaryStateWritten
		reasons, err := e.staleReasons(f, r)
		if err != nil {
			return metricItem{}, err
		}
		if len(reasons) > 0 {
			it.state, it.reasons = SummaryStateStale, reasons
		}
	case f.req.Required:
		it.state = SummaryStateMissing
	}
	return it, nil
}

// items judges every metric of the methodology in force for month, in its
// order. Empty when no methodology is in force or there is no single root.
func (e *explainer) items(month period.Period) ([]metricItem, error) {
	v, ok := engine.VersionFor(e.in.Versions, month, e.in.Cal)
	if !ok || reportRoot(e.in, month) == "" {
		return []metricItem{}, nil
	}
	pers := make(map[string]period.Period, len(v.Content.Metrics))
	for _, m := range v.Content.Metrics {
		q, err := e.periodOf(m, month)
		if err != nil {
			return nil, err
		}
		pers[m.Key] = q
	}
	if err := e.preloadIncidents(v, func(m domain.Metric) period.Period { return pers[m.Key] }); err != nil {
		return nil, err
	}
	out := make([]metricItem, 0, len(v.Content.Metrics))
	for _, m := range v.Content.Metrics {
		it, err := e.item(v, m, pers[m.Key], month)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, nil
}

// preloadIncidents loads, in one pass, the incidents of every metric of v
// whose summary (in the period perOf gives) is stored and that incidents
// explain, so judging stale reads incident records once per request.
func (e *explainer) preloadIncidents(v domain.MethodologyVersion, perOf func(domain.Metric) period.Period) error {
	if e.opts.noStale {
		return nil
	}
	var keys []string
	for _, m := range v.Content.Metrics {
		if _, ok := e.stored[summaryKey{m.Key, perOf(m)}]; ok && len(e.base.links[m.Key]) > 0 {
			keys = append(keys, m.Key)
		}
	}
	return e.loadIncidents(keys...)
}

// required is the publish gate's data for month: every required metric-month
// (a coarse metric's when month closes its period) with its state, stale
// judged in full; summaries as excerpts with their first 3 links.
func (e *explainer) required(month period.Period) ([]MetricSummary, error) {
	if month.Grain != period.Month {
		return nil, badRequest("request validation failed", detail{Path: "period", Message: "must be a month"})
	}
	its, err := e.items(month)
	if err != nil {
		return nil, err
	}
	out := []MetricSummary{}
	for _, it := range its {
		if it.facts.req.Required {
			out = append(out, e.summaryOf(it, false))
		}
	}
	return out, nil
}

// summary is metric's exec summary for per (a month, or the metric's coarse
// period), with full staleness and its top evidence: the whole text and
// every link when full, else an excerpt and the first 3 links. Readers who
// cannot read the company cell get 403.
func (e *explainer) summary(metric string, per period.Period, full bool) (MetricSummary, error) {
	month, ok := lastMonth(e.in.Cal, per)
	v, vok := engine.VersionFor(e.in.Versions, per, e.in.Cal)
	if !ok || !vok {
		return MetricSummary{}, notFound("no methodology version is in force for " + per.String())
	}
	mi := slices.IndexFunc(v.Content.Metrics, func(m domain.Metric) bool { return m.Key == metric })
	if mi < 0 {
		return MetricSummary{}, notFound("metric not found")
	}
	m := v.Content.Metrics[mi]
	if g, ok := frequencyGrain(m.Frequency); ok && g != per.Grain {
		return MetricSummary{}, badRequest("request validation failed",
			detail{Path: "period", Message: fmt.Sprintf("%s is reported for whole %s periods", metric, grainName(g))})
	}
	root := reportRoot(e.in, month)
	if root == "" {
		return MetricSummary{}, notFound("the organization has no single top-level unit in " + month.String())
	}
	if !e.acc.canRead(root, []string{metric}, month) {
		return MetricSummary{}, forbidden("you may not read this exec summary")
	}
	if err := e.loadIncidents(metric); err != nil {
		return MetricSummary{}, err
	}
	it, err := e.item(v, m, per, month)
	if err != nil {
		return MetricSummary{}, err
	}
	out := e.summaryOf(it, full)
	if err := e.addEvidence(&out, it); err != nil {
		return MetricSummary{}, err
	}
	return out, nil
}

// summaryOf is an item's summary slot: whole, or an excerpt with the first
// 3 links.
func (e *explainer) summaryOf(it metricItem, full bool) MetricSummary {
	links := -1
	if !full {
		links = linksShown
	}
	out := apiMetricSummary(it.facts, it.stored, it.reasons, e.admin, links)
	if !full && out.Text != nil {
		ex := excerpt(*out.Text)
		out.Text = &ex
	}
	return out
}

// excerpt is text cut at 60 runes plus an ellipsis (the web's rcaExcerpt).
func excerpt(text string) string {
	if utf8.RuneCountInString(text) <= excerptRunes {
		return text
	}
	r := []rune(text)
	return strings.TrimRight(string(r[:excerptRunes]), " \t\n") + "…"
}

// addEvidence sets the summary's top company-level evidence: the company
// cell's incidents or records, or, for a metric with no company value, the
// worst reporting subject's.
func (e *explainer) addEvidence(out *MetricSummary, it metricItem) error {
	subject := it.root
	if !hasCellStanding(it.facts.in.Company) {
		w := worstSubject(it.facts.in)
		if w == nil {
			return nil
		}
		subject = w.ID
	}
	if !e.acc.canRead(subject, []string{it.m.Key}, it.month) {
		return nil
	}
	a, err := e.core(it.v, it.m, subject, it.per, false)
	if err != nil || a.Attribution != CellAttributionAttributionAvailable {
		return err
	}
	ev := []RcaEvidenceKey{}
	for _, in := range a.Incidents {
		if len(ev) == maxEvidence {
			break
		}
		ev = append(ev, RcaEvidenceKey{Key: in.Key, Title: in.Title, Url: in.Url, PointsDisplay: in.PointsDisplay})
	}
	for _, r := range a.Records {
		if len(ev) == maxEvidence {
			break
		}
		points := ""
		if r.ImpactDisplay != nil {
			points = *r.ImpactDisplay
		}
		ev = append(ev, RcaEvidenceKey{Key: r.Contribution.ExternalId, Title: r.Contribution.Title, Url: httpsOnly(r.Contribution.Url), PointsDisplay: points})
	}
	if len(ev) > 0 {
		out.Evidence = &ev
	}
	return nil
}

func hasCellStanding(c *rca.CellFacts) bool {
	return c != nil && (c.Display != "" || c.Value != nil || c.Status != "")
}

// ---- staleness ---------------------------------------------------------------

// staleReasons compares a stored summary's basis with the current one (spec
// §8.4), subjects and incidents, unless the explainer reads every summary
// as written.
func (e *explainer) staleReasons(f summaryFacts, r domain.CellRCA) ([]string, error) {
	if e.opts.noStale {
		return nil, nil
	}
	incidents, err := e.incidentEvidence(f)
	if err != nil {
		return nil, err
	}
	return e.reasons(f, r.Basis, f.basis(incidents)), nil
}

// incidentEvidence is incidentKeys over the incidents the explainer loaded.
func (e *explainer) incidentEvidence(f summaryFacts) ([]string, error) {
	if len(e.base.links[f.metric.Key]) == 0 {
		return []string{}, nil
	}
	incs, err := e.incidentsOf(f.metric.Key)
	if err != nil {
		return nil, err
	}
	linked, _ := e.base.links.downtime(f.metric.Key)
	return incidentKeys(e.in.Cal, f.period, f.rowSubjects, incs, linked), nil
}

// reasons are the stale sentences of spec §8.4, in order: the value, the
// status, the subjects that became or stopped being short of perfect, the
// incidents, and the reported downtime. A change the reader cannot read
// reads as "The attribution changed since it was written."
func (e *explainer) reasons(f summaryFacts, stored, current domain.RCABasis) []string {
	const changed = "The attribution changed since it was written."
	label := scaleLabelOf(e.base.scale)
	month, _ := lastMonth(e.in.Cal, f.period)
	readable := func(id string) bool { return e.acc.canRead(id, []string{f.metric.Key}, month) }

	split := func(b domain.RCABasis) (subjects, incidents []string) {
		for _, k := range b.Evidence {
			if id, ok := strings.CutPrefix(k, "subject:"); ok {
				subjects = append(subjects, id)
			} else {
				incidents = append(incidents, k)
			}
		}
		return subjects, incidents
	}
	sOld, iOld := split(stored)
	sNew, iNew := split(current)
	added, removed := onlyIn(sNew, sOld), onlyIn(sOld, sNew)

	subjectsOf := map[string]string{}
	for _, bySubject := range e.incidents[f.metric.Key] {
		for _, in := range bySubject {
			subjectsOf[in.Source+":"+in.ExternalID] = in.SubjectID
		}
	}
	hidden := false
	for _, id := range slices.Concat(added, removed) {
		hidden = hidden || !readable(id)
	}
	// An incident whose record is gone has no subject left to check; only
	// readers who read every subject (admins, contributors) see its key.
	for _, k := range slices.Concat(onlyIn(iNew, iOld), onlyIn(iOld, iNew)) {
		id, ok := subjectsOf[k]
		hidden = hidden || (ok && !readable(id)) || (!ok && e.p.Membership != nil && e.p.Membership.Role == domain.RoleViewer)
	}

	strip := func(b domain.RCABasis, incidents []string) domain.RCABasis {
		b.Evidence = incidents
		return b
	}
	if hidden {
		out := rca.StaleReasons(strip(stored, nil), strip(current, nil), label)
		if !slices.Equal(stored.Evidence, current.Evidence) {
			out = append(out, changed)
		}
		return nonNil(out)
	}
	out := rca.StaleReasons(strip(stored, iOld), strip(current, iNew), label)
	lead := 0
	for lead < len(out) && (strings.HasPrefix(out[lead], "The value changed") || strings.HasPrefix(out[lead], "The status changed")) {
		lead++
	}
	var subj []string
	short := shortOfText(f.metric, label, e.base.scale)
	noun := e.base.noun(f.metric)
	names := func(ids []string) []string {
		out := make([]string, len(ids))
		for i, id := range ids {
			out[i] = cmp.Or(e.names[id], id)
		}
		return out
	}
	if n := len(added); n > 0 {
		word, verb := noun.Many, "are"
		if n == 1 {
			word, verb = noun.One, "is"
		}
		subj = append(subj, fmt.Sprintf("%d more %s %s %s: %s.", n, word, verb, short, strings.Join(names(added), ", ")))
	}
	if n := len(removed); n > 0 {
		verb := "are"
		if n == 1 {
			verb = "is"
		}
		subj = append(subj, fmt.Sprintf("%s %s no longer %s.", joinNames(names(removed)), verb, short))
	}
	out = slices.Concat(out[:lead], subj, out[lead:])
	return nonNil(out)
}

// shortOfText is how a subject falls short in a count: below 100%, over
// plan, or not at the best status (rca's shortOf).
func shortOfText(m domain.Metric, label func(string) string, scale []domain.StatusLevel) string {
	switch {
	case engine.ChartKind(m) == "money_plan":
		return "over plan"
	case rca.DowntimeMetric(m):
		return "below 100%"
	}
	return "not " + label(rca.BestStatus(m.Rule, scale))
}

func joinNames(ns []string) string {
	if len(ns) <= 1 {
		return strings.Join(ns, "")
	}
	return strings.Join(ns[:len(ns)-1], ", ") + " and " + ns[len(ns)-1]
}

func onlyIn(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ---- incidents -----------------------------------------------------------------

// loadIncidents loads, in one pass over the record types, the incidents of
// the metrics not loaded yet.
func (e *explainer) loadIncidents(metrics ...string) error {
	var want []string
	for _, m := range metrics {
		if !e.loaded[m] && !slices.Contains(want, m) {
			want = append(want, m)
		}
	}
	if len(want) == 0 {
		return nil
	}
	byMetric, _, err := e.s.incidentsFor(e.ctx, e.tenant.ID, e.sc, want, e.in)
	if err != nil {
		return err
	}
	for _, m := range want {
		e.loaded[m] = true
		e.incidents[m] = byMetric[m]
	}
	return nil
}

func (e *explainer) incidentsOf(metric string) (map[string][]rca.Incident, error) {
	if err := e.loadIncidents(metric); err != nil {
		return nil, err
	}
	return e.incidents[metric], nil
}

// ---- text ----------------------------------------------------------------------

func fixedDec(v float64, d int) string { return strconv.FormatFloat(v, 'f', max(d, 0), 64) }

// trimNumber formats v with at most d decimals and no trailing zeros.
func trimNumber(v float64, d int) string {
	s := fixedDec(v, d)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}

func joinNonEmpty(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " · ")
}

// httpsOnly keeps, with its scheme lowercased, a URL a summary link may
// have (domain.ValidHTTPS, at most domain.MaxRCAURLBytes), as the web's
// safeHref does, and drops any other.
func httpsOnly(u string) string {
	if l := domain.LowerScheme(u); len(u) <= domain.MaxRCAURLBytes && domain.ValidHTTPS(l) {
		return l
	}
	return ""
}
