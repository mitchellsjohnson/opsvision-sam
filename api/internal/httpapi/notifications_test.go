package httpapi

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"opsvision/internal/assistant"
	"opsvision/internal/auth"
	"opsvision/internal/notify"
	"opsvision/internal/store"
)

const exampleWebhook = "https://hooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234ijklMNOP5678"

// fakeEmail and fakeSlack record what would be delivered.
type fakeEmail struct {
	mu   sync.Mutex
	sent []notify.EmailMessage
	err  error
}

func (f *fakeEmail) Send(_ context.Context, m notify.EmailMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, m)
	return nil
}

func (f *fakeEmail) messages() []notify.EmailMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]notify.EmailMessage(nil), f.sent...)
}

type slackPost struct{ url, text string }

type fakeSlack struct {
	mu    sync.Mutex
	posts []slackPost
	err   error
}

func (f *fakeSlack) Post(_ context.Context, url, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.posts = append(f.posts, slackPost{url, text})
	return nil
}

func (f *fakeSlack) all() []slackPost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]slackPost(nil), f.posts...)
}

type notifyEnv struct {
	*testEnv
	email  *fakeEmail
	slack  *fakeSlack
	sealer assistant.Sealer
}

func newNotifyEnv(t *testing.T) *notifyEnv {
	t.Helper()
	sealer, err := assistant.NewAESSealer(bytes.Repeat([]byte{5}, 32))
	if err != nil {
		t.Fatal(err)
	}
	n := &notifyEnv{email: &fakeEmail{}, slack: &fakeSlack{}, sealer: sealer}
	n.testEnv = newTestEnvDeps(t, nil, func(d *Deps) {
		d.Sealer = sealer
		d.Email = n.email
		d.Slack = n.slack
		d.AppOrigin = "https://app.example.test"
	})
	return n
}

type slackStatusBody struct {
	Configured bool    `json:"configured"`
	Host       *string `json:"host"`
	Last4      *string `json:"last4"`
	UpdatedBy  *string `json:"updatedBy"`
}

func TestSlackWebhookLifecycle(t *testing.T) {
	n := newNotifyEnv(t)
	admin := n.tokens["t1-admin"]
	ctx := context.Background()

	var st slackStatusBody
	n.expect(t, 200, admin, "GET", "/notifications/slack", nil, &st)
	if st.Configured {
		t.Fatalf("initial status = %+v", st)
	}

	status, raw := n.call(t, admin, "PUT", "/notifications/slack", map[string]string{"webhookUrl": exampleWebhook})
	if status != 200 {
		t.Fatalf("PUT: %d %s", status, raw)
	}
	if strings.Contains(string(raw), exampleWebhook) || strings.Contains(string(raw), "abcdEFGH1234") {
		t.Fatalf("PUT response has the URL: %s", raw)
	}
	status, raw = n.call(t, admin, "GET", "/notifications/slack", nil)
	if status != 200 || strings.Contains(string(raw), "services") || strings.Contains(string(raw), "ijklMNOP") {
		t.Fatalf("GET leaks the URL: %d %s", status, raw)
	}
	n.expect(t, 200, admin, "GET", "/notifications/slack", nil, &st)
	if !st.Configured || st.Host == nil || *st.Host != "hooks.slack.com" || st.Last4 == nil || *st.Last4 != "5678" || st.UpdatedBy == nil || *st.UpdatedBy != "u-t1-admin" {
		t.Fatalf("status = %+v", st)
	}

	// Sealed at rest, and only for this tenant.
	w, err := n.store.GetSlackWebhook(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(w.Sealed, []byte("hooks.slack.com")) || bytes.Contains(w.Sealed, []byte("abcdEFGH")) {
		t.Error("the stored webhook is not encrypted")
	}
	if got, err := n.sealer.Open(ctx, w.Sealed, notify.WebhookContext("t1")); err != nil || string(got) != exampleWebhook {
		t.Errorf("open for t1: %q, %v", got, err)
	}
	if _, err := n.sealer.Open(ctx, w.Sealed, notify.WebhookContext("t2")); err == nil {
		t.Error("the webhook opens for another tenant")
	}
	if _, err := n.store.GetSlackWebhook(ctx, "t2"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("t2 sees the webhook: %v", err)
	}

	// The audit log never has the URL.
	var audited bool
	for _, a := range n.audits(t, "t1") {
		if strings.HasPrefix(a.Action, "slack_webhook.") {
			audited = true
			if b := string(a.Before) + string(a.After); strings.Contains(b, "services") || strings.Contains(b, "5678") {
				t.Errorf("audit %s has URL material: %s", a.Action, b)
			}
		}
	}
	if !audited {
		t.Error("saving the webhook was not audited")
	}

	n.expect(t, 204, admin, "POST", "/notifications/slack/test", nil, nil)
	posts := n.slack.all()
	if len(posts) != 1 || posts[0].url != exampleWebhook || !strings.Contains(posts[0].text, "Tenant t1") {
		t.Errorf("test posts = %+v", posts)
	}

	n.expect(t, 204, admin, "DELETE", "/notifications/slack", nil, nil)
	n.expect(t, 200, admin, "GET", "/notifications/slack", nil, &st)
	if st.Configured {
		t.Errorf("status after delete = %+v", st)
	}
	n.expectError(t, 404, "not_found", admin, "DELETE", "/notifications/slack", nil)
	n.expectError(t, 404, "not_found", admin, "POST", "/notifications/slack/test", nil)
}

func TestSlackWebhookRejectsBadURLs(t *testing.T) {
	n := newNotifyEnv(t)
	admin := n.tokens["t1-admin"]
	for _, u := range []string{
		"", "http://hooks.slack.com/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"https://127.0.0.1/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"https://169.254.169.254/latest/meta-data",
		"https://localhost/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"https://hooks.slack.com.evil.test/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"https://hooks.slack.com@evil.test/services/T0ABC123/B0DEF456/abcdEFGH1234",
		"https://example.com/hook",
	} {
		e := n.expectError(t, 400, "invalid", admin, "PUT", "/notifications/slack", map[string]string{"webhookUrl": u})
		if u != "" && strings.Contains(e.Error.Message, u) {
			t.Errorf("the error repeats %q", u)
		}
	}
	if _, err := n.store.GetSlackWebhook(context.Background(), "t1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a refused URL was stored: %v", err)
	}
}

