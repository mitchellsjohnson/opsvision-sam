package memstore

import (
	"bytes"
	"context"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/store"
)

// GetSlackWebhook implements store.NotificationStore.
func (s *Store) GetSlackWebhook(_ context.Context, tenantID string) (domain.SlackWebhook, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	w := s.read(tenantID).slackWebhook
	if w == nil {
		return domain.SlackWebhook{}, store.ErrNotFound
	}
	out := *w
	out.Sealed = bytes.Clone(w.Sealed)
	return out, nil
}

// PutSlackWebhook implements store.NotificationStore.
func (s *Store) PutSlackWebhook(_ context.Context, tenantID string, w domain.SlackWebhook) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Sealed = bytes.Clone(w.Sealed)
	s.tenant(tenantID).slackWebhook = &w
	return nil
}

// DeleteSlackWebhook implements store.NotificationStore.
func (s *Store) DeleteSlackWebhook(_ context.Context, tenantID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	td := s.read(tenantID)
	if td.slackWebhook == nil {
		return store.ErrNotFound
	}
	s.tenant(tenantID).slackWebhook = nil
	return nil
}

// ClaimReminder implements store.NotificationStore.
func (s *Store) ClaimReminder(_ context.Context, tenantID, key string, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	td := s.tenant(tenantID)
	if _, ok := td.reminders[key]; ok {
		return false, nil
	}
	if td.reminders == nil {
		td.reminders = map[string]time.Time{}
	}
	td.reminders[key] = at
	return true, nil
}

// ReleaseReminder implements store.NotificationStore.
func (s *Store) ReleaseReminder(_ context.Context, tenantID, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.read(tenantID).reminders, key)
	return nil
}
