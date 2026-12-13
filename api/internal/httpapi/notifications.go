package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/notify"
	"opsvision/internal/store"
)

// webhookStatus is the API form of a stored webhook. It carries the host
// and the last 4 characters of the URL, never the URL.
func webhookStatus(w domain.SlackWebhook) SlackWebhookStatus {
	host, last4, at, by := w.Host, w.Last4, w.UpdatedAt, w.UpdatedBy
	return SlackWebhookStatus{Configured: true, Host: &host, Last4: &last4, UpdatedAt: &at, UpdatedBy: &by}
}

// webhookAudit is what the audit log records of a webhook: that one is
// configured, its host and when, not any part of the URL.
type webhookAudit struct {
	Configured bool      `json:"configured"`
	Host       string    `json:"host"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

func auditOfWebhook(w domain.SlackWebhook) webhookAudit {
	return webhookAudit{Configured: true, Host: w.Host, UpdatedAt: w.UpdatedAt}
}

const msgWebhookURL = "must be a Slack incoming webhook URL, such as https://hooks.slack.com/services/T…/B…/…"

// GetSlackWebhook reports whether the active tenant has a Slack webhook.
func (s *Server) GetSlackWebhook(ctx context.Context, _ GetSlackWebhookRequestObject) (GetSlackWebhookResponseObject, error) {
	p, err := tenantAdmin(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.store.GetSlackWebhook(ctx, p.Tenant.ID)
	if errors.Is(err, store.ErrNotFound) {
		return GetSlackWebhook200JSONResponse{Configured: false}, nil
	}
	if err != nil {
		return nil, err
	}
	return GetSlackWebhook200JSONResponse(webhookStatus(w)), nil
}

// PutSlackWebhook validates the URL strictly, then stores it sealed under
// the tenant.
func (s *Server) PutSlackWebhook(ctx context.Context, req PutSlackWebhookRequestObject) (PutSlackWebhookResponseObject, error) {
	p, err := tenantAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if err := inWebApp(p, "the Slack webhook can only be changed in the web app"); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("request body is required")
	}
	url := req.Body.WebhookUrl
	host, err := notify.SlackHost(url)
	if err != nil {
		var pr problems
		pr.add("webhookUrl", msgWebhookURL)
		return nil, pr.err()
	}
	if s.sealer == nil {
		return nil, notificationsUnavailable("The Slack webhook cannot be saved: this server has no credential encryption configured.")
	}
	sealed, err := s.sealer.Seal(ctx, []byte(url), notify.WebhookContext(p.Tenant.ID))
	if err != nil {
		slog.Error("httpapi: could not seal a Slack webhook", "tenant", p.Tenant.ID, "err", err)
		return nil, notificationsUnavailable("Couldn't save the webhook right now. Try again later.")
	}
	var before any
	prev, err := s.store.GetSlackWebhook(ctx, p.Tenant.ID)
	switch {
	case err == nil:
		before = auditOfWebhook(prev)
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	w := domain.SlackWebhook{Sealed: sealed, Host: host, Last4: url[len(url)-4:], UpdatedBy: p.UserID, UpdatedAt: s.now()}
	if err := s.store.PutSlackWebhook(ctx, p.Tenant.ID, w); err != nil {
		return nil, err
	}
	if err := s.audit(ctx, p, p.Tenant.ID, "slack_webhook.put", "slack_webhook", p.Tenant.ID, before, auditOfWebhook(w)); err != nil {
		return nil, err
	}
	return PutSlackWebhook200JSONResponse(webhookStatus(w)), nil
}

// DeleteSlackWebhook removes the tenant's webhook.
func (s *Server) DeleteSlackWebhook(ctx context.Context, _ DeleteSlackWebhookRequestObject) (DeleteSlackWebhookResponseObject, error) {
	p, err := tenantAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if err := inWebApp(p, "the Slack webhook can only be changed in the web app"); err != nil {
		return nil, err
	}
	prev, err := s.store.GetSlackWebhook(ctx, p.Tenant.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("no Slack webhook is saved")
	}
	if err != nil {
		return nil, err
	}
	if err := s.store.DeleteSlackWebhook(ctx, p.Tenant.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, notFound("no Slack webhook is saved")
		}
		return nil, err
	}
	if err := s.audit(ctx, p, p.Tenant.ID, "slack_webhook.delete", "slack_webhook", p.Tenant.ID, auditOfWebhook(prev), nil); err != nil {
		return nil, err
	}
	return DeleteSlackWebhook204Response{}, nil
}

const slackTestTimeout = 20 * time.Second

// TestSlackWebhook posts a test message to the saved webhook.
func (s *Server) TestSlackWebhook(ctx context.Context, _ TestSlackWebhookRequestObject) (TestSlackWebhookResponseObject, error) {
	p, err := tenantAdmin(ctx)
	if err != nil {
		return nil, err
	}
	if err := inWebApp(p, "the Slack webhook can only be tested in the web app"); err != nil {
		return nil, err
	}
	w, err := s.store.GetSlackWebhook(ctx, p.Tenant.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("no Slack webhook is saved")
	}
	if err != nil {
		return nil, err
	}
	if s.sealer == nil || s.slack == nil {
		return nil, notificationsUnavailable("Slack messages are not available on this server.")
	}
	url, err := s.openWebhook(ctx, p.Tenant.ID, w)
	if err != nil {
		return nil, notificationsUnavailable("The saved webhook cannot be opened. Save it again.")
	}
	ctx, cancel := context.WithTimeout(ctx, slackTestTimeout)
	defer cancel()
	text := "This is a test message from OpsVision for *" + notify.EscapeSlack(p.Tenant.Name) + "*. Close reminders will be posted here."
	err = s.slack.Post(ctx, url, text)
	var se *notify.SlackStatusError
	switch {
	case err == nil:
		return TestSlackWebhook204Response{}, nil
	case errors.As(err, &se) && se.Rejected():
		return nil, badRequest("Slack refused the webhook. It may have been revoked; save a new one.")
	default:
		slog.Warn("httpapi: Slack test message failed", "tenant", p.Tenant.ID, "err", err)
		return nil, notificationsUnavailable("Slack could not be reached. Try again later.")
	}
}

// openWebhook decrypts a tenant's stored webhook URL.
func (s *Server) openWebhook(ctx context.Context, tenantID string, w domain.SlackWebhook) (string, error) {
	b, err := s.sealer.Open(ctx, w.Sealed, notify.WebhookContext(tenantID))
	if err != nil {
		return "", err
	}
	return string(b), nil
}