func TestSlackWebhookIsAdminOnly(t *testing.T) {
	n := newNotifyEnv(t)
	body := map[string]string{"webhookUrl": exampleWebhook}
	for _, role := range []string{"t1-contributor", "t1-viewer"} {
		tok := n.tokens[role]
		n.expectError(t, 403, "forbidden", tok, "GET", "/notifications/slack", nil)
		n.expectError(t, 403, "forbidden", tok, "PUT", "/notifications/slack", body)
		n.expectError(t, 403, "forbidden", tok, "DELETE", "/notifications/slack", nil)
		n.expectError(t, 403, "forbidden", tok, "POST", "/notifications/slack/test", nil)
	}
	// Another tenant's admin cannot see or change t1's webhook.
	n.expect(t, 200, n.tokens["t1-admin"], "PUT", "/notifications/slack", body, nil)
	var st slackStatusBody
	n.expect(t, 200, n.tokens["t2-admin"], "GET", "/notifications/slack", nil, &st)
	if st.Configured {
		t.Error("t2 sees t1's webhook")
	}
}

func TestSlackWebhookWithoutEncryption(t *testing.T) {
	e := newTestEnv(t)
	e.expectError(t, 503, "notifications_unavailable", e.tokens["t1-admin"], "PUT", "/notifications/slack", map[string]string{"webhookUrl": exampleWebhook})
}

func TestSlackWebhookTestFailures(t *testing.T) {
	n := newNotifyEnv(t)
	admin := n.tokens["t1-admin"]
	n.expect(t, 200, admin, "PUT", "/notifications/slack", map[string]string{"webhookUrl": exampleWebhook}, nil)

	n.slack.err = &notify.SlackStatusError{Status: 404}
	n.expectError(t, 400, "invalid", admin, "POST", "/notifications/slack/test", nil)
	n.slack.err = &notify.SlackStatusError{Status: 500}
	e := n.expectError(t, 503, "notifications_unavailable", admin, "POST", "/notifications/slack/test", nil)
	if strings.Contains(e.Error.Message, "services") {
		t.Error("the error has the URL")
	}
}

func TestSlackWebhookCannotBeChangedOutsideTheWebApp(t *testing.T) {
	n := newNotifyEnv(t)
	for _, ch := range []struct {
		name, channel string
		interactive   bool
	}{{"token", "", false}, {"mcp", "mcp", true}} {
		ctx := auth.WithPrincipal(context.Background(), principalOf(t, n.testEnv, "t1", "u-t1-admin", ch.channel, ch.interactive))
		calls := map[string]func() error{
			"Put": func() error {
				_, err := n.api.PutSlackWebhook(ctx, PutSlackWebhookRequestObject{Body: &PutSlackWebhookRequest{WebhookUrl: exampleWebhook}})
				return err
			},
			"Delete": func() error { _, err := n.api.DeleteSlackWebhook(ctx, DeleteSlackWebhookRequestObject{}); return err },
			"Test":   func() error { _, err := n.api.TestSlackWebhook(ctx, TestSlackWebhookRequestObject{}); return err },
		}
		for name, call := range calls {
			var ae *apiError
			if err := call(); !errors.As(err, &ae) || ae.status != http.StatusForbidden {
				t.Errorf("%s/%s: err = %v, want 403", ch.name, name, err)
			}
		}
	}
}
