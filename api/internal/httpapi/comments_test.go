package httpapi

import (
	"context"
	"errors"
	"strings"
	"testing"

	"opsvision/internal/domain"
	"opsvision/internal/notify"
)

const threadsPath = "/scorecards/delivery/comment-threads"

func cellTarget() map[string]any {
	return map[string]any{"kind": "data_point", "metricKey": "on_time_pct", "subjectId": "prod-1", "period": "2026-M10"}
}

func metricTarget() map[string]any {
	return map[string]any{"kind": "metric", "metricKey": "on_time_pct"}
}

func periodTarget() map[string]any { return map[string]any{"kind": "period", "period": "2026-M10"} }

func reportTarget() map[string]any { return map[string]any{"kind": "report", "period": "2026-M10"} }

func listQuery(target map[string]any) string {
	q := "?kind=" + target["kind"].(string)
	for _, k := range []string{"metricKey", "subjectId", "period"} {
		if v, ok := target[k]; ok {
			q += "&" + k + "=" + v.(string)
		}
	}
	return q
}

type commentEnv struct {
	*notifyEnv
}

func newCommentEnv(t *testing.T) *commentEnv {
	t.Helper()
	n := newNotifyEnv(t)
	seedDelivery(t, n.testEnv)
	return &commentEnv{n}
}

func (c *commentEnv) list(t *testing.T, token string, target map[string]any) CommentThreadList {
	t.Helper()
	var out CommentThreadList
	c.expect(t, 200, c.tokens[token], "GET", threadsPath+listQuery(target), nil, &out)
	return out
}

func (c *commentEnv) start(t *testing.T, token string, body map[string]any) CommentThread {
	t.Helper()
	var out CommentThread
	c.expect(t, 201, c.tokens[token], "POST", threadsPath, body, &out)
	return out
}

func TestCommentsOnEveryTarget(t *testing.T) {
	c := newCommentEnv(t)
	for _, target := range []map[string]any{cellTarget(), metricTarget(), periodTarget(), reportTarget()} {
		th := c.start(t, "t1-viewer", map[string]any{"target": target, "text": "Why is this low?"})
		if th.Revision != 1 || len(th.Comments) != 1 || th.Resolved || th.Comments[0].AuthorId != "u-t1-viewer" {
			t.Fatalf("%v: thread = %+v", target["kind"], th)
		}
		got := c.list(t, "t1-contributor", target)
		if len(got.Threads) != 1 || got.Threads[0].Id != th.Id {
			t.Fatalf("%v: list = %+v", target["kind"], got.Threads)
		}
	}
	// A thread shows only on its own target.
	other := c.list(t, "t1-admin", map[string]any{"kind": "data_point", "metricKey": "on_time_pct", "subjectId": "prod-2", "period": "2026-M10"})
	if len(other.Threads) != 0 {
		t.Fatalf("another cell lists %+v", other.Threads)
	}
	// A period thread and a report thread of one month are different threads.
	if got := c.list(t, "t1-admin", periodTarget()); len(got.Threads) != 1 || got.Threads[0].Target.Kind != "period" {
		t.Fatalf("period list = %+v", got.Threads)
	}
}

