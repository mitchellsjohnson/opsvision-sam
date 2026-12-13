package memstore

import (
	"context"

	"opsvision/internal/domain"
	"opsvision/internal/store"
)

type commentKey struct{ scorecard, id string }

// GetCommentThread implements store.CommentStore.
func (s *Store) GetCommentThread(_ context.Context, tenantID, scorecardID, id string) (domain.CommentThread, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.read(tenantID).comments[commentKey{scorecardID, id}]
	if !ok {
		return domain.CommentThread{}, store.ErrNotFound
	}
	return t.Clone(), nil
}

// PutCommentThread implements store.CommentStore.
func (s *Store) PutCommentThread(_ context.Context, tenantID string, t domain.CommentThread, expectedRevision int) (domain.CommentThread, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	td := s.tenant(tenantID)
	if td.comments == nil {
		td.comments = map[commentKey]domain.CommentThread{}
	}
	key := commentKey{t.ScorecardID, t.ID}
	cur, exists := td.comments[key]
	switch {
	case expectedRevision < 0:
		return domain.CommentThread{}, store.ErrConflict
	case expectedRevision == 0 && exists:
		return domain.CommentThread{}, store.ErrConflict
	case expectedRevision > 0 && (!exists || cur.Revision != expectedRevision):
		return domain.CommentThread{}, store.ErrConflict
	}
	t = t.Clone()
	t.Revision = expectedRevision + 1
	td.comments[key] = t
	return t.Clone(), nil
}

// ListCommentThreads implements store.CommentStore.
func (s *Store) ListCommentThreads(_ context.Context, tenantID, scorecardID string) ([]domain.CommentThread, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []domain.CommentThread{}
	for k, t := range s.read(tenantID).comments {
		if k.scorecard == scorecardID {
			out = append(out, t.Clone())
		}
	}
	store.SortCommentThreads(out)
	return out, nil
}
