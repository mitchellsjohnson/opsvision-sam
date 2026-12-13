package dynamostore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"opsvision/internal/domain"
	"opsvision/internal/store"
)

// commentItem is one comment thread in its scorecard's partition.
type commentItem struct {
	keys
	Body     string `dynamodbav:"Body"` // JSON domain.CommentThread
	Revision int    `dynamodbav:"Revision"`
}

func (i commentItem) domain() (domain.CommentThread, error) {
	var t domain.CommentThread
	if err := json.Unmarshal([]byte(i.Body), &t); err != nil {
		return domain.CommentThread{}, fmt.Errorf("dynamostore: decode comment thread: %w", err)
	}
	t.Revision = i.Revision
	return t, nil
}

// GetCommentThread implements store.CommentStore.
func (s *Store) GetCommentThread(ctx context.Context, tenantID, scorecardID, id string) (domain.CommentThread, error) {
	it, err := get[commentItem](ctx, s, commentPK(tenantID, scorecardID), commentSK(id))
	if err != nil {
		return domain.CommentThread{}, err
	}
	return it.domain()
}

// PutCommentThread implements store.CommentStore, conditioned on the stored
// revision.
func (s *Store) PutCommentThread(ctx context.Context, tenantID string, t domain.CommentThread, expectedRevision int) (domain.CommentThread, error) {
	if expectedRevision < 0 {
		return domain.CommentThread{}, store.ErrConflict
	}
	t.Revision = expectedRevision + 1
	body, err := json.Marshal(t)
	if err != nil {
		return domain.CommentThread{}, err
	}
	item := commentItem{
		keys:     keys{PK: commentPK(tenantID, t.ScorecardID), SK: commentSK(t.ID)},
		Body:     string(body),
		Revision: t.Revision,
	}
	cond, names, values := notExists, map[string]string(nil), avMap(nil)
	if expectedRevision > 0 {
		cond = "#r = :r"
		names = map[string]string{"#r": "Revision"}
		values = avMap{":r": num(expectedRevision)}
	}
	if err := s.put(ctx, item, cond, names, values); errors.Is(err, errConditionFailed) {
		return domain.CommentThread{}, store.ErrConflict
	} else if err != nil {
		return domain.CommentThread{}, err
	}
	return item.domain()
}

// ListCommentThreads implements store.CommentStore.
func (s *Store) ListCommentThreads(ctx context.Context, tenantID, scorecardID string) ([]domain.CommentThread, error) {
	raw, err := s.queryPK(ctx, commentPK(tenantID, scorecardID), prefixComment, true)
	if err != nil {
		return nil, err
	}
	items, err := unmarshalAll[commentItem](raw)
	if err != nil {
		return nil, err
	}
	out := make([]domain.CommentThread, 0, len(items))
	for _, it := range items {
		t, err := it.domain()
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	store.SortCommentThreads(out)
	return out, nil
}
