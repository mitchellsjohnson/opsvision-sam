package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/formula"
	"opsvision/internal/period"
	"opsvision/internal/rca"
)

// explainDepth is how much the explainer computes for a cell: the
// attribution alone, or with its worst children and the metric's summary.
type explainDepth int

const (
	depthSummary explainDepth = iota
	depthFull
)

// attributionCursors are the offsets of the incidents or records page asked
// for; both nil for the first page.
type attributionCursors struct {
	incidents, records *int
}

// attribution is one cell's card (spec §9.2): its gap, evidence and remainder,
// at the first page (5 incidents or 10 records, plus at depthFull the worst
// 3 children and the metric's summary as context) or a later page of 50
// incidents or records, the list cut short so the page stays within
// attributionPageBytes (24 KB) unless one item alone passes it.
func (e *explainer) attribution(metric, subject string, per period.Period, d explainDepth, c attributionCursors) (CellAttribution, error) {
	month, ok := lastMonth(e.in.Cal, per)
	v, vok := engine.VersionFor(e.in.Versions, per, e.in.Cal)
	if !ok || !vok {
		return CellAttribution{}, notFound("no methodology version is in force for " + per.String())
	}
	mi := slices.IndexFunc(v.Content.Metrics, func(m domain.Metric) bool { return m.Key == metric })
	if mi < 0 {
		return CellAttribution{}, notFound("metric not found")
	}
	m := v.Content.Metrics[mi]
	if _, ok := e.acc.unitOf(subject); !ok {
		return CellAttribution{}, notFound("subject not found")
	}
	if !e.acc.canRead(subject, []string{metric}, month) {
		return CellAttribution{}, forbidden("you may not read this cell")
	}
	first := c.incidents == nil && c.records == nil
	out, below, err := e.own(v, m, subject, per)
	if err != nil {
		return CellAttribution{}, err
	}
	if first && d == depthFull && len(below) > 0 {
		if err := e.addChildren(&out, v, m, below, per); err != nil {
			return CellAttribution{}, err
		}
	}
	incs, recs := out.Incidents, out.Records
	out.IncidentsTotal, out.RecordsTotal = len(incs), len(recs)
	if first && d == depthFull {
		if out.Summary, err = e.cardSummary(v, m, per, month); err != nil {
			return CellAttribution{}, err
		}
	}
	// The page's incidents or records (own lists one kind or neither) get
	// what the rest of the page, measured, leaves of attributionPageBytes.
	out.Incidents, out.Records = []RcaIncident{}, []RcaRecord{}
	rest, err := json.Marshal(out)
	if err != nil {
		return CellAttribution{}, err
	}
	budget := attributionPageBytes - len(rest) - cursorBytes
	switch {
	case c.incidents != nil:
		out.Incidents, out.IncidentsCursor, _, err = pageOf(incs, *c.incidents, attributionPage, budget)
	case c.records != nil:
		out.Records, out.RecordsCursor, _, err = pageOf(recs, *c.records, attributionPage, budget)
	default:
		if out.Incidents, out.IncidentsCursor, _, err = pageOf(incs, 0, firstIncidents, budget); err == nil {
			out.Records, out.RecordsCursor, _, err = pageOf(recs, 0, firstRecords, budget)
		}
	}
	if err != nil {
		return CellAttribution{}, err
	}
	return out, nil
}

// pageOf is the page of items that starts at offset from: at most size of
// them and budget bytes of JSON, but always one when any is left so paging
// moves on. It returns the next page's cursor (nil at the end) and the
// budget left.
func pageOf[T any](items []T, from, size, budget int) ([]T, *string, int, error) {
	lo := min(from, len(items))
	hi := lo
	for hi < len(items) && hi-lo < size {
		b, err := json.Marshal(items[hi])
		if err != nil {
			return nil, nil, 0, err
		}
		if hi > lo && len(b)+1 > budget {
			break
		}
		budget -= len(b) + 1
		hi++
	}
	var next *string
	if hi < len(items) {
		s := strconv.Itoa(hi)
		next = &s
	}
	return items[lo:hi], next, budget, nil
}

