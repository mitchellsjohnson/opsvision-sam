// Package periodlock answers, for every data-write path, whether a scorecard
// period is locked. A month is locked by an admin; a quarter, half, or
// fiscal year is locked when its last month is.
package periodlock

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

// Set is one scorecard's locks. The zero Set locks nothing.
type Set struct {
	byMonth map[period.Period]domain.PeriodLock
}

// New builds a Set from a scorecard's locks.
func New(locks []domain.PeriodLock) Set {
	s := Set{byMonth: make(map[period.Period]domain.PeriodLock, len(locks))}
	for _, l := range locks {
		s.byMonth[lastMonth(l.Period)] = l
	}
	return s
}

// Load reads one scorecard's locks.
func Load(ctx context.Context, st store.PeriodLockStore, tenantID, scorecardID string) (Set, error) {
	ls, err := st.ListPeriodLocks(ctx, tenantID, scorecardID)
	if err != nil {
		return Set{}, fmt.Errorf("periodlock: list locks of scorecard %s: %w", scorecardID, err)
	}
	return New(ls), nil
}

// lastMonth needs no calendar: periods are numbered in fiscal months.
func lastMonth(p period.Period) period.Period {
	fy, idx := store.RCAPeriodEnd(p)
	return period.Period{Grain: period.Month, FY: fy, Index: idx}
}

// Covering returns the lock of p's last month, if it is locked.
func (s Set) Covering(p period.Period) (domain.PeriodLock, bool) {
	l, ok := s.byMonth[lastMonth(p)]
	return l, ok
}

// Months returns the locked months covering ps, sorted and distinct.
func (s Set) Months(ps ...period.Period) []period.Period {
	var out []period.Period
	for _, p := range ps {
		if l, ok := s.Covering(p); ok && !slices.Contains(out, l.Period) {
			out = append(out, l.Period)
		}
	}
	slices.SortFunc(out, store.ComparePeriod)
	return out
}

// Refuse is nil when the caller is an admin or none of ps is locked, and
// otherwise a *Refusal naming the locked months.
func (s Set) Refuse(admin bool, ps ...period.Period) error {
	if admin {
		return nil
	}
	if ms := s.Months(ps...); len(ms) > 0 {
		return &Refusal{Months: ms}
	}
	return nil
}

// Frozen is the predicate recalculation skips periods by: a period is frozen
// when it is locked, unless its last month is one of the months in wrote (an
// admin's own writes in the same request).
func (s Set) Frozen(wrote ...period.Period) func(period.Period) bool {
	exempt := map[period.Period]bool{}
	for _, p := range wrote {
		exempt[lastMonth(p)] = true
	}
	return func(p period.Period) bool {
		_, locked := s.Covering(p)
		return locked && !exempt[lastMonth(p)]
	}
}

// Refusal is a non-admin write into locked months.
type Refusal struct {
	Months []period.Period // sorted, distinct, at least one
}

func (r *Refusal) Error() string {
	ms := make([]string, len(r.Months))
	for i, m := range r.Months {
		ms[i] = m.String()
	}
	return "period locked: " + strings.Join(ms, ", ")
}
