package httpapi

import (
	"context"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/period"
	"opsvision/internal/periodlock"
)

// Limits of a scorecard view request (see the spec).
const (
	maxViewPeriods  = 24
	maxViewYTD      = 2
	maxViewSubjects = 200
	maxViewMetrics  = 200
)

// apiOverride converts a stored override.
func apiOverride(o domain.Override) Override {
	return Override{
		MetricKey: o.MetricKey,
		SubjectId: o.SubjectID,
		Period:    periodString(o.Period),
		Value:     o.Value,
		Status:    o.Status,
		Reason:    o.Reason,
		By:        o.By,
		At:        o.At,
	}
}

// apiCell converts an engine cell. Everything the contract marks required is
// non-null: components is {} and coverage a two-element array even for blank
// cells.
func apiCell(c engine.Cell) Cell {
	out := Cell{
		MetricKey:  c.MetricKey,
		SubjectId:  c.SubjectID,
		Period:     periodString(c.Period),
		Ytd:        c.YTD,
		Value:      c.Value,
		Display:    c.Display,
		Status:     c.Status,
		NaReason:   c.NAReason,
		Components: make(map[string]float64, len(c.Components)),
		Coverage:   []int{c.Coverage[0], c.Coverage[1]},
		Change:     c.Change,
		ChangeKind: c.ChangeKind,
		Target:     c.Target,
		VersionId:  c.VersionID,
	}
	for k, v := range c.Components {
		out.Components[k] = v
	}
	if c.Override != nil {
		o := apiOverride(*c.Override)
		out.Override = &o
	}
	if c.Computed != nil {
		out.Computed = &CellComputed{Value: c.Computed.Value, Status: c.Computed.Status}
	}
	if c.Rule.Type.Valid() {
		r := apiRule(c.Rule)
		out.Rule = &r
	}
	return out
}

// cutoffKey names a metric's month column.
type cutoffKey struct {
	metric string
	month  period.Period
}

// viewCutoffs returns, for the month columns of a view, the last day records
// cover for each metric that references a derived measure under the version
// in force for the month: the earliest of the latest snapshot as-of dates of
// those measures' record types. A month is listed only when that day falls
// inside it, before its last day. Snapshots are listed once per record type.
func (s *Server) viewCutoffs(ctx context.Context, tenantID string, in *engine.Input, months []period.Period) (map[cutoffKey]time.Time, error) {
	latest := map[string]*time.Time{}
	latestOf := func(recordType string) (*time.Time, error) {
		if day, ok := latest[recordType]; ok {
			return day, nil
		}
		snaps, err := s.store.ListSnapshots(ctx, tenantID, recordType)
		if err != nil {
			return nil, err
		}
		var day *time.Time
		if len(snaps) > 0 && !snaps[0].AsOf.IsZero() {
			t := snaps[0].AsOf.Time
			day = &t
		}
		latest[recordType] = day
		return day, nil
	}

	out := map[cutoffKey]time.Time{}
	for _, mo := range months {
		if mo.Grain != period.Month {
			continue
		}
		v, ok := engine.VersionFor(in.Versions, mo, in.Cal)
		if !ok {
			continue
		}
		start, last := in.Cal.Start(mo), in.Cal.End(mo).AddDate(0, 0, -1)
		for _, m := range v.Content.Metrics {
			var cut *time.Time
			for _, ms := range derivedMeasuresOf(v, m) {
				day, err := latestOf(ms.Derive.RecordType)
				if err != nil {
					return nil, err
				}
				if day != nil && (cut == nil || day.Before(*cut)) {
					cut = day
				}
			}
			if cut != nil && !cut.Before(start) && cut.Before(last) {
				out[cutoffKey{m.Key, mo}] = *cut
			}
		}
	}
	return out, nil
}

