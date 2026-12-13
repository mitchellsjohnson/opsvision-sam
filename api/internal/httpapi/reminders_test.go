package httpapi

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// seedReminders sets up the September close of seedCloseSeptember with
// owners: on_time_pct to the contributor, app_defects to the viewer. Today is
// Thu 2026-10-15: on-time (due Mon 10-12) is blank for prod-2 and in its
// overdue stage; app_defects (due Wed 10-28) is blank and not yet near.
func seedReminders(t *testing.T) *notifyEnv {
	t.Helper()
	n := newNotifyEnv(t)
	seedCloseSeptember(t, n.testEnv)
	assign(t, n.testEnv, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct"}})
	assign(t, n.testEnv, map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"app_defects"}})
	return n
}

func (n *notifyEnv) setToday(y int, m time.Month, d int) {
	at := time.Date(y, m, d, 12, 0, 0, 0, time.UTC)
	n.api.now = func() time.Time { return at }
}

func (n *notifyEnv) putWebhook(t *testing.T) {
	t.Helper()
	n.expect(t, 200, n.tokens["t1-admin"], "PUT", "/notifications/slack", map[string]string{"webhookUrl": exampleWebhook}, nil)
}

func TestRemindersEmailTheOwner(t *testing.T) {
	n := seedReminders(t)
	res, err := n.api.RunReminders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Emails != 1 || res.SlackPosts != 0 || res.Failed != 0 {
		t.Fatalf("result = %+v", res)
	}
	msgs := n.email.messages()
	if len(msgs) != 1 {
		t.Fatalf("emails = %+v", msgs)
	}
	m := msgs[0]
	if len(m.To) != 1 || m.To[0] != "u-t1-contributor@example.test" {
		t.Errorf("to = %v", m.To)
	}
	for _, want := range []string{"On-time delivery (Product Two)", "overdue since Mon, Oct 12", "September 2026", "https://app.example.test/scorecards/delivery/close?period=2026-M09", "User u-t1-contributor"} {
		if !strings.Contains(m.Body, want) {
			t.Errorf("the email lacks %q:\n%s", want, m.Body)
		}
	}
	if strings.Contains(m.Body, "Product One") {
		t.Errorf("the email names a received number:\n%s", m.Body)
	}
	if !strings.Contains(m.Subject, "overdue") {
		t.Errorf("subject = %q", m.Subject)
	}
}

func TestRemindersAreSentOncePerOccurrence(t *testing.T) {
	n := seedReminders(t)
	n.putWebhook(t)
	if _, err := n.api.RunReminders(context.Background()); err != nil {
		t.Fatal(err)
	}
	res, err := n.api.RunReminders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Emails != 0 || res.SlackPosts != 0 || res.Skipped != 2 {
		t.Errorf("second run = %+v, want everything skipped", res)
	}
	if got := len(n.email.messages()); got != 1 {
		t.Errorf("%d emails after two runs, want 1", got)
	}
	if got := len(n.slack.all()); got != 1 {
		t.Errorf("%d posts after two runs, want 1", got)
	}

	// The next stage is another occurrence: the Friday after, still overdue
	// (same stage, same key) sends nothing; the upcoming stage of the other
	// metric sends once, on its own day.
	n.setToday(2026, time.October, 16)
	if res, _ := n.api.RunReminders(context.Background()); res.Emails != 0 {
		t.Errorf("the next day of the same stage sent %+v", res)
	}
	n.setToday(2026, time.October, 27) // the day before app_defects is due
	res, err = n.api.RunReminders(context.Background())
	if err != nil || res.Emails != 1 {
		t.Fatalf("upcoming run = %+v, %v", res, err)
	}
	msgs := n.email.messages()
	if last := msgs[len(msgs)-1]; last.To[0] != "u-t1-viewer@example.test" || !strings.Contains(last.Body, "Pay") || !strings.Contains(last.Body, "due Wed, Oct 28") {
		t.Errorf("upcoming email = %+v", last)
	}
	n.setToday(2026, time.October, 28)
	if res, _ := n.api.RunReminders(context.Background()); res.Emails != 1 {
		t.Errorf("the due-day run sent %+v", res)
	}
}