// cardSummary is the metric's summary shown as context on a cell's card: the
// counted period's (a quarterly metric's quarter on a month cell), as an
// excerpt, or nil when the reader cannot read the company cell or the
// period has no summary of the metric's grain.
func (e *explainer) cardSummary(v domain.MethodologyVersion, m domain.Metric, per, month period.Period) (*MetricSummary, error) {
	sp := per
	if g, ok := frequencyGrain(m.Frequency); ok && g != per.Grain {
		if per.Grain != period.Month {
			return nil, nil
		}
		sp = e.in.Cal.Parent(per, g)
	}
	last, _ := lastMonth(e.in.Cal, sp)
	root := reportRoot(e.in, last)
	if root == "" || !e.acc.canRead(root, []string{m.Key}, last) {
		return nil, nil
	}
	it, err := e.item(v, m, sp, month)
	if err != nil {
		return nil, err
	}
	s := e.summaryOf(it, false)
	return &s, nil
}

// own computes a cell's attribution with every incident and record (not
// paged) but without its children, and returns the reporting subjects
// below it for addChildren.
func (e *explainer) own(v domain.MethodologyVersion, m domain.Metric, subject string, per period.Period) (CellAttribution, []rca.SubjectFacts, error) {
	month, _ := lastMonth(e.in.Cal, per)
	ref, err := e.column(per)
	if err != nil {
		return CellAttribution{}, nil, err
	}
	var cell engine.Cell
	name := e.names[subject]
	i := slices.IndexFunc(ref.rows, func(r engine.Row) bool { return r.MetricKey == m.Key && r.SubjectID == subject })
	if i >= 0 && ref.col < len(ref.rows[i].Cells) {
		cell, name = ref.rows[i].Cells[ref.col], ref.rows[i].SubjectName
	}
	below := e.reportingBelow(m, subject, ref, month)
	if i < 0 && len(below) == 0 {
		return CellAttribution{}, nil, notFound("this metric has no cell for this subject")
	}

	rule := m.Rule
	if cell.Rule.Type != "" {
		rule = cell.Rule
	}
	mm := m
	mm.ChartKind, mm.Rule = engine.ChartKind(m), rule
	scale := e.base.scale
	label := scaleLabelOf(scale)
	facts := rca.CellFacts{Display: cell.Display, Status: cell.Status, Value: cell.Value, Components: cell.Components, Change: cell.Change}
	out := CellAttribution{MetricKey: m.Key, SubjectId: subject, SubjectName: name, Period: per.String(), Display: cell.Display, Status: cell.Status,
		Attribution: CellAttributionAttributionNone, Incidents: []RcaIncident{}, Records: []RcaRecord{}, Children: []RcaChild{}}
	if o := cell.Override; o != nil {
		reason, by := o.Reason, o.By
		out.Override = &struct {
			By     *string `json:"by,omitempty"`
			Reason *string `json:"reason,omitempty"`
		}{By: &by, Reason: &reason}
	}
	threshold := thresholdText(mm, rule, label)
	linked, downMeasure := e.base.links.downtime(m.Key)
	downtime := rca.DowntimeMetric(mm) && (mm.ChartKind == "uptime" || linked)
	ideal, hasIdeal := rca.Ideal(mm)

	if !hasCellStanding(&facts) && len(below) > 0 {
		// A roll-up with no value of its own (uptime across services).
		in := rca.SummaryInput{Metric: mm, CompanyRule: rule, Reporting: below, Scale: scale, Noun: e.base.noun(m)}
		out.Display, out.Status = rca.CompanyStanding(in)
		head := rca.CompanyHeadline(in)
		kind := RcaGapKindNone
		if w := worstSubject(in); head != "" && w != nil {
			out.Attribution = CellAttributionAttributionAvailable
			wm := mm
			wm.Rule = w.Rule
			gi := rca.GapInput{Metric: wm, Cell: w.Cell}
			if downtime {
				gi.Downtime = &rca.Downtime{}
			}
			kind = RcaGapKind(rca.GapOf(gi).Kind)
		}
		out.Gap = RcaGap{Kind: kind, Headline: head, Detail: joinNonEmpty(label(out.Status), threshold)}
		if head != "" && hasIdeal {
			out.Gap.Ideal = &ideal
		}
		if downtime {
			if err := e.rollupIncidents(&out, m, below, per); err != nil {
				return CellAttribution{}, nil, err
			}
		}
		return out, below, nil
	}

	gin := rca.GapInput{Metric: mm, Cell: facts, StatusLabel: label, Threshold: threshold,
		ComparedLabel: comparedLabel(e.in.Cal, rule, per)}
	available := cellShort(mm, facts, rule, scale)
	var dt *rca.Downtime
	switch {
	case downtime && len(below) == 0:
		w := rca.PeriodWindow(e.in.Cal, per, time.UTC)
		pm := periodMinutesOf(v, m, cell, downMeasure, w)
		if reported, from, ok := reportedOf(v, m, cell, downMeasure, pm); ok {
			incs, err := e.incidentsOf(m.Key)
			if err != nil {
				return CellAttribution{}, nil, err
			}
			d := rca.CountDowntime(w, pm, reported, incs[subject])
			dt, gin.Downtime, gin.FromValue = &d, &d, from == RcaGapReportedFromValue
			pmf, rmf := float32(pm), float32(reported)
			out.Gap.PeriodMinutes, out.Gap.ReportedMinutes, out.Gap.ReportedFrom = &pmf, &rmf, &from
		}
	case downtime:
		if err := e.rollupIncidents(&out, m, below, per); err != nil {
			return CellAttribution{}, nil, err
		}
	default:
		if err := e.recordsEvidence(&out, &gin, v, mm, subject, per, month, len(below) == 0); err != nil {
			return CellAttribution{}, nil, err
		}
	}
	g := rca.GapOf(gin)
	pm, rm, rf := out.Gap.PeriodMinutes, out.Gap.ReportedMinutes, out.Gap.ReportedFrom
	out.Gap = RcaGap{Kind: RcaGapKind(g.Kind), Headline: g.Headline, Detail: g.Detail, Ideal: g.Ideal, Decimals: &g.Decimals,
		PeriodMinutes: pm, ReportedMinutes: rm, ReportedFrom: rf}
	if g.Units != nil {
		u := int(*g.Units)
		out.Gap.Units = &u
	}
	if available && g.Kind != rca.KindNone && g.Headline != "" {
		out.Attribution = CellAttributionAttributionAvailable
	} else {
		out.Gap = RcaGap{Kind: RcaGapKindNone, Detail: g.Detail, Decimals: &g.Decimals, PeriodMinutes: pm, ReportedMinutes: rm, ReportedFrom: rf}
	}
	if dt != nil {
		e.downtimeRows(&out, *dt, g, subject, per)
	}
	return out, below, nil
}