func TestCommentTargetValidation(t *testing.T) {
	c := newCommentEnv(t)
	for name, target := range map[string]map[string]any{
		"unknown kind":      {"kind": "brief", "period": "2026-M10"},
		"cell without key":  {"kind": "data_point", "subjectId": "prod-1", "period": "2026-M10"},
		"unknown metric":    {"kind": "metric", "metricKey": "nope"},
		"unknown subject":   {"kind": "data_point", "metricKey": "on_time_pct", "subjectId": "ghost", "period": "2026-M10"},
		"wrong grain":       {"kind": "data_point", "metricKey": "on_time_pct", "subjectId": "prod-1", "period": "2026-Q3"},
		"metric with month": {"kind": "metric", "metricKey": "on_time_pct", "period": "2026-M10"},
		"report of a year":  {"kind": "report", "period": "2026-FY"},
		"period of nothing": {"kind": "period", "period": "soon"},
	} {
		t.Run(name, func(t *testing.T) {
			c.expectError(t, 400, "invalid", c.tokens["t1-admin"], "POST", threadsPath, map[string]any{"target": target, "text": "x"})
		})
	}
	c.expectError(t, 404, "not_found", c.tokens["t1-admin"], "POST", "/scorecards/ghost/comment-threads", map[string]any{"target": periodTarget(), "text": "x"})
	for name, text := range map[string]string{
		"empty": "  ", "long": strings.Repeat("a", domain.MaxCommentRunes+1), "control": "a\x00b",
	} {
		t.Run("text "+name, func(t *testing.T) {
			c.expectError(t, 400, "invalid", c.tokens["t1-admin"], "POST", threadsPath, map[string]any{"target": periodTarget(), "text": text})
		})
	}
}

func TestCommentsReadScope(t *testing.T) {
	c := newCommentEnv(t)
	th := c.start(t, "t1-admin", map[string]any{"target": cellTarget(), "text": "Check this"})
	mth := c.start(t, "t1-admin", map[string]any{"target": metricTarget(), "text": "Metric note"})

	// A viewer scoped to another org unit cannot read the cell, so it can
	// neither list, start, reply to, nor learn that the thread exists.
	setScope(t, c.testEnv, domain.RoleViewer, domain.Scope{OrgUnitIDs: []string{"prod-2"}})
	v := c.tokens["t1-viewer"]
	c.expectError(t, 403, "forbidden", v, "GET", threadsPath+listQuery(cellTarget()), nil)
	c.expectError(t, 403, "forbidden", v, "POST", threadsPath, map[string]any{"target": cellTarget(), "text": "x"})
	c.expectError(t, 404, "not_found", v, "POST", threadsPath+"/"+th.Id+"/comments", map[string]any{"text": "x"})
	c.expectError(t, 404, "not_found", v, "PATCH", threadsPath+"/"+th.Id, map[string]any{"resolved": true})
	// ...and is not offered as someone to mention on that cell.
	mentionable := c.list(t, "t1-admin", cellTarget()).Mentionable
	for _, m := range mentionable {
		if m.UserId == "u-t1-viewer" {
			t.Fatalf("a viewer without access is mentionable: %+v", mentionable)
		}
	}
	c.expectError(t, 400, "invalid", c.tokens["t1-admin"], "POST", threadsPath, map[string]any{"target": cellTarget(), "text": "hi", "mentions": []string{"u-t1-viewer"}})
	c.expectError(t, 400, "invalid", c.tokens["t1-admin"], "PATCH", threadsPath+"/"+th.Id, map[string]any{"assign": map[string]any{"assigneeId": "u-t1-viewer"}})
	// The report and period threads are readable by every member.
	c.start(t, "t1-viewer", map[string]any{"target": periodTarget(), "text": "ok"})

	// A viewer scoped to other metrics cannot read this metric.
	setScope(t, c.testEnv, domain.RoleViewer, domain.Scope{MetricKeys: []string{"app_defects"}})
	c.expectError(t, 403, "forbidden", v, "GET", threadsPath+listQuery(metricTarget()), nil)
	c.expectError(t, 404, "not_found", v, "POST", threadsPath+"/"+mth.Id+"/comments", map[string]any{"text": "x"})

	// A scope that covers the cell restores access.
	setScope(t, c.testEnv, domain.RoleViewer, domain.Scope{OrgUnitIDs: []string{"seg-a"}})
	if got := c.list(t, "t1-viewer", cellTarget()); len(got.Threads) != 1 {
		t.Fatalf("scoped viewer's list = %+v", got.Threads)
	}
}

