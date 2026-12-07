package memstore

import (
	"context"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

type lockKey struct {
	scorecard string
	month     period.Period
}

// ListPeriodLocks implements store.PeriodLockStore.
func (s *Store) ListPeriodLocks(_ context.Context, tenantID, scorecardID string) ([]domain.PeriodLock, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []domain.PeriodLock{}
	for k, l := range s.read(tenantID).locks {
		if k.scorecard == scorecardID {
			out = append(out, l)
		}
	}
	store.SortPeriodLocks(out)
	return out, nil
}

// PutPeriodLock implements store.PeriodLockStore.
func (s *Store) PutPeriodLock(_ context.Context, tenantID string, l domain.PeriodLock) (domain.PeriodLock, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	td := s.tenant(tenantID)
	if td.locks == nil {
		td.locks = map[lockKey]domain.PeriodLock{}
	}
	k := lockKey{l.ScorecardID, l.Period}
	if cur, ok := td.locks[k]; ok {
		return cur, false, nil
	}
	td.locks[k] = l
	return l, true, nil
}

// DeletePeriodLock implements store.PeriodLockStore.
func (s *Store) DeletePeriodLock(_ context.Context, tenantID, scorecardID string, month period.Period) (domain.PeriodLock, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	td := s.read(tenantID)
	k := lockKey{scorecardID, month}
	cur, ok := td.locks[k]
	if !ok {
		return domain.PeriodLock{}, false, nil
	}
	delete(td.locks, k)
	return cur, true, nil
}
