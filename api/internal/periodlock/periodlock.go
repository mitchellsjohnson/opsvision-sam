// Package periodlock answers, for every data-write path, whether a scorecard
// period is locked. A month is locked by an admin; a quarter, half, or
// fiscal year is locked when its last month is.
package periodlock

import (
	"context"
	"fmt"
	"slices"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

// Set is one scorecard's locks. The zero Set locks nothing.
type Set struct {
	byMonth map[period.Period]domain.PeriodLock
}

func New(locks []domain.PeriodLock) Set {
	s := Set{byMonth: make(map[period.Period]domain.PeriodLock, len(locks))}
	for _, l := range locks {
		s.byMonth[store.LastMonth(l.Period)] = l
	}
	return s
}

func Load(ctx context.Context, st store.PeriodLockStore, tenantID, scorecardID string) (Set, error) {
	ls, err := st.ListPeriodLocks(ctx, tenantID, scorecardID)
	if err != nil {
		return Set{}, fmt.Errorf("periodlock: list locks of scorecard %s: %w", scorecardID, err)
	}
	return New(ls), nil
}

// Covering returns the lock of p's last month, if it is locked.
func (s Set) Covering(p period.Period) (domain.PeriodLock, bool) {
	l, ok := s.byMonth[store.LastMonth(p)]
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
// otherwise a *store.PeriodLockedError naming the locked months.
func (s Set) Refuse(admin bool, ps ...period.Period) error {
	if admin {
		return nil
	}
	if ms := s.Months(ps...); len(ms) > 0 {
		return &store.PeriodLockedError{Months: ms}
	}
	return nil
}

// Frozen is the predicate recalculation skips periods by: a period is frozen
// when it is locked, unless its last month is one of the months in wrote (an
// admin's own writes in the same request).
func (s Set) Frozen(wrote ...period.Period) func(period.Period) bool {
	exempt := map[period.Period]bool{}
	for _, p := range wrote {
		exempt[store.LastMonth(p)] = true
	}
	return func(p period.Period) bool {
		_, locked := s.Covering(p)
		return locked && !exempt[store.LastMonth(p)]
	}
}