// apiView converts an engine view, keeping only the rows keep accepts (all
// rows when keep is nil). Month cells get the cutoff listed for their metric
// and month.
func apiView(v engine.View, keep func(engine.Row) bool, cutoffs map[cutoffKey]time.Time) ScorecardView {
	out := ScorecardView{
		Periods:         make([]Period, 0, len(v.Periods)),
		Ytd:             make([]MonthPeriod, 0, len(v.YTD)),
		Categories:      make([]Category, 0, len(v.Categories)),
		Rows:            make([]ViewRow, 0, len(v.Rows)),
		VersionByPeriod: make(map[string]ServerId, len(v.VersionByPeriod)),
	}
	for _, p := range v.Periods {
		out.Periods = append(out.Periods, p.String())
	}
	for _, p := range v.YTD {
		out.Ytd = append(out.Ytd, p.String())
	}
	for _, c := range v.Categories {
		out.Categories = append(out.Categories, Category{Id: c.ID, Name: c.Name, Order: c.Order})
	}
	for k, id := range v.VersionByPeriod {
		out.VersionByPeriod[k] = id
	}
	for _, r := range v.Rows {
		if keep != nil && !keep(r) {
			continue
		}
		row := ViewRow{
			MetricKey:   r.MetricKey,
			MetricName:  r.MetricName,
			CategoryId:  r.CategoryID,
			SubjectId:   r.SubjectID,
			SubjectName: r.SubjectName,
			SubjectKind: ViewRowSubjectKind(r.SubjectKind),
			Format:      MetricFormat(r.Format),
			Depth:       r.Depth,
			Direction:   Direction(r.Direction),
			Frequency:   Frequency(r.Frequency),
			ChartKind:   r.ChartKind,
			Cells:       make([]Cell, 0, len(r.Cells)),
		}
		if r.Definition != "" {
			row.Definition = &r.Definition
		}
		if r.ItemTier > 0 {
			t := r.ItemTier
			row.ItemTier = &t
		}
		if r.ItemDisplayOrder > 0 {
			o := r.ItemDisplayOrder
			row.ItemDisplayOrder = &o
		}
		if r.ItemRollupGroup != "" {
			g := r.ItemRollupGroup
			row.ItemRollupGroup = &g
		}
		for _, c := range r.Cells {
			cell := apiCell(c)
			if cut, ok := cutoffs[cutoffKey{c.MetricKey, c.Period}]; ok && !c.YTD {
				cell.Cutoff = &Date{Time: cut}
			}
			row.Cells = append(row.Cells, cell)
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}

// GetScorecardView computes the scorecard table. Viewers see only the rows
// whose subject and metric are in their scope. Company-root cells carry the
// state of their metric's exec summary.
func (s *Server) GetScorecardView(ctx context.Context, req GetScorecardViewRequestObject) (GetScorecardViewResponseObject, error) {
	v, err := s.scorecardView(ctx, req, true)
	if err != nil {
		return nil, err
	}
	return GetScorecardView200JSONResponse(v), nil
}

// scorecardView is GetScorecardView, with exec summary state on
// company-root cells when summaries is set.
func (s *Server) scorecardView(ctx context.Context, req GetScorecardViewRequestObject, summaries bool) (ScorecardView, error) {
	p, err := member(ctx)
	if err != nil {
		return ScorecardView{}, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return ScorecardView{}, err
	}

	var pr problems
	vr := engine.ViewRequest{Structure: engine.StructureAsOf}
	params := req.Params
	if params.Periods != nil {
		if len(*params.Periods) > maxViewPeriods {
			pr.add("periods", "at most %d periods", maxViewPeriods)
		}
		for i, v := range *params.Periods {
			if q, ok := parsePeriod(&pr, indexPath("periods", i), v); ok {
				vr.Periods = append(vr.Periods, q)
			}
		}
	}
	if params.Ytd != nil {
		if len(*params.Ytd) > maxViewYTD {
			pr.add("ytd", "at most %d year-to-date columns", maxViewYTD)
		}
		for i, v := range *params.Ytd {
			q, ok := parsePeriod(&pr, indexPath("ytd", i), v)
			if !ok {
				continue
			}
			if q.Grain != period.Month {
				pr.add(indexPath("ytd", i), "must be a month such as 2026-M07")
				continue
			}
			vr.YTD = append(vr.YTD, q)
		}
	}
	if len(vr.Periods)+len(vr.YTD) == 0 && len(pr.list) == 0 {
		pr.add("periods", "at least one column is required in periods or ytd")
	}
	if params.Subjects != nil {
		if len(*params.Subjects) > maxViewSubjects {
			pr.add("subjects", "at most %d subjects", maxViewSubjects)
		}
		for i, id := range *params.Subjects {
			if !validID(id) {
				pr.add(indexPath("subjects", i), "%s", idRule)
				continue
			}
			vr.SubjectIDs = append(vr.SubjectIDs, id)
		}
	}
	if params.Metrics != nil {
		if len(*params.Metrics) > maxViewMetrics {
			pr.add("metrics", "at most %d metrics", maxViewMetrics)
		}
		for i, k := range *params.Metrics {
			if !validKey(k) {
				pr.add(indexPath("metrics", i), "%s", keyRule)
				continue
			}
			vr.MetricKeys = append(vr.MetricKeys, k)
		}
	}
	if params.Structure != nil {
		switch st := string(*params.Structure); st {
		case engine.StructureAsOf, engine.StructureCurrent:
			vr.Structure = st
		default:
			pr.add("structure", "must be %q or %q", engine.StructureAsOf, engine.StructureCurrent)
		}
	}
	if params.Restate != nil {
		vr.Restate = *params.Restate
	}
	if err := pr.err(); err != nil {
		return ScorecardView{}, err
	}

	cols := append(append([]period.Period{}, vr.Periods...), vr.YTD...)
	waitClose := s.startCloseIndex(ctx, p, sc.ID)
	in, err := s.loadInput(ctx, *p.Tenant, sc.ID, fiscalYears(true, cols...))
	if err != nil {
		return ScorecardView{}, err
	}
	if vr.Restate != "" {
		found := false
		for _, v := range in.Versions {
			if v.ID == vr.Restate {
				found = true
				break
			}
		}
		if !found {
			return ScorecardView{}, badRequest("request validation failed", detail{Path: "restate", Message: "not a methodology version of this scorecard"})
		}
		if err := s.restateDerived(ctx, *p.Tenant, sc.ID, in, vr.Restate, fiscalYears(true, cols...)); err != nil {
			return ScorecardView{}, err
		}
	}
	view, err := engine.Compute(in, vr)
	if err != nil {
		return ScorecardView{}, err
	}

	// Scope is evaluated as of the latest month the view shows.
	var asOf period.Period
	for _, c := range cols {
		if m, ok := lastMonth(in.Cal, c); ok && (asOf == (period.Period{}) || monthBefore(asOf, m)) {
			asOf = m
		}
	}
	cutoffs, err := s.viewCutoffs(ctx, p.Tenant.ID, in, vr.Periods)
	if err != nil {
		return ScorecardView{}, err
	}
	acc := newAccess(p, in, periodlock.Set{})
	out := apiView(view, func(r engine.Row) bool {
		return acc.canRead(r.SubjectID, []string{r.MetricKey}, asOf)
	}, cutoffs)
	setRcaIdeal(&out, in, vr)
	ci, ok, err := awaitCloseIndex(ctx, waitClose, p, sc.ID)
	if err != nil {
		return ScorecardView{}, err
	}
	if ok {
		ci.viewClose(&out, asOf)
	} else {
		out.CloseUnavailable = new(true)
	}
	if !summaries || !hasCompanyRows(out, in, vr.Periods) {
		return out, nil
	}
	// The requirement is judged from every subject on live numbers: the
	// view itself serves when it is that, else the explainer computes its
	// own (from a fresh input when the view was restated).
	opts := explainOpts{in: in}
	switch {
	case vr.Restate != "":
		opts = explainOpts{noStale: true}
	case len(vr.SubjectIDs) == 0 && len(vr.MetricKeys) == 0 && vr.Structure == engine.StructureAsOf:
		opts.view = &view
	}
	e, err := s.newExplainer(ctx, p, sc.ID, vr.Periods, opts)
	if err != nil {
		return ScorecardView{}, err
	}
	if err := annotateSummaries(&out, e); err != nil {
		return ScorecardView{}, err
	}
	return out, nil
}
