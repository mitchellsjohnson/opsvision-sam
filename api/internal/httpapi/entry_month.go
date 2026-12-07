package httpapi

import (
	"context"
	"sort"

	"opsvision/internal/auth"
	"opsvision/internal/domain"
	"opsvision/internal/engine"
	"opsvision/internal/entryimport"
	"opsvision/internal/period"
)

// writeDenial is the data-entry write rule for one row: the caller's scope
// must cover the subject for a metric using the measure as of month, and
// only admins may type over a measure derived from records. The grid's
// canEdit, a batch save and an import all decide with it.
func writeDenial(acc *access, vi *versionIndex, admin bool, subjectID, measure string, month period.Period) entryimport.Denial {
	switch {
	case !acc.canWrite(subjectID, vi.uses[measure], month):
		return entryimport.DeniedScope
	case vi.derived(measure) && !admin:
		return entryimport.DeniedDerived
	}
	return entryimport.Allowed
}

// entrySlot is one row Enter data shows a caller in a month.
type entrySlot struct {
	key        rowKey
	metricIdx  int
	measureIdx int
	subject    entrySubject
	metrics    []string
	derived    bool
	denial     entryimport.Denial
	stored     *domain.DataPoint
}

// entryMonth is what Enter data shows one caller in one month. The grid,
// the template download, and the import preview and apply all build it
// with loadEntryMonth, so which rows exist and which the caller may edit
// has one definition.
type entryMonth struct {
	in    *engine.Input
	acc   *access
	month period.Period
	// vi is the version in force in month, nil when there is none; then
	// there are no slots.
	vi *versionIndex
	// slots are the rows the caller may read, in grid order.
	slots []entrySlot
}

// loadEntryMonth lists the data-entry rows of one month: every measure of
// the metrics reported then, at each subject the metric is reported at.
// Quarterly, biannual, and annual metrics are reported in the last month of
// their period and carry that period. The stored data of month's fiscal
// year and of years is loaded.
func (s *Server) loadEntryMonth(ctx context.Context, p auth.Principal, scorecardID string, month period.Period, years []int) (*entryMonth, error) {
	load := []int{month.FY}
	for _, y := range years {
		if y != month.FY {
			load = append(load, y)
		}
	}
	sort.Ints(load)
	in, err := s.loadInput(ctx, *p.Tenant, scorecardID, load)
	if err != nil {
		return nil, err
	}
	return entryMonthOf(p, in, month), nil
}

// entryMonthOf is loadEntryMonth over an input already loaded.
func entryMonthOf(p auth.Principal, in *engine.Input, month period.Period) *entryMonth {
	em := &entryMonth{in: in, acc: newAccess(p, in), month: month}
	vi, ok := newVersionLookup(in).at(month)
	if !ok {
		return em
	}
	em.vi = vi

	stored := make(map[rowKey]domain.DataPoint, len(in.Data))
	for _, dp := range in.Data {
		stored[rowKey{dp.MeasureKey, dp.SubjectID, dp.Period}] = dp
	}

	subjects := entrySubjects(in, month)
	byKey := map[rowKey]*entrySlot{}
	var rows []*entrySlot
	for mi, m := range vi.v.Content.Metrics {
		g, ok := frequencyGrain(m.Frequency)
		if !ok {
			continue
		}
		dataPeriod := in.Cal.Parent(month, g)
		if end, ok := lastMonth(in.Cal, dataPeriod); !ok || end != month {
			continue
		}
		levels, kinds := map[string]bool{}, map[string]bool{}
		for _, r := range m.ReportedAt {
			switch r.Kind {
			case domain.SubjectLevel:
				levels[r.ID] = true
			case domain.SubjectItemKind:
				kinds[r.ID] = true
			}
		}
		for _, sub := range subjects {
			if !(sub.level != "" && levels[sub.level]) && !(sub.kind != "" && kinds[sub.kind]) {
				continue
			}
			for _, measure := range vi.idents[m.Key] {
				k := rowKey{measure, sub.id, dataPeriod}
				r, exists := byKey[k]
				if !exists {
					r = &entrySlot{key: k, metricIdx: mi, measureIdx: vi.measureIdx[measure], subject: sub}
					byKey[k] = r
					rows = append(rows, r)
				}
				r.metrics = append(r.metrics, m.Key)
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.metricIdx != b.metricIdx {
			return a.metricIdx < b.metricIdx
		}
		if a.measureIdx != b.measureIdx {
			return a.measureIdx < b.measureIdx
		}
		return a.subject.order < b.subject.order
	})

	admin := p.Membership.Role == domain.RoleAdmin
	for _, r := range rows {
		if !em.acc.canRead(r.subject.id, r.metrics, month) {
			continue
		}
		r.derived = vi.derived(r.key.measure)
		r.denial = writeDenial(em.acc, vi, admin, r.subject.id, r.key.measure, month)
		if dp, ok := stored[r.key]; ok {
			r.stored = &dp
		}
		em.slots = append(em.slots, *r)
	}
	return em
}

func (k rowKey) entryKey() entryimport.Key {
	return entryimport.Key{Measure: k.measure, Subject: k.subject, Period: k.p}
}

// board is what an import into the month is classified against.
func (em *entryMonth) board() entryimport.Board {
	cal := em.in.Cal
	b := entryimport.Board{
		Month:    em.month,
		Periods:  map[period.Period]bool{},
		Slots:    make(map[entryimport.Key]entryimport.Slot, len(em.slots)),
		Stored:   make(map[entryimport.Key]domain.DataPoint, len(em.in.Data)),
		Subjects: map[string]string{},
		Measures: map[string]string{},
	}
	for _, g := range []period.Grain{period.Month, period.Quarter, period.Half, period.Year} {
		p := cal.Parent(em.month, g)
		if end, ok := lastMonth(cal, p); ok && end == em.month {
			b.Periods[p] = true
		}
	}
	for _, sl := range em.slots {
		k := sl.key.entryKey()
		b.Slots[k] = entryimport.Slot{Key: k, Denial: sl.denial, Current: sl.stored}
	}
	for _, dp := range em.in.Data {
		b.Stored[entryimport.Key{Measure: dp.MeasureKey, Subject: dp.SubjectID, Period: dp.Period}] = dp
	}
	for _, id := range em.in.Tree.UnitIDs() {
		u, _ := em.in.Tree.Unit(id)
		b.Subjects[id] = u.Name
	}
	for _, it := range em.in.Items {
		b.Subjects[it.ID] = it.Name
	}
	for _, v := range em.in.Versions {
		for _, m := range v.Content.Measures {
			b.Measures[m.Key] = m.Name
		}
	}
	if em.vi != nil {
		for _, m := range em.vi.v.Content.Measures {
			b.Measures[m.Key] = m.Name
		}
	}
	vers := newVersionLookup(em.in)
	b.Readable = func(k entryimport.Key) bool {
		vi, ok := vers.at(k.Period)
		if !ok {
			return false
		}
		month, ok := lastMonth(cal, k.Period)
		return ok && em.acc.canRead(k.Subject, vi.uses[k.Measure], month)
	}
	return b
}
