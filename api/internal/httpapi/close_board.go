package httpapi

import (
	"context"
	"fmt"
	"slices"

	"opsvision/internal/closing"
	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/period"
	"opsvision/internal/periodlock"
)

type closeItem struct {
	point    expectedPoint
	owner    closing.Owner
	due      closing.Due
	state    closing.State
	canEnter bool
}

type overrideKey struct {
	metric, subject string
	p               period.Period
}

func closeItems(in *engine.Input, vi *versionIndex, acc *access, admin bool, ci closeIndex, month period.Period, today domain.Date) []closeItem {
	stored := make(map[rowKey]domain.DataPoint, len(in.Data))
	for _, dp := range in.Data {
		stored[rowKey{dp.MeasureKey, dp.SubjectID, dp.Period}] = dp
	}
	overridden := make(map[overrideKey]bool, len(in.Overrides))
	for _, o := range in.Overrides {
		overridden[overrideKey{o.MetricKey, o.SubjectID, o.Period}] = true
	}
	var out []closeItem
	for _, pt := range expectedPoints(in, vi, month) {
		sub := pt.subject.id
		if !acc.canRead(sub, []string{pt.metric.Key}, month) {
			continue
		}
		a, ok := ci.resolve(pt.metric, sub, month)
		if !ok {
			continue
		}
		o := closing.OutcomeOf(pt.measures, func(k string) (domain.DataPoint, bool) {
			dp, ok := stored[rowKey{k, sub, pt.dataPeriod}]
			return dp, ok
		})
		out = append(out, closeItem{
			point: pt,
			owner: a.Owner,
			due:   a.Due,
			state: closing.StateOf(o, overridden[overrideKey{pt.metric.Key, sub, pt.dataPeriod}], a.Due, today),
			canEnter: slices.ContainsFunc(pt.measures, func(k string) bool {
				return entryEditable(acc, vi, admin, k, sub, month)
			}),
		})
	}
	return out
}

type ownerKind uint8

const (
	ownerAny ownerKind = iota
	ownerUnassigned
	ownerUser
)

type ownerFilter struct {
	kind   ownerKind
	userID string
}

func (f ownerFilter) matches(o closing.Owner) bool {
	switch f.kind {
	case ownerUnassigned:
		return o.State == closing.OwnerNone
	case ownerUser:
		return o.State != closing.OwnerNone && o.UserID == f.userID
	}
	return true
}

type boardFilter struct {
	owner  ownerFilter
	under  map[string]bool
	states closing.StateSet
}

func (f boardFilter) inView(it closeItem) bool {
	return f.owner.matches(it.owner) && (f.under == nil || f.under[it.point.subject.unit])
}

func parseBoardParams(pr *problems, q GetCloseBoardParams, callerID string) (period.Period, boardFilter) {
	var f boardFilter
	month, ok := parsePeriod(pr, "period", q.Period)
	if ok && month.Grain != period.Month {
		pr.add("period", "must be a month such as 2026-M10")
	}
	if q.Owner != nil {
		switch o := *q.Owner; o {
		case "":
			pr.add("owner", "must not be empty")
		case "me":
			f.owner = ownerFilter{kind: ownerUser, userID: callerID}
		case "unassigned":
			f.owner = ownerFilter{kind: ownerUnassigned}
		default:
			f.owner = ownerFilter{kind: ownerUser, userID: o}
		}
	}
	if q.State != nil {
		var states []closing.State
		for i, s := range *q.State {
			st, ok := parseCloseState(s)
			if !ok {
				pr.add(indexPath("state", i), "must be missing, late, received, overridden or not_applicable")
				continue
			}
			states = append(states, st)
		}
		f.states = closing.Of(states...)
	}
	return month, f
}

func parseScope(pr *problems, scope *string, in *engine.Input, month period.Period) map[string]bool {
	if scope == nil {
		return nil
	}
	id := *scope
	if _, known := in.Tree.Unit(id); !known || !in.Tree.ActiveAt(id, month) {
		pr.add("scope", "not an org unit active in %s", month)
		return nil
	}
	under := map[string]bool{id: true}
	for _, d := range in.Tree.DescendantsAt(id, month) {
		under[d] = true
	}
	return under
}

