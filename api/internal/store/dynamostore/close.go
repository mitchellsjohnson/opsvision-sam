package dynamostore

import (
	"context"
	"errors"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/store"
)

// closeConfigItem stores one scorecard's close config in the tenant partition.
type closeConfigItem struct {
	keys
	ScorecardID string    `dynamodbav:"ScorecardID"`
	Revision    int       `dynamodbav:"Revision"`
	UpdatedBy   string    `dynamodbav:"UpdatedBy,omitempty"`
	UpdatedAt   time.Time `dynamodbav:"UpdatedAt"`
	Body        string    `dynamodbav:"Body"`
}

// newCloseConfigItem expects c to have passed Validate, which bounds the
// body to fit one item.
func newCloseConfigItem(tid string, c domain.CloseConfig, revision int) closeConfigItem {
	return closeConfigItem{
		keys:        keys{PK: tenantPK(tid), SK: closeConfigSK(c.ScorecardID)},
		ScorecardID: c.ScorecardID,
		Revision:    revision,
		UpdatedBy:   c.UpdatedBy,
		UpdatedAt:   c.UpdatedAt,
		Body:        string(c.Body()),
	}
}

func (i closeConfigItem) domain() (domain.CloseConfig, error) {
	c := domain.CloseConfig{
		ScorecardID: i.ScorecardID,
		Revision:    i.Revision,
		UpdatedBy:   i.UpdatedBy,
		UpdatedAt:   i.UpdatedAt,
	}
	if err := c.SetBody([]byte(i.Body)); err != nil {
		return domain.CloseConfig{}, err
	}
	return c, nil
}

// GetCloseConfig implements store.CloseStore.
func (s *Store) GetCloseConfig(ctx context.Context, tenantID, scorecardID string) (domain.CloseConfig, error) {
	it, err := get[closeConfigItem](ctx, s, tenantPK(tenantID), closeConfigSK(scorecardID))
	if err != nil {
		return domain.CloseConfig{}, err
	}
	return it.domain()
}

// PutCloseConfig implements store.CloseStore.
func (s *Store) PutCloseConfig(ctx context.Context, tenantID string, cfg domain.CloseConfig, expectedRevision int) (domain.CloseConfig, error) {
	if err := cfg.Validate(); err != nil {
		return domain.CloseConfig{}, err
	}
	if expectedRevision < 0 {
		return domain.CloseConfig{}, store.ErrConflict
	}
	it := newCloseConfigItem(tenantID, cfg, expectedRevision+1)
	cond, names, values := notExists, map[string]string(nil), avMap(nil)
	if expectedRevision > 0 {
		cond = "#r = :r"
		names = map[string]string{"#r": "Revision"}
		values = avMap{":r": num(expectedRevision)}
	}
	if err := s.put(ctx, it, cond, names, values); errors.Is(err, errConditionFailed) {
		return domain.CloseConfig{}, store.ErrConflict
	} else if err != nil {
		return domain.CloseConfig{}, err
	}
	return it.domain()
}