func TestCommentsTenantIsolation(t *testing.T) {
	c := newCommentEnv(t)
	th := c.start(t, "t1-admin", map[string]any{"target": periodTarget(), "text": "Ours"})
	// Another tenant has no such scorecard, and cannot reach the thread.
	c.expectError(t, 404, "not_found", c.tokens["t2-admin"], "GET", threadsPath+listQuery(periodTarget()), nil)
	c.expectError(t, 404, "not_found", c.tokens["t2-admin"], "POST", threadsPath+"/"+th.Id+"/comments", map[string]any{"text": "x"})
	c.expectError(t, 404, "not_found", c.tokens["t2-admin"], "PATCH", threadsPath+"/"+th.Id, map[string]any{"resolved": true})
	// A member of another tenant cannot be mentioned or assigned, even by ID.
	c.expectError(t, 400, "invalid", c.tokens["t1-admin"], "POST", threadsPath, map[string]any{"target": periodTarget(), "text": "hi", "mentions": []string{"u-t2-admin"}})
	c.expectError(t, 400, "invalid", c.tokens["t1-admin"], "PATCH", threadsPath+"/"+th.Id, map[string]any{"assign": map[string]any{"assigneeId": "u-t2-admin"}})
	// An invited member who has not signed in cannot be mentioned.
	c.expectError(t, 400, "invalid", c.tokens["t1-admin"], "POST", threadsPath, map[string]any{"target": periodTarget(), "text": "hi", "mentions": []string{"pending:new@example.test"}})
}

func TestCommentRepliesAssignAndResolve(t *testing.T) {
	c := newCommentEnv(t)
	adm, con := c.tokens["t1-admin"], c.tokens["t1-contributor"]
	th := c.start(t, "t1-viewer", map[string]any{"target": cellTarget(), "text": "Why?"})

	var got CommentThread
	c.expect(t, 201, con, "POST", threadsPath+"/"+th.Id+"/comments", map[string]any{"text": "A deploy."}, &got)
	if len(got.Comments) != 2 || got.Comments[1].AuthorId != "u-t1-contributor" || got.Revision != 2 {
		t.Fatalf("reply = %+v", got)
	}

	c.expect(t, 200, adm, "PATCH", threadsPath+"/"+th.Id, map[string]any{"assign": map[string]any{"assigneeId": "u-t1-contributor", "dueDate": "2026-11-10"}}, &got)
	if got.Assignee == nil || got.Assignee.UserId != "u-t1-contributor" || got.DueDate == nil || got.DueDate.String() != "2026-11-10" {
		t.Fatalf("assigned = %+v", got)
	}
	c.expect(t, 200, con, "PATCH", threadsPath+"/"+th.Id, map[string]any{"resolved": true}, &got)
	if !got.Resolved || got.ResolvedBy == nil || got.ResolvedBy.UserId != "u-t1-contributor" || got.ResolvedAt == nil {
		t.Fatalf("resolved = %+v", got)
	}
	if got.Assignee == nil {
		t.Fatal("resolving dropped the assignee")
	}
	var re CommentThread // a fresh value: decoding into got would keep its old fields
	c.expect(t, 200, adm, "PATCH", threadsPath+"/"+th.Id, map[string]any{"resolved": false}, &re)
	if re.Resolved || re.ResolvedBy != nil || re.ResolvedAt != nil {
		t.Fatalf("reopened = %+v", re)
	}
	// A reply reopens a resolved thread.
	c.expect(t, 200, adm, "PATCH", threadsPath+"/"+th.Id, map[string]any{"resolved": true}, nil)
	var replied CommentThread
	c.expect(t, 201, adm, "POST", threadsPath+"/"+th.Id+"/comments", map[string]any{"text": "One more thing."}, &replied)
	if replied.Resolved {
		t.Fatalf("a reply left the thread resolved: %+v", replied)
	}
	var un CommentThread
	c.expect(t, 200, adm, "PATCH", threadsPath+"/"+th.Id, map[string]any{"unassign": true}, &un)
	if un.Assignee != nil || un.DueDate != nil {
		t.Fatalf("unassigned = %+v", un)
	}
	got = un

	c.expectError(t, 400, "invalid", adm, "PATCH", threadsPath+"/"+th.Id, map[string]any{})
	c.expectError(t, 400, "invalid", adm, "PATCH", threadsPath+"/"+th.Id, map[string]any{"unassign": true, "assign": map[string]any{"assigneeId": "u-t1-admin"}})
	c.expectError(t, 404, "not_found", adm, "PATCH", threadsPath+"/nope", map[string]any{"resolved": true})

	// A scorecard other than the thread's does not find it.
	seedScorecard(t, c.testEnv, "other")
	c.expectError(t, 404, "not_found", adm, "POST", "/scorecards/other/comment-threads/"+th.Id+"/comments", map[string]any{"text": "x"})

	// A thread holds a bounded number of comments.
	for i := len(got.Comments); i < domain.MaxThreadComments; i++ {
		c.expect(t, 201, adm, "POST", threadsPath+"/"+th.Id+"/comments", map[string]any{"text": "more"}, nil)
	}
	c.expectError(t, 400, "invalid", adm, "POST", threadsPath+"/"+th.Id+"/comments", map[string]any{"text": "too many"})

	var actions []string
	for _, en := range c.audits(t, "t1") {
		if en.TargetType == auditCommentThread {
			actions = append(actions, en.Action)
			if strings.Contains(string(en.After), "more") || strings.Contains(string(en.After), "Why?") {
				t.Fatalf("audit entry holds comment text: %s", en.After)
			}
		}
	}
	if len(actions) < 6 || actions[0] != "create" || actions[1] != "reply" || actions[2] != "assign" || actions[3] != "resolve" {
		t.Fatalf("audit actions = %v", actions)
	}
}

