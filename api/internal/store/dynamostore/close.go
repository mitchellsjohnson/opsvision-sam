package dynamostore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/store"
)

// maxCloseBody keeps a close config item under DynamoDB's 400 KB item limit
// with room for its keys and attribute names.
const maxCloseBody = 380_000

// closeConfigItem stores one scorecard's close config in the tenant partition.
type closeConfigItem struct {
	keys
	ScorecardID string    `dynamodbav:"ScorecardID"`
	Revision    int       `dynamodbav:"Revision"`
	UpdatedBy   string    `dynamodbav:"UpdatedBy,omitempty"`
	UpdatedAt   time.Time `dynamodbav:"UpdatedAt"`
	Body        string    `dynamodbav:"Body"`
}

type closeBody struct {
	Due     domain.DueRule                `json:"due,omitzero"`
	Metrics map[string]domain.MetricClose `json:"metrics,omitempty"`
}

func newCloseConfigItem(tid string, c domain.CloseConfig, revision int) (closeConfigItem, error) {
	body, err := json.Marshal(closeBody{Due: c.Due, Metrics: c.Metrics})
	if err != nil {
		return closeConfigItem{}, err
	}
	if len(body) > maxCloseBody {
		return closeConfigItem{}, fmt.Errorf("close config for scorecard %s is %d bytes, over the %d-byte limit", c.ScorecardID, len(body), maxCloseBody)
	}
	return closeConfigItem{
		keys:        keys{PK: tenantPK(tid), SK: closeConfigSK(c.ScorecardID)},
		ScorecardID: c.ScorecardID,
		Revision:    revision,
		UpdatedBy:   c.UpdatedBy,
		UpdatedAt:   c.UpdatedAt,
		Body:        string(body),
	}, nil
}

func (i closeConfigItem) domain() (domain.CloseConfig, error) {
	var b closeBody
	if err := json.Unmarshal([]byte(i.Body), &b); err != nil {
		return domain.CloseConfig{}, err
	}
	return domain.CloseConfig{
		ScorecardID: i.ScorecardID,
		Due:         b.Due,
		Metrics:     b.Metrics,
		Revision:    i.Revision,
		UpdatedBy:   i.UpdatedBy,
		UpdatedAt:   i.UpdatedAt,
	}, nil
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
	if expectedRevision < 0 {
		return domain.CloseConfig{}, store.ErrConflict
	}
	it, err := newCloseConfigItem(tenantID, cfg, expectedRevision+1)
	if err != nil {
		return domain.CloseConfig{}, err
	}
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
