package dynamostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

type periodLockItem struct {
	keys
	ScorecardID string `dynamodbav:"ScorecardID"`
	Period      string `dynamodbav:"Period"`
	LockedBy    string `dynamodbav:"LockedBy"`
	LockedAt    string `dynamodbav:"LockedAt"`
	Reason      string `dynamodbav:"Reason"`
}

func (i periodLockItem) domain() (domain.PeriodLock, error) {
	p, err := period.Parse(i.Period)
	if err != nil {
		return domain.PeriodLock{}, fmt.Errorf("dynamostore: decode period lock: %w", err)
	}
	at, err := time.Parse(time.RFC3339Nano, i.LockedAt)
	if err != nil {
		return domain.PeriodLock{}, fmt.Errorf("dynamostore: decode period lock: %w", err)
	}
	return domain.PeriodLock{ScorecardID: i.ScorecardID, Period: p, LockedBy: i.LockedBy, LockedAt: at, Reason: i.Reason}, nil
}

func (s *Store) ListPeriodLocks(ctx context.Context, tenantID, scorecardID string) ([]domain.PeriodLock, error) {
	items, err := listPrefix[periodLockItem](ctx, s, tenantPK(tenantID), periodLockPrefix(scorecardID))
	if err != nil {
		return nil, err
	}
	out := make([]domain.PeriodLock, 0, len(items))
	for _, it := range items {
		l, err := it.domain()
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	store.SortPeriodLocks(out)
	return out, nil
}

func (s *Store) PutPeriodLock(ctx context.Context, tenantID string, l domain.PeriodLock) (domain.PeriodLock, bool, error) {
	pk, sk := tenantPK(tenantID), periodLockSK(l.ScorecardID, l.Period)
	item := periodLockItem{
		keys:        keys{PK: pk, SK: sk},
		ScorecardID: l.ScorecardID,
		Period:      l.Period.String(),
		LockedBy:    l.LockedBy,
		LockedAt:    l.LockedAt.UTC().Format(time.RFC3339Nano),
		Reason:      l.Reason,
	}
	err := s.put(ctx, item, notExists, nil, nil)
	switch {
	case errors.Is(err, errConditionFailed):
		cur, err := get[periodLockItem](ctx, s, pk, sk)
		if err != nil {
			return domain.PeriodLock{}, false, err
		}
		stored, err := cur.domain()
		return stored, false, err
	case err != nil:
		return domain.PeriodLock{}, false, err
	}
	stored, err := item.domain()
	return stored, true, err
}

func (s *Store) DeletePeriodLock(ctx context.Context, tenantID, scorecardID string, month period.Period) (domain.PeriodLock, bool, error) {
	pk, sk := tenantPK(tenantID), periodLockSK(scorecardID, month)
	cur, err := get[periodLockItem](ctx, s, pk, sk)
	if errors.Is(err, store.ErrNotFound) {
		return domain.PeriodLock{}, false, nil
	}
	if err != nil {
		return domain.PeriodLock{}, false, err
	}
	existed, err := cur.domain()
	if err != nil {
		return domain.PeriodLock{}, false, err
	}
	_, err = s.client.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName:           &s.table,
		Key:                 s.keyOf(pk, sk),
		ConditionExpression: ptrTo("attribute_exists(PK)"),
	})
	if isConditionFailed(err) {
		return domain.PeriodLock{}, false, nil
	}
	if err != nil {
		return domain.PeriodLock{}, false, fmt.Errorf("dynamostore: delete period lock: %w", err)
	}
	return existed, true, nil
}