// cellShort says whether a rated cell is short of perfect: not at its best
// status, or (at it) below 100% or over plan (rca's imperfect).
func cellShort(m domain.Metric, c rca.CellFacts, rule domain.StatusRule, scale []domain.StatusLevel) bool {
	if c.Status == "" {
		return false
	}
	if best := rca.BestStatus(rule, scale); best != "" && c.Status != best {
		return true
	}
	units, ok := rca.GapUnits(100, c.Display, rca.Decimals(m.Format))
	switch {
	case !ok:
		return false
	case engine.ChartKind(m) == "money_plan":
		return units < 0
	}
	return rca.DowntimeMetric(m) && units > 0
}

// reportingBelow lists the readable reporting subjects of m strictly below
// subject (the units under it, and the items attached to them), each with
// its own rule. An item has none.
func (e *explainer) reportingBelow(m domain.Metric, subject string, ref colRef, month period.Period) []rca.SubjectFacts {
	if _, ok := e.in.Tree.Unit(subject); !ok {
		return nil
	}
	under := map[string]bool{subject: true}
	for _, id := range e.in.Tree.DescendantsAt(subject, month) {
		under[id] = true
	}
	var out []rca.SubjectFacts
	for _, r := range ref.rows {
		if r.MetricKey != m.Key || r.SubjectID == subject || ref.col >= len(r.Cells) {
			continue
		}
		isItem := r.SubjectKind == engine.SubjectItem
		d := -1
		if isItem {
			if !under[e.acc.items[r.SubjectID].OrgUnitID] {
				continue
			}
		} else {
			if !under[r.SubjectID] {
				continue
			}
			if u, ok := e.in.Tree.Unit(r.SubjectID); ok {
				if ld, ok := e.base.depth[u.LevelID]; ok {
					d = ld
				}
			}
		}
		if !rca.IsReportingSubject(m, e.base.levels, d, isItem) || !e.acc.canRead(r.SubjectID, []string{m.Key}, month) {
			continue
		}
		c := r.Cells[ref.col]
		rule := m.Rule
		if c.Rule.Type != "" {
			rule = c.Rule
		}
		out = append(out, rca.SubjectFacts{ID: r.SubjectID, Name: r.SubjectName, Rule: rule,
			Cell: rca.CellFacts{Display: c.Display, Status: c.Status, Value: c.Value, Components: c.Components, Change: c.Change}})
	}
	return out
}

