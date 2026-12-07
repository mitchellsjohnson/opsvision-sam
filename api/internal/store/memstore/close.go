package memstore

import (
	"context"

	"opsvision/internal/domain"
	"opsvision/internal/store"
)

// GetCloseConfig implements store.CloseStore.
func (s *Store) GetCloseConfig(_ context.Context, tenantID, scorecardID string) (domain.CloseConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c, ok := s.read(tenantID).closeConfigs[scorecardID]
	if !ok {
		return domain.CloseConfig{}, store.ErrNotFound
	}
	return c.Clone(), nil
}

// PutCloseConfig implements store.CloseStore.
func (s *Store) PutCloseConfig(_ context.Context, tenantID string, cfg domain.CloseConfig, expectedRevision int) (domain.CloseConfig, error) {
	if err := cfg.Validate(); err != nil {
		return domain.CloseConfig{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	td := s.tenant(tenantID)
	cur, exists := td.closeConfigs[cfg.ScorecardID]
	switch {
	case expectedRevision == 0:
		if exists {
			return domain.CloseConfig{}, store.ErrConflict
		}
	case expectedRevision < 0 || !exists || cur.Revision != expectedRevision:
		return domain.CloseConfig{}, store.ErrConflict
	}
	stored := cfg.Clone()
	stored.Revision = expectedRevision + 1
	if td.closeConfigs == nil {
		td.closeConfigs = map[string]domain.CloseConfig{}
	}
	td.closeConfigs[cfg.ScorecardID] = stored
	return stored.Clone(), nil
}