func TestCommentTextIsStoredAsPlainText(t *testing.T) {
	c := newCommentEnv(t)
	text := `<script>alert(1)</script> & <b>bold</b>`
	th := c.start(t, "t1-admin", map[string]any{"target": periodTarget(), "text": text})
	if th.Comments[0].Text != text {
		t.Fatalf("text = %q, want it verbatim", th.Comments[0].Text)
	}
}

func TestCommentsAreWebAppOnly(t *testing.T) {
	c := newCommentEnv(t)
	var tok struct {
		Secret string `json:"secret"`
	}
	c.expect(t, 201, c.tokens["t1-admin"], "POST", "/me/tokens", map[string]any{"name": "ci"}, &tok)
	if tok.Secret == "" {
		t.Skip("no token secret in response")
	}
	c.expectError(t, 403, "forbidden", tok.Secret, "POST", threadsPath, map[string]any{"target": periodTarget(), "text": "x"})
	c.expect(t, 200, tok.Secret, "GET", threadsPath+listQuery(periodTarget()), nil, nil)
}

func TestMentionSendsEmailAndSlack(t *testing.T) {
	c := newCommentEnv(t)
	c.putWebhook(t)
	th := c.start(t, "t1-admin", map[string]any{
		"target": cellTarget(), "text": "@User u-t1-contributor please look <!channel>",
		"mentions": []string{"u-t1-contributor", "u-t1-contributor", "u-t1-admin"},
	})
	if len(th.Comments[0].Mentions) != 2 {
		t.Fatalf("mentions = %+v, want the contributor once, plus the author", th.Comments[0].Mentions)
	}
	msgs := c.email.messages()
	if len(msgs) != 1 || msgs[0].To[0] != "u-t1-contributor@example.test" {
		t.Fatalf("emails = %+v, want one to the mentioned member and none to the author", msgs)
	}
	if !strings.Contains(msgs[0].Subject, "On-time delivery") || !strings.Contains(msgs[0].Body, "please look") ||
		!strings.Contains(msgs[0].Body, "https://app.example.test/scorecards/delivery/table?period=2026-M10&focus=on_time_pct") {
		t.Fatalf("email = %+v", msgs[0])
	}
	posts := c.slack.all()
	if len(posts) != 1 || posts[0].url != exampleWebhook {
		t.Fatalf("slack posts = %+v", posts)
	}
	if strings.Contains(posts[0].text, "<!channel>") || !strings.Contains(posts[0].text, "&lt;!channel&gt;") {
		t.Fatalf("slack text lets the comment mention the channel: %s", posts[0].text)
	}

	// A reply mentions only who it names; a reply with no mention sends nothing.
	c.expect(t, 201, c.tokens["t1-contributor"], "POST", threadsPath+"/"+th.Id+"/comments", map[string]any{"text": "On it."}, nil)
	c.expect(t, 201, c.tokens["t1-contributor"], "POST", threadsPath+"/"+th.Id+"/comments", map[string]any{"text": "Back to you", "mentions": []string{"u-t1-viewer"}}, nil)
	msgs = c.email.messages()
	if len(msgs) != 2 || msgs[1].To[0] != "u-t1-viewer@example.test" || len(c.slack.all()) != 2 {
		t.Fatalf("after replies: emails %+v, slack %d", msgs, len(c.slack.all()))
	}

	// Assigning notifies the assignee once, and not the member who assigns.
	c.expect(t, 200, c.tokens["t1-admin"], "PATCH", threadsPath+"/"+th.Id, map[string]any{"assign": map[string]any{"assigneeId": "u-t1-viewer", "dueDate": "2026-11-10"}}, nil)
	c.expect(t, 200, c.tokens["t1-admin"], "PATCH", threadsPath+"/"+th.Id, map[string]any{"assign": map[string]any{"assigneeId": "u-t1-viewer", "dueDate": "2026-11-12"}}, nil)
	c.expect(t, 200, c.tokens["t1-admin"], "PATCH", threadsPath+"/"+th.Id, map[string]any{"assign": map[string]any{"assigneeId": "u-t1-admin"}}, nil)
	if got := c.email.messages(); len(got) != 3 || !strings.Contains(got[2].Body, "due 2026-11-10") {
		t.Fatalf("emails after assigning = %+v", got)
	}
}