// GetCloseBoard is GET /v1/scorecards/{sc}/close-board.
func (s *Server) GetCloseBoard(ctx context.Context, req GetCloseBoardRequestObject) (GetCloseBoardResponseObject, error) {
	p, err := member(ctx)
	if err != nil {
		return nil, err
	}
	sc, err := s.scorecardOf(ctx, p.Tenant.ID, req.Sc)
	if err != nil {
		return nil, err
	}
	var pr problems
	month, f := parseBoardParams(&pr, req.Params, p.UserID)
	if err := pr.err(); err != nil {
		return nil, err
	}
	in, err := s.loadInput(ctx, *p.Tenant, sc.ID, fiscalYears(true, month))
	if err != nil {
		return nil, err
	}
	locks, err := periodlock.Load(ctx, s.store, p.Tenant.ID, sc.ID)
	if err != nil {
		return nil, err
	}
	acc := newAccess(p, in, locks)
	f.under = parseScope(&pr, req.Params.Scope, in, month)
	if err := pr.err(); err != nil {
		return nil, err
	}

	e, err := s.newExplainer(ctx, p, sc.ID, []period.Period{month}, explainOpts{in: in})
	if err != nil {
		return nil, err
	}
	summaries, sumCounts, err := e.readableItems(month)
	if err != nil {
		return nil, err
	}
	needed := slices.DeleteFunc(summaries, func(it metricItem) bool {
		return it.state != SummaryStateMissing && it.state != SummaryStateStale
	})
	e.sortItems(needed, month)
	today := closing.Today(s.now())
	board := CloseBoard{
		Period:        month.String(),
		AsOf:          Date{Time: today.Time},
		Rows:          []CloseBoardRow{},
		ExecSummaries: CloseBoardSummaries{Counts: sumCounts, Needed: make([]MetricSummary, 0, len(needed))},
	}
	if l, locked := locks.Covering(month); locked {
		pl := apiPeriodLock(l)
		board.Lock = &pl
	}
	for _, it := range needed {
		board.ExecSummaries.Needed = append(board.ExecSummaries.Needed, e.summaryOf(it, false))
	}

	vi, ok := newVersionLookup(in).at(month)
	if !ok {
		return GetCloseBoard200JSONResponse(board), nil
	}
	ci, err := s.loadCloseIndex(ctx, p, sc.ID)
	if err != nil {
		return nil, err
	}
	var counts closing.Counts
	for _, it := range closeItems(in, vi, acc, p.Membership.Role == domain.RoleAdmin, ci, month, today) {
		if !f.inView(it) {
			continue
		}
		counts.Add(it.state)
		if f.states.Has(it.state) {
			board.Rows = append(board.Rows, apiCloseRow(it))
		}
	}
	board.Counts = apiCloseCounts(counts)
	return GetCloseBoard200JSONResponse(board), nil
}

func apiCloseState(s closing.State) CloseState {
	switch s {
	case closing.Missing:
		return CloseStateMissing
	case closing.Late:
		return CloseStateLate
	case closing.Received:
		return CloseStateReceived
	case closing.Overridden:
		return CloseStateOverridden
	case closing.NotApplicable:
		return CloseStateNotApplicable
	}
	panic(fmt.Sprintf("httpapi: close state %d has no wire name", s))
}

func parseCloseState(v CloseState) (closing.State, bool) {
	for _, s := range closing.States {
		if apiCloseState(s) == v {
			return s, true
		}
	}
	return 0, false
}

func apiCloseCounts(c closing.Counts) CloseBoardCounts {
	return CloseBoardCounts{
		Total:         c.Total(),
		Missing:       c[closing.Missing],
		Late:          c[closing.Late],
		Received:      c[closing.Received],
		Overridden:    c[closing.Overridden],
		NotApplicable: c[closing.NotApplicable],
	}
}

func apiCloseRow(it closeItem) CloseBoardRow {
	row := CloseBoardRow{
		MetricKey:   it.point.metric.Key,
		MetricName:  it.point.metric.Name,
		SubjectId:   it.point.subject.id,
		SubjectName: it.point.subject.name,
		Period:      periodString(it.point.dataPeriod),
		State:       apiCloseState(it.state),
		CanEnter:    it.canEnter,
	}
	if it.owner.State != closing.OwnerNone {
		o := apiOwner(it.owner)
		row.Owner = &o
	}
	if it.due.Source != closing.DueNone {
		row.DueDate = &Date{Time: it.due.Date.Time}
	}
	return row
}