// worstSubject is the worst rated reporting subject: worst status, then the
// largest gap, then name; nil when none is rated.
func worstSubject(in rca.SummaryInput) *rca.SubjectFacts {
	var rated []rca.SubjectFacts
	for _, s := range in.Reporting {
		if s.Cell.Status != "" {
			rated = append(rated, s)
		}
	}
	if len(rated) == 0 {
		return nil
	}
	ranked := rankSubjects(in.Metric, in.Scale, rated, nil)
	return &ranked[0]
}

// rankSubjects orders subjects worst first: status rank, then impact (when
// given, by ID; else the gap from the displayed value), then name.
func rankSubjects(m domain.Metric, scale []domain.StatusLevel, subs []rca.SubjectFacts, impact map[string]float64) []rca.SubjectFacts {
	rank := func(status string) int {
		for _, l := range scale {
			if l.Key == status {
				return l.Rank
			}
		}
		return math.MinInt
	}
	d := rca.Decimals(m.Format)
	gap := func(s rca.SubjectFacts) float64 {
		if impact != nil {
			return impact[s.ID]
		}
		u, ok := rca.GapUnits(0, s.Cell.Display, d) // −displayed
		switch {
		case !ok:
			return math.Inf(-1)
		case m.Direction == domain.DirectionLowerBetter || engine.ChartKind(m) == "money_plan":
			return float64(-u)
		}
		return float64(u)
	}
	out := slices.Clone(subs)
	slices.SortStableFunc(out, func(a, b rca.SubjectFacts) int {
		return cmp.Or(cmp.Compare(rank(b.Cell.Status), rank(a.Cell.Status)), cmp.Compare(gap(b), gap(a)), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// addChildren sets the worst three readable children that have attribution
// (spec §4.6), each with its own attribution line, and how many there are.
func (e *explainer) addChildren(out *CellAttribution, v domain.MethodologyVersion, m domain.Metric, below []rca.SubjectFacts, per period.Period) error {
	mm := m
	mm.ChartKind = engine.ChartKind(m)
	scale := e.base.scale
	d := rca.Decimals(m.Format)
	num, den, ratio := rca.RatioParts(m.Formula)
	sumRatio := ratio && measureAgg(v, num) == domain.AggSum && measureAgg(v, den) == domain.AggSum
	impact := map[string]float64{}
	shown := map[string]string{}
	var cands []rca.SubjectFacts
	for _, s := range below {
		sm := mm
		sm.Rule = s.Rule
		if !cellShort(sm, s.Cell, s.Rule, scale) {
			continue
		}
		cands = append(cands, s)
		if c := s.Cell.Components; sumRatio && c != nil {
			if mm.ChartKind == "money_plan" {
				over := c[num] - c[den]
				impact[s.ID], shown[s.ID] = over, engine.Format(domain.FormatMoneyK, over)+" over"
				continue
			}
			miss := c[den] - c[num]
			impact[s.ID], shown[s.ID] = miss, trimNumber(miss, 2)+" missed"
			continue
		}
		g := rca.GapOf(rca.GapInput{Metric: sm, Cell: s.Cell})
		if g.Units != nil {
			impact[s.ID] = float64(*g.Units)
			txt := fixedDec(float64(*g.Units)/math.Pow10(d), d)
			if strings.HasPrefix(m.Format, "percent") {
				txt += " pts"
			}
			shown[s.ID] = txt
		}
	}
	ranked := rankSubjects(mm, scale, cands, impact)
	out.ChildrenTotal = len(ranked)
	for _, s := range ranked[:min(len(ranked), maxChildren)] {
		a, _, err := e.own(v, m, s.ID, per)
		if err != nil {
			slog.Error("httpapi: a child's attribution failed", "tenant", e.tenant.ID, "metric", m.Key, "parent", out.SubjectId,
				"subject", s.ID, "period", per.String(), "err", err)
			return err
		}
		out.Children = append(out.Children, RcaChild{SubjectId: s.ID, SubjectName: s.Name, Display: s.Cell.Display, Status: s.Cell.Status,
			ImpactDisplay: shown[s.ID], AttributionLine: attributionLine(a)})
	}
	return nil
}

func measureAgg(v domain.MethodologyVersion, key string) domain.Agg {
	i := slices.IndexFunc(v.Content.Measures, func(ms domain.Measure) bool { return ms.Key == key })
	if i < 0 {
		return ""
	}
	return v.Content.Measures[i].OrgAgg
}

// attributionLine is a child's top evidence in one line: "INC-2041 + 2 more ·
// 0.09 pts not explained", "INC-2052 · 15m more than reported", "3 of 11
// epics missed · CHK-226 + 2 more"; empty when nothing is linked.
func attributionLine(a CellAttribution) string {
	var parts []string
	more := func(key string, n int) string {
		if n > 1 {
			return fmt.Sprintf("%s + %d more", key, n-1)
		}
		return key
	}
	switch {
	case len(a.Incidents) > 0:
		parts = append(parts, more(a.Incidents[0].Key, len(a.Incidents)))
		switch {
		case a.Unexplained != nil:
			pts, _, _ := strings.Cut(a.Unexplained.Display, " · ")
			parts = append(parts, pts+" not explained")
		case a.Excess != nil:
			parts = append(parts, rca.Duration(float64(a.Excess.Minutes))+" more than reported")
		}
	case len(a.Records) > 0:
		if a.RecordsSummary != nil {
			parts = append(parts, *a.RecordsSummary)
		}
		parts = append(parts, more(a.Records[0].Contribution.ExternalId, len(a.Records)))
	}
	return strings.Join(parts, " · ")
}

// periodMinutesOf is the period's minutes from the cell's components (the
// longest measure of the formula in s, min or h other than the down
// measure, as seconds_in_period is), else the window's.
func periodMinutesOf(v domain.MethodologyVersion, m domain.Metric, c engine.Cell, downMeasure string, w rca.Window) float64 {
	best := 0.0
	if ids, err := formula.Identifiers(m.Formula); err == nil {
		for _, id := range ids {
			if mins, ok := componentMinutes(v, c, id); ok && id != downMeasure && mins > best {
				best = mins
			}
		}
	}
	if best > 0 {
		return best
	}
	return w.Minutes()
}

// componentMinutes reads measure key of the cell's components in minutes,
// when its unit is s, min or h.
func componentMinutes(v domain.MethodologyVersion, c engine.Cell, key string) (float64, bool) {
	raw, ok := c.Components[key]
	if !ok || key == "" {
		return 0, false
	}
	i := slices.IndexFunc(v.Content.Measures, func(ms domain.Measure) bool { return ms.Key == key })
	if i < 0 {
		return 0, false
	}
	switch v.Content.Measures[i].Unit {
	case "s":
		return raw / 60, true
	case "min":
		return raw, true
	case "h":
		return raw * 60, true
	}
	return 0, false
}

// reportedOf is a downtime cell's reported downtime in minutes: the link's
// down measure from the cell's components when it has one, else the
// displayed gap to 100% as a share of the period ("from the value").
func reportedOf(v domain.MethodologyVersion, m domain.Metric, c engine.Cell, downMeasure string, periodMinutes float64) (float64, RcaGapReportedFrom, bool) {
	if mins, ok := componentMinutes(v, c, downMeasure); ok {
		return mins, RcaGapReportedFromMeasure, true
	}
	d := rca.Decimals(m.Format)
	units, ok := rca.GapUnits(100, c.Display, d)
	if !ok || units < 0 {
		return 0, "", false
	}
	return float64(units) / math.Pow10(d) / 100 * periodMinutes, RcaGapReportedFromValue, true
}

// halfUnitMinutes is half a unit of a percent shown at d decimals, in
// minutes of a period periodMinutes long: how far a downtime read from the
// value can be short.
func halfUnitMinutes(d int, periodMinutes float64) float64 {
	return 0.5 / math.Pow10(d) / 100 * periodMinutes
}

// downtimeRows sets a downtime cell's incidents, remainder and excess, with
// points and minutes rounded by the largest remainder method so the parts
// add up to the displayed gap and the reported minutes (spec §5.2, §5.6,
// §5.7).
func (e *explainer) downtimeRows(out *CellAttribution, dt rca.Downtime, g rca.Gap, subject string, per period.Period) {
	d := g.Decimals
	n := len(dt.Items)
	pts := make([]float64, 0, n+1)
	mins := make([]float64, 0, n+1)
	for _, it := range dt.Items {
		pts = append(pts, it.Minutes/dt.PeriodMinutes*100)
		mins = append(mins, it.Minutes)
	}
	// An excess of 0.5m or more shows (spec §5.2), also at 100.00%. Below
	// 100.00%, a reported downtime read from the value may be up to half a
	// display unit more than it reads, so a smaller excess there may not be
	// one: the incidents add up to the minutes read, as with no excess.
	fromValue := out.Gap.ReportedFrom != nil && *out.Gap.ReportedFrom == RcaGapReportedFromValue
	unsure := fromValue && g.Units != nil && dt.Excess < halfUnitMinutes(d, dt.PeriodMinutes)
	excess := dt.Excess >= 0.5 && !unsure
	remainder := false
	var ptsR, minsR []float64
	if excess {
		ptsR = rca.RoundParts(pts, sum(pts), d)
		minsR = rca.RoundParts(mins, math.Round(sum(mins)), 0)
	} else {
		minsR = rca.RoundParts(append(mins, dt.Unexplained), math.Round(dt.ReportedMinutes), 0)
		// A remainder that rounds to 0m is not shown, so it takes no points
		// either: the incidents' points alone add up to the headline.
		remainder = minsR[n] != 0
		if remainder {
			pts = append(pts, dt.Unexplained/dt.PeriodMinutes*100)
		}
		total := sum(pts)
		if g.Units != nil {
			total = float64(*g.Units) / math.Pow10(d)
		}
		ptsR = rca.RoundParts(pts, total, d)
	}
	// An excess or a remainder is rounded against its own sum, so either has
	// points even when the cell shows no gap.
	withPoints := g.Units != nil || excess || remainder
	sources := map[string]string{}
	for _, it := range dt.Items {
		sources[it.Incident.Key] = it.Incident.Source
	}
	label := periodLabel(e.in.Cal, per)
	for i, it := range dt.Items {
		points := ""
		if withPoints {
			points = fixedDec(ptsR[i], d) + " pts"
		}
		out.Incidents = append(out.Incidents, apiIncident(it.Incident, it.Minutes, rca.Duration(minsR[i]), points,
			incidentNotes(it, minsR[i], sources, label), []string{subject}))
	}
	if !withPoints {
		return
	}
	reported := rca.Duration(dt.ReportedMinutes)
	switch {
	case excess:
		out.Excess = &RcaRemainder{Minutes: float32(dt.Excess), WithinTolerance: dt.WithinTolerance,
			Display: fmt.Sprintf("%s pts · %s more than the %s reported", fixedDec(sum(ptsR), d), rca.Duration(dt.Excess), reported)}
	case remainder:
		out.Unexplained = &RcaRemainder{Minutes: float32(dt.Unexplained), WithinTolerance: dt.WithinTolerance,
			Display: fmt.Sprintf("%s pts · %s of the %s reported", fixedDec(ptsR[n], d), rca.Duration(minsR[n]), reported)}
	}
}

// rollupIncidents lists, at a roll-up, the incidents of the readable
// reporting subjects below, once per source and group key (one incident
// that hit three services is listed once, "3 services"), with minutes
// summed per service and no roll-up points (spec §4.6).
func (e *explainer) rollupIncidents(out *CellAttribution, m domain.Metric, below []rca.SubjectFacts, per period.Period) error {
	incs, err := e.incidentsOf(m.Key)
	if err != nil {
		return err
	}
	w := rca.PeriodWindow(e.in.Cal, per, time.UTC)
	type group struct {
		c        rca.Counted
		minutes  float64
		subjects []string
	}
	type groupKey struct{ source, key string }
	byKey := map[groupKey]*group{}
	var order []groupKey
	for _, s := range below {
		for _, c := range rca.CountDowntime(w, w.Minutes(), 0, incs[s.ID]).Items {
			k := groupKey{c.Incident.Source, c.Incident.Key}
			g, ok := byKey[k]
			if !ok {
				g = &group{c: c}
				byKey[k] = g
				order = append(order, k)
			}
			g.minutes += c.Minutes
			if !slices.Contains(g.subjects, s.ID) {
				g.subjects = append(g.subjects, s.ID)
			}
		}
	}
	slices.SortStableFunc(order, func(a, b groupKey) int {
		ga, gb := byKey[a], byKey[b]
		if c := cmp.Compare(math.Round(gb.minutes*1e6), math.Round(ga.minutes*1e6)); c != 0 {
			return c
		}
		if sa, sb := ga.c.Incident.Start, gb.c.Incident.Start; sa != nil && sb != nil && !sa.Equal(*sb) {
			return sa.Compare(*sb)
		}
		return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.source, b.source))
	})
	noun := e.base.noun(m)
	for _, k := range order {
		g := byKey[k]
		slices.Sort(g.subjects)
		note := cmp.Or(e.names[g.subjects[0]], g.subjects[0])
		if len(g.subjects) > 1 {
			note = fmt.Sprintf("%d %s", len(g.subjects), noun.Many)
		}
		out.Incidents = append(out.Incidents, apiIncident(g.c.Incident, g.minutes, rca.Duration(g.minutes), "", []string{note}, g.subjects))
	}
	return nil
}

// Imported text is cut on the card to these many runes and bytes as JSON
// (rca.JSONBytes, which counts the 6 bytes of an escaped <, > or &), a link
// is dropped past importedURLBytes as JSON, and a row names at most noteKeys
// overlapping and noteKeys same-window incidents before it counts the rest,
// so one incident or record stays a small part of a page however long or
// hostile its source fields are.
const (
	importedTitleRunes = 200
	importedTitleBytes = 600
	importedKeyRunes   = rca.KeyRunes
	importedKeyBytes   = rca.KeyBytes
	importedTagRunes   = 64
	importedTagBytes   = 192
	importedURLBytes   = domain.MaxRCAURLBytes
	noteKeys           = 5
)

func cutTitle(s string) string { return rca.Clip(s, importedTitleRunes, importedTitleBytes) }
func cutKey(s string) string   { return rca.Clip(s, importedKeyRunes, importedKeyBytes) }
func cutID(s string) string    { return rca.ClipID(s, importedKeyRunes, importedKeyBytes) }
func cutTag(s string) string   { return rca.Clip(s, importedTagRunes, importedTagBytes) }

// shownURL is u when it is plain HTTPS (httpsOnly) and at most
// importedURLBytes as JSON, else empty.
func shownURL(u string) string {
	u = httpsOnly(u)
	if rca.JSONBytes(u) > importedURLBytes {
		return ""
	}
	return u
}

func apiIncident(in rca.Incident, minutes float64, counted, points string, notes, subjects []string) RcaIncident {
	state := RcaIncidentState(in.State)
	if !state.Valid() {
		state = RcaIncidentStateDone
	}
	return RcaIncident{Source: cutTag(in.Source), ExternalId: cutID(in.ExternalID), Key: cutKey(in.Key),
		Title: cutTitle(in.Title), Url: shownURL(in.URL),
		Severity: cutTag(in.Severity), State: state, StartedAt: in.Start, EndedAt: in.End, CountedMinutes: float32(minutes),
		CountedDisplay: counted, PointsDisplay: points, Notes: nonNil(notes), SubjectIds: subjects}
}

// incidentNotes are an incident's notes as the card shows them (spec §5.2–§5.4).
func incidentNotes(it rca.Counted, counted float64, sources map[string]string, label string) []string {
	var out []string
	keys := make([]string, 0, len(it.Overlaps))
	for k := range it.Overlaps {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(it.Overlaps[b], it.Overlaps[a]), strings.Compare(a, b))
	})
	for _, k := range keys[:min(len(keys), noteKeys)] {
		out = append(out, fmt.Sprintf("Overlaps %s for %s", cutKey(k), rca.Duration(it.Overlaps[k])))
	}
	if more := len(keys) - noteKeys; more > 0 {
		out = append(out, fmt.Sprintf("Overlaps %d more incidents", more))
	}
	for _, k := range it.SameWindowAs[:min(len(it.SameWindowAs), noteKeys)] {
		out = append(out, fmt.Sprintf("Same window as %s (%s)", cutKey(k), cutTag(sources[k])))
	}
	if more := len(it.SameWindowAs) - noteKeys; more > 0 {
		out = append(out, fmt.Sprintf("Same window as %d more incidents", more))
	}
	in := it.Incident
	whole := rca.Duration(it.TotalMinutes)
	switch {
	case it.StartedBefore && in.Start != nil:
		out = append(out, fmt.Sprintf("Started %s · %s of %s fell in %s", in.Start.UTC().Format("Jan 2, 15:04"), rca.Duration(counted), whole, label))
	case it.EndedAfter && !it.Ongoing && in.End != nil:
		out = append(out, fmt.Sprintf("Ended %s · %s of %s fell in %s", in.End.UTC().Format("Jan 2, 15:04"), rca.Duration(counted), whole, label))
	}
	switch {
	case it.Ongoing:
		note := "Ongoing"
		if !in.Cutoff.IsZero() {
			note += " · counted to " + in.Cutoff.Add(-time.Nanosecond).UTC().Format("Jan 2") + " (latest incident import)"
		}
		out = append(out, note)
	case it.DurationOnly:
		out = append(out, fmt.Sprintf("No start or end time · counts its %s in %s", whole, label))
	case it.Unknown:
		out = append(out, "Duration unknown")
	case in.Start != nil && in.End == nil && in.CompletedAt != nil:
		out = append(out, "No end time · counted to "+in.CompletedAt.UTC().Format("Jan 2")+", 23:59 UTC")
	}
	if in.Impact > 0 && in.Impact < 1 {
		out = append(out, fmt.Sprintf("%s%% impact · counts %s of %s", trimNumber(in.Impact*100, 1), rca.Duration(counted), whole))
	}
	return out
}