func TestMentionStaysEmailOnlyWithoutWebhook(t *testing.T) {
	c := newCommentEnv(t)
	c.start(t, "t1-admin", map[string]any{"target": periodTarget(), "text": "hi", "mentions": []string{"u-t1-viewer"}})
	if len(c.email.messages()) != 1 || len(c.slack.all()) != 0 {
		t.Fatalf("emails %d, slack %d", len(c.email.messages()), len(c.slack.all()))
	}
}

func TestMentionIsNotSentForAnotherTenantsWebhook(t *testing.T) {
	c := newCommentEnv(t)
	c.expect(t, 200, c.tokens["t2-admin"], "PUT", "/notifications/slack", map[string]string{"webhookUrl": exampleWebhook}, nil)
	c.start(t, "t1-admin", map[string]any{"target": periodTarget(), "text": "hi", "mentions": []string{"u-t1-viewer"}})
	if len(c.slack.all()) != 0 {
		t.Fatalf("t1's comment posted to t2's webhook: %+v", c.slack.all())
	}
}

func TestDeliveryFailureNeverFailsTheComment(t *testing.T) {
	c := newCommentEnv(t)
	c.putWebhook(t)
	c.email.err = errors.New("smtp down")
	c.slack.err = &notify.SlackStatusError{}
	th := c.start(t, "t1-admin", map[string]any{"target": periodTarget(), "text": "hi", "mentions": []string{"u-t1-viewer"}})
	got, err := c.store.GetCommentThread(context.Background(), "t1", "delivery", th.Id)
	if err != nil || len(got.Comments) != 1 {
		t.Fatalf("stored thread = %+v, %v", got, err)
	}
	c.expect(t, 201, c.tokens["t1-admin"], "POST", threadsPath+"/"+th.Id+"/comments", map[string]any{"text": "again", "mentions": []string{"u-t1-viewer"}}, nil)
}