func TestRemindersPostToSlackOnlyWhenSet(t *testing.T) {
	n := seedReminders(t)
	if _, err := n.api.RunReminders(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := n.slack.all(); len(got) != 0 {
		t.Fatalf("posts without a webhook: %+v", got)
	}

	// Saving the webhook makes the same reminders post, once, the next run.
	n.putWebhook(t)
	res, err := n.api.RunReminders(context.Background())
	if err != nil || res.SlackPosts != 1 || res.Emails != 0 {
		t.Fatalf("run after saving the webhook = %+v, %v", res, err)
	}
	posts := n.slack.all()
	if posts[0].url != exampleWebhook {
		t.Errorf("posted to %q", posts[0].url)
	}
	for _, want := range []string{"On-time delivery (Product Two)", "User u-t1-contributor", "overdue since Mon, Oct 12", "Open the close board"} {
		if !strings.Contains(posts[0].text, want) {
			t.Errorf("the post lacks %q: %s", want, posts[0].text)
		}
	}

	// Removing it returns to email only.
	n.expect(t, 204, n.tokens["t1-admin"], "DELETE", "/notifications/slack", nil, nil)
	n.setToday(2026, time.October, 28)
	if _, err := n.api.RunReminders(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := len(n.slack.all()); got != 1 {
		t.Errorf("%d posts after the webhook was removed", got)
	}
}

func TestRemindersSlackEscapesNames(t *testing.T) {
	n := seedReminders(t)
	n.putWebhook(t)
	m, err := n.store.GetMembership(context.Background(), "t1", "u-t1-contributor")
	if err != nil {
		t.Fatal(err)
	}
	m.Name = "<!channel> & co"
	if err := n.store.PutMembership(context.Background(), "t1", m); err != nil {
		t.Fatal(err)
	}
	if _, err := n.api.RunReminders(context.Background()); err != nil {
		t.Fatal(err)
	}
	text := n.slack.all()[0].text
	if strings.Contains(text, "<!channel>") || !strings.Contains(text, "&lt;!channel&gt; &amp; co") {
		t.Errorf("the post does not escape the name: %s", text)
	}
}

func TestRemindersStopForALockedPeriod(t *testing.T) {
	n := seedReminders(t)
	n.putWebhook(t)
	lockMonth(t, n.testEnv, "delivery", "2026-M09")
	res, err := n.api.RunReminders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res != (RemindersResult{}) || len(n.email.messages()) != 0 || len(n.slack.all()) != 0 {
		t.Errorf("a locked month sent reminders: %+v", res)
	}

	// Unlocking brings them back.
	unlockMonth(t, n.testEnv, "delivery", "2026-M09")
	if res, _ := n.api.RunReminders(context.Background()); res.Emails != 1 || res.SlackPosts != 1 {
		t.Errorf("after unlocking: %+v", res)
	}
}

func TestRemindersSkipWhatNeedsNone(t *testing.T) {
	n := seedReminders(t)
	// Received and not-applicable numbers get nothing: fill in prod-2's.
	n.expect(t, 200, n.tokens["t1-admin"], "POST", "/scorecards/delivery/data:batch", batchBody(
		wr("committed", "prod-2", "2026-M09", 10, 0),
	), nil)
	// An unowned metric and a former owner get nothing.
	assign(t, n.testEnv, map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"app_defects"}})
	if err := n.store.DeleteMembership(context.Background(), "t1", "u-t1-viewer"); err != nil {
		t.Fatal(err)
	}
	res, err := n.api.RunReminders(context.Background())
	if err != nil || res.Emails != 0 || res.Failed != 0 {
		t.Fatalf("result = %+v, %v", res, err)
	}
	n.setToday(2026, time.October, 28)
	if res, _ := n.api.RunReminders(context.Background()); res.Emails != 0 {
		t.Errorf("a former owner was emailed: %+v", res)
	}
}

func TestRemindersNeedADueDate(t *testing.T) {
	n := newNotifyEnv(t)
	seedDelivery(t, n.testEnv)
	assign(t, n.testEnv, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct"}})
	if res, err := n.api.RunReminders(context.Background()); err != nil || res != (RemindersResult{}) {
		t.Errorf("owners without a due rule: %+v, %v", res, err)
	}
}

func TestRemindersRetryAFailedSend(t *testing.T) {
	n := seedReminders(t)
	n.putWebhook(t)
	n.email.err = errors.New("mail server down")
	res, err := n.api.RunReminders(context.Background())
	if err == nil || res.Failed != 1 || res.SlackPosts != 1 {
		t.Fatalf("run with a mail failure = %+v, %v (Slack is independent)", res, err)
	}
	n.email.err = nil
	res, err = n.api.RunReminders(context.Background())
	if err != nil || res.Emails != 1 || res.SlackPosts != 0 {
		t.Fatalf("retry = %+v, %v", res, err)
	}
}

func TestRemindersSlackFailureLeavesEmailAndRetries(t *testing.T) {
	n := seedReminders(t)
	n.putWebhook(t)
	n.slack.err = errors.New("slack down")
	res, err := n.api.RunReminders(context.Background())
	if err == nil || res.Emails != 1 || res.Failed != 1 {
		t.Fatalf("result = %+v, %v", res, err)
	}
	n.slack.err = nil
	if res, err := n.api.RunReminders(context.Background()); err != nil || res.SlackPosts != 1 || res.Emails != 0 {
		t.Errorf("retry = %+v, %v", res, err)
	}
}

func TestRemindersStayInTheirTenant(t *testing.T) {
	n := seedReminders(t)
	if _, err := n.api.RunReminders(context.Background()); err != nil {
		t.Fatal(err)
	}
	// t2 has no scorecard, no webhook and no claims.
	if _, err := n.store.GetSlackWebhook(context.Background(), "t2"); err == nil {
		t.Error("t2 has a webhook")
	}
	for _, m := range n.email.messages() {
		if strings.Contains(m.To[0], "t2") {
			t.Errorf("t2 member emailed: %v", m.To)
		}
	}
}
