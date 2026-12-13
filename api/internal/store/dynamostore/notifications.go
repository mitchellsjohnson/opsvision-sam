package dynamostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"opsvision/internal/domain"
	"opsvision/internal/store"
)

// slackWebhookItem stores the tenant's sealed Slack incoming webhook.
type slackWebhookItem struct {
	keys
	Sealed    []byte    `dynamodbav:"Sealed"`
	Host      string    `dynamodbav:"Host"`
	Last4     string    `dynamodbav:"Last4"`
	UpdatedBy string    `dynamodbav:"UpdatedBy"`
	UpdatedAt time.Time `dynamodbav:"UpdatedAt"`
}

// reminderSentItem records one reminder occurrence as sent.
type reminderSentItem struct {
	keys
	SentAt time.Time `dynamodbav:"SentAt"`
}

// GetSlackWebhook implements store.NotificationStore.
func (s *Store) GetSlackWebhook(ctx context.Context, tenantID string) (domain.SlackWebhook, error) {
	it, err := get[slackWebhookItem](ctx, s, tenantPK(tenantID), skSlackWebhook)
	if err != nil {
		return domain.SlackWebhook{}, err
	}
	return domain.SlackWebhook{Sealed: it.Sealed, Host: it.Host, Last4: it.Last4, UpdatedBy: it.UpdatedBy, UpdatedAt: it.UpdatedAt}, nil
}

// PutSlackWebhook implements store.NotificationStore.
func (s *Store) PutSlackWebhook(ctx context.Context, tenantID string, w domain.SlackWebhook) error {
	return s.putPlain(ctx, slackWebhookItem{
		keys:      keys{PK: tenantPK(tenantID), SK: skSlackWebhook},
		Sealed:    w.Sealed,
		Host:      w.Host,
		Last4:     w.Last4,
		UpdatedBy: w.UpdatedBy,
		UpdatedAt: w.UpdatedAt,
	})
}

// DeleteSlackWebhook implements store.NotificationStore.
func (s *Store) DeleteSlackWebhook(ctx context.Context, tenantID string) error {
	_, err := s.client.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName:           &s.table,
		Key:                 s.keyOf(tenantPK(tenantID), skSlackWebhook),
		ConditionExpression: ptrTo("attribute_exists(PK)"),
	})
	if isConditionFailed(err) {
		return store.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("dynamostore: delete slack webhook: %w", err)
	}
	return nil
}

// ClaimReminder implements store.NotificationStore with a conditional put,
// so one of any number of concurrent callers wins.
func (s *Store) ClaimReminder(ctx context.Context, tenantID, key string, at time.Time) (bool, error) {
	err := s.put(ctx, reminderSentItem{
		keys:   keys{PK: tenantPK(tenantID), SK: reminderSentSK(key)},
		SentAt: at,
	}, notExists, nil, nil)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, errConditionFailed):
		return false, nil
	}
	return false, err
}

// ReleaseReminder implements store.NotificationStore.
func (s *Store) ReleaseReminder(ctx context.Context, tenantID, key string) error {
	if _, err := s.client.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: &s.table,
		Key:       s.keyOf(tenantPK(tenantID), reminderSentSK(key)),
	}); err != nil {
		return fmt.Errorf("dynamostore: release reminder: %w", err)
	}
	return nil
}