func sum(xs []float64) float64 {
	t := 0.0
	for _, x := range xs {
		t += x
	}
	return t
}

// periodLabel names a period in a note: Oct for a month, else 2026-Q4.
func periodLabel(cal period.Calendar, p period.Period) string {
	if p.Grain == period.Month {
		return cal.Start(p).Format("Jan")
	}
	return p.String()
}

// GetCellAttribution is one cell's attribution card. Any member who may read
// the cell; the metric's exec summary comes along only for readers of the
// company cell.
func (s *Server) GetCellAttribution(ctx context.Context, req GetCellAttributionRequestObject) (GetCellAttributionResponseObject, error) {
	p, err := member(ctx)
	if err != nil {
		return nil, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return nil, err
	}
	q := req.Params
	var pr problems
	pr.key("metric", q.Metric)
	pr.id("subject", q.Subject)
	per, _ := parsePeriod(&pr, "period", q.Period)
	var c attributionCursors
	cursor := func(path string, v *string) *int {
		if v == nil || *v == "" {
			return nil
		}
		n, err := strconv.Atoi(*v)
		if err != nil || n < 0 {
			pr.add(path, "must be the %s of an earlier page", path)
			return nil
		}
		return &n
	}
	c.incidents = cursor("incidentsCursor", q.IncidentsCursor)
	c.records = cursor("recordsCursor", q.RecordsCursor)
	if c.incidents != nil && c.records != nil {
		pr.add("recordsCursor", "send incidentsCursor or recordsCursor, not both")
	}
	if err := pr.err(); err != nil {
		return nil, err
	}
	e, err := s.newExplainer(ctx, p, sc.ID, []period.Period{per}, explainOpts{})
	if err != nil {
		return nil, err
	}
	a, err := e.attribution(q.Metric, q.Subject, per, depthFull, c)
	if err != nil {
		return nil, err
	}
	return GetCellAttribution200JSONResponse(a), nil
}
