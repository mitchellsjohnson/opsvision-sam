package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"opsvision/internal/domain"
	"opsvision/internal/store"
)

const closePath = "/scorecards/delivery/close-config"
const assignPath = closePath + "/owners:assign"

func rule(days int) map[string]any {
	return map[string]any{"kind": "business_days_after_month_end", "days": days}
}

func putDue(t *testing.T, e *testEnv, def any, metricRules []map[string]any, rev int) CloseConfig {
	t.Helper()
	if metricRules == nil {
		metricRules = []map[string]any{}
	}
	body := map[string]any{"metricDueRules": metricRules, "expectedRevision": rev}
	if def != nil {
		body["dueRule"] = def
	}
	var out CloseConfig
	e.expect(t, 200, e.tokens["t1-admin"], "PUT", closePath, body, &out)
	return out
}

func assign(t *testing.T, e *testEnv, body map[string]any) AssignCloseOwnersResult {
	t.Helper()
	var out AssignCloseOwnersResult
	e.expect(t, 200, e.tokens["t1-admin"], "POST", assignPath, body, &out)
	return out
}

func getClose(t *testing.T, e *testEnv, token string) CloseConfig {
	t.Helper()
	var out CloseConfig
	e.expect(t, 200, token, "GET", closePath, nil, &out)
	return out
}

func metricClose(cfg CloseConfig, key string) (MetricCloseConfig, bool) {
	for _, m := range cfg.Metrics {
		if m.MetricKey == key {
			return m, true
		}
	}
	return MetricCloseConfig{}, false
}

func subjectOwners(m MetricCloseConfig) map[string]string {
	out := map[string]string{}
	for _, so := range m.SubjectOwners {
		out[so.SubjectId] = so.Owner.UserId
	}
	return out
}

func closeRow(t *testing.T, g EntryGrid, measure, subject string) EntryRow {
	t.Helper()
	for _, r := range g.Rows {
		if r.MeasureKey == measure && r.SubjectId == subject {
			return r
		}
	}
	t.Fatalf("no entry row %s/%s", measure, subject)
	return EntryRow{}
}

func ownerIDs(os []OwnerRef) []string {
	out := []string{}
	for _, o := range os {
		out = append(out, o.UserId)
	}
	return out
}

func closeAudits(t *testing.T, e *testEnv) []domain.AuditEntry {
	t.Helper()
	var out []domain.AuditEntry
	for _, a := range e.audits(t, "t1") {
		if strings.HasPrefix(a.Action, "close_") {
			out = append(out, a)
		}
	}
	return out
}

func TestCloseConfigEmpty(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	raw := func(token string) string {
		status, body := e.call(t, token, "GET", closePath, nil)
		if status != 200 {
			t.Fatalf("GET: %d %s", status, body)
		}
		return strings.TrimSpace(string(body))
	}
	for _, tok := range []string{"t1-admin", "t1-viewer"} {
		if got := raw(e.tokens[tok]); got != `{"metrics":[],"revision":0}` {
			t.Errorf("%s: empty config = %s", tok, got)
		}
	}

	status, body := e.call(t, e.tokens["t1-admin"], "GET", "/scorecards/delivery/entry?period=2026-M09", nil)
	if status != 200 || !strings.Contains(string(body), `"owners":[]`) || strings.Contains(string(body), "dueDate") {
		t.Errorf("entry rows without close config: %s", body)
	}
}

func TestCloseDueRulesAndPrecedence(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	admin := e.tokens["t1-admin"]

	cfg := putDue(t, e, rule(8), []map[string]any{{"metricKey": "reviews_score", "dueRule": rule(10)}}, 0)
	if cfg.Revision != 1 || cfg.DueRule == nil || cfg.DueRule.Days != 8 || cfg.UpdatedBy == nil || *cfg.UpdatedBy != "u-t1-admin" {
		t.Fatalf("put = %+v", cfg)
	}
	if m, ok := metricClose(cfg, "reviews_score"); !ok || m.DueRule == nil || m.DueRule.Days != 10 {
		t.Fatalf("reviews override = %+v", cfg.Metrics)
	}
	e.expectError(t, 409, "conflict", admin, "PUT", closePath, map[string]any{"metricDueRules": []any{}, "expectedRevision": 0})

	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct", "reviews_score"}})
	assign(t, e, map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"on_time_pct"}, "orgUnitId": "prod-2"})

	cfg = getClose(t, e, admin)
	if cfg.Revision != 3 {
		t.Fatalf("revision = %d, want 3", cfg.Revision)
	}
	putDue(t, e, rule(8), []map[string]any{{"metricKey": "reviews_score", "dueRule": rule(10)}}, 3)
	cfg = getClose(t, e, admin)
	onTime, _ := metricClose(cfg, "on_time_pct")
	if onTime.Owner == nil || onTime.Owner.UserId != "u-t1-contributor" || subjectOwners(onTime)["prod-2"] != "u-t1-viewer" {
		t.Fatalf("PUT due rules dropped owners: %+v", onTime)
	}

	var g EntryGrid
	e.expect(t, 200, admin, "GET", "/scorecards/delivery/entry?period=2026-M09", nil, &g)
	p1 := closeRow(t, g, "on_time", "prod-1")
	if got := ownerIDs(p1.Owners); len(got) != 1 || got[0] != "u-t1-contributor" || p1.Owners[0].State != OwnerStateActive || p1.Owners[0].Name != "User u-t1-contributor" {
		t.Errorf("prod-1 owners = %+v, want the metric default", p1.Owners)
	}
	if p1.DueDate == nil || p1.DueDate.String() != "2026-10-12" {
		t.Errorf("prod-1 due = %v, want 2026-10-12", p1.DueDate)
	}
	if got := ownerIDs(closeRow(t, g, "on_time", "prod-2").Owners); len(got) != 1 || got[0] != "u-t1-viewer" {
		t.Errorf("prod-2 owners = %v, want the subject override", got)
	}
	rev := closeRow(t, g, "reviews", "prod-1")
	if rev.Period != "2026-Q3" || rev.DueDate == nil || rev.DueDate.String() != "2026-10-14" {
		t.Errorf("quarterly row = %s due %v, want 2026-Q3 due 2026-10-14 (10 business days after Sep 30)", rev.Period, rev.DueDate)
	}
	if got := closeRow(t, g, "defects", "pay").Owners; len(got) != 0 {
		t.Errorf("unassigned row owners = %+v", got)
	}

	var v ScorecardView
	e.expect(t, 200, admin, "GET", "/scorecards/delivery/view?periods=2026-M09&periods=2026-Q3&ytd=2026-M09", nil, &v)
	for _, r := range v.Rows {
		switch {
		case r.MetricKey == "on_time_pct" && r.SubjectId == "prod-2":
			if r.Owner == nil || r.Owner.UserId != "u-t1-viewer" {
				t.Errorf("view prod-2 owner = %+v", r.Owner)
			}
			if r.Cells[0].DueDate == nil || r.Cells[0].DueDate.String() != "2026-10-12" {
				t.Errorf("monthly cell due = %v", r.Cells[0].DueDate)
			}
			if r.Cells[1].DueDate != nil || r.Cells[2].DueDate != nil {
				t.Errorf("quarter column or ytd cell of a monthly metric has a due date: %v %v", r.Cells[1].DueDate, r.Cells[2].DueDate)
			}
		case r.MetricKey == "reviews_score" && r.SubjectId == "prod-1":
			if r.Owner == nil || r.Owner.UserId != "u-t1-contributor" {
				t.Errorf("view reviews owner = %+v", r.Owner)
			}
			if r.Cells[0].DueDate != nil || r.Cells[1].DueDate == nil || r.Cells[1].DueDate.String() != "2026-10-14" {
				t.Errorf("quarterly cells due = %v %v", r.Cells[0].DueDate, r.Cells[1].DueDate)
			}
		case r.MetricKey == "app_defects":
			if r.Owner != nil {
				t.Errorf("unassigned view row %s owner = %+v", r.SubjectId, r.Owner)
			}
		}
	}
}

func TestCloseBulkAssign(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	contrib, viewer := "u-t1-contributor", "u-t1-viewer"

	res := assign(t, e, map[string]any{"ownerUserId": contrib, "categoryIds": []string{"flow"}})
	if res.Changed != 3 || res.Config.Revision != 1 {
		t.Fatalf("by category: changed %d rev %d, want 3 and 1", res.Changed, res.Config.Revision)
	}
	for _, k := range []string{"on_time_pct", "reviews_score", "app_defects"} {
		if m, _ := metricClose(res.Config, k); m.Owner == nil || m.Owner.UserId != contrib {
			t.Errorf("%s default owner = %+v", k, m.Owner)
		}
	}

	res = assign(t, e, map[string]any{"ownerUserId": viewer, "categoryIds": []string{"flow"}, "orgUnitId": "seg-a", "includeItems": false})
	if res.Changed != 4 {
		t.Errorf("subtree without items changed %d, want 4 (two products for two metrics)", res.Changed)
	}
	onTime, _ := metricClose(res.Config, "on_time_pct")
	if got := subjectOwners(onTime); len(got) != 2 || got["prod-1"] != viewer || got["prod-2"] != viewer {
		t.Errorf("on_time_pct subjects = %v, want only the products of seg-a", got)
	}
	if defects, _ := metricClose(res.Config, "app_defects"); len(defects.SubjectOwners) != 0 {
		t.Errorf("items assigned with includeItems false: %+v", defects.SubjectOwners)
	}

	res = assign(t, e, map[string]any{"ownerUserId": viewer, "metricKeys": []string{"app_defects"}, "orgUnitId": "seg-a"})
	defects, _ := metricClose(res.Config, "app_defects")
	if res.Changed != 1 || len(defects.SubjectOwners) != 1 || subjectOwners(defects)["pay"] != viewer {
		t.Errorf("subtree with items: changed %d, subjects %v, want only pay", res.Changed, subjectOwners(defects))
	}

	before := len(closeAudits(t, e))
	again := assign(t, e, map[string]any{"ownerUserId": viewer, "metricKeys": []string{"app_defects"}, "orgUnitId": "seg-a"})
	if again.Changed != 0 || again.Config.Revision != res.Config.Revision {
		t.Errorf("re-POST: changed %d rev %d, want 0 and %d", again.Changed, again.Config.Revision, res.Config.Revision)
	}
	if n := len(closeAudits(t, e)); n != before {
		t.Errorf("re-POST added audit entries: %d -> %d", before, n)
	}

	res = assign(t, e, map[string]any{"ownerUserId": nil, "categoryIds": []string{"flow"}, "orgUnitId": "acme"})
	for _, m := range res.Config.Metrics {
		if len(m.SubjectOwners) != 0 || m.Owner == nil || m.Owner.UserId != contrib {
			t.Errorf("after subtree unassign %s = %+v, want only the default owner", m.MetricKey, m)
		}
	}
	res = assign(t, e, map[string]any{"ownerUserId": nil, "metricKeys": []string{"on_time_pct"}})
	if res.Changed != 1 {
		t.Errorf("unassign default changed %d", res.Changed)
	}
	if _, ok := metricClose(res.Config, "on_time_pct"); ok {
		t.Errorf("on_time_pct still has settings: %+v", res.Config.Metrics)
	}

	audits := closeAudits(t, e)
	if len(audits) != 5 {
		t.Fatalf("audit entries = %d, want 5", len(audits))
	}
	a := audits[1]
	if a.Action != "close_owners.assign" || a.TargetType != "scorecard" || a.TargetID != "delivery" || a.ActorID != "u-t1-admin" || a.Channel != "ui" {
		t.Errorf("audit entry = %+v", a)
	}
	var after map[string]any
	if err := json.Unmarshal(a.After, &after); err != nil {
		t.Fatal(err)
	}
	if after["ownerUserId"] != viewer || after["orgUnitId"] != "seg-a" || after["includeItems"] != false || after["changed"] != float64(4) {
		t.Errorf("audit after = %v", after)
	}
	if string(a.Before) != `{"revision":1}` {
		t.Errorf("audit before = %s", a.Before)
	}
}

func TestCloseDueAudit(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	putDue(t, e, rule(8), nil, 0)
	putDue(t, e, nil, []map[string]any{{"metricKey": "on_time_pct", "dueRule": rule(3)}}, 1)
	audits := closeAudits(t, e)
	if len(audits) != 2 {
		t.Fatalf("audits = %+v", audits)
	}
	a := audits[1]
	if a.Action != "close_config.update" || a.TargetType != "scorecard" || a.TargetID != "delivery" || a.ActorID != "u-t1-admin" || a.Channel != "ui" {
		t.Errorf("audit entry = %+v", a)
	}
	if string(a.Before) != `{"dueRule":{"days":8,"kind":"business_days_after_month_end"},"metricDueRules":[]}` {
		t.Errorf("before = %s", a.Before)
	}
	if string(a.After) != `{"metricDueRules":[{"dueRule":{"days":3,"kind":"business_days_after_month_end"},"metricKey":"on_time_pct"}]}` {
		t.Errorf("after = %s", a.After)
	}
}

func TestCloseAccess(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	putBody := map[string]any{"metricDueRules": []any{}, "expectedRevision": 0}
	assignBody := map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"on_time_pct"}}
	for _, tok := range []string{"t1-contributor", "t1-viewer"} {
		e.expectError(t, 403, "forbidden", e.tokens[tok], "PUT", closePath, putBody)
		e.expectError(t, 403, "forbidden", e.tokens[tok], "POST", assignPath, assignBody)
	}
	t2 := e.tokens["t2-admin"]
	e.expectError(t, 404, "not_found", t2, "GET", closePath, nil)
	e.expectError(t, 404, "not_found", t2, "PUT", closePath, putBody)
	e.expectError(t, 404, "not_found", t2, "POST", assignPath, assignBody)
	if n := len(closeAudits(t, e)); n != 0 {
		t.Errorf("refused writes left %d audit entries", n)
	}
}

func TestCloseValidation(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	admin := e.tokens["t1-admin"]
	ctx := context.Background()
	if err := e.store.PutMembership(ctx, "t1", domain.Membership{UserID: "pending:new@example.test", Email: "new@example.test", Role: domain.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	draft := newDraft(t, e, "delivery", "Next", "")
	m := deliveryMethodology()
	m.Metrics[0].Key = "draft_only"
	saveDraft(t, e, draft, m)

	path := func(body apiErrorBody) string {
		if len(body.Error.Details) == 0 {
			return ""
		}
		return body.Error.Details[0].Path
	}
	for _, c := range []struct {
		name, path string
		body       map[string]any
	}{
		{"unknown owner", "ownerUserId", map[string]any{"ownerUserId": "u-nobody", "metricKeys": []string{"on_time_pct"}}},
		{"pending owner", "ownerUserId", map[string]any{"ownerUserId": "pending:new@example.test", "metricKeys": []string{"on_time_pct"}}},
		{"other tenant owner", "ownerUserId", map[string]any{"ownerUserId": "u-t2-admin", "metricKeys": []string{"on_time_pct"}}},
		{"unknown metric", "metricKeys[0]", map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"nope"}}},
		{"draft-only metric", "metricKeys[0]", map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"draft_only"}}},
		{"unknown category", "categoryIds[0]", map[string]any{"ownerUserId": "u-t1-viewer", "categoryIds": []string{"nope"}}},
		{"nothing selected", "metricKeys", map[string]any{"ownerUserId": "u-t1-viewer"}},
		{"unknown unit", "orgUnitId", map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"on_time_pct"}, "orgUnitId": "nope"}},
	} {
		got := e.expectError(t, 400, "invalid", admin, "POST", assignPath, c.body)
		if path(got) != c.path {
			t.Errorf("%s: detail path = %q (%+v), want %q", c.name, path(got), got.Error.Details, c.path)
		}
	}

	for _, c := range []struct {
		name, path string
		body       map[string]any
	}{
		{"days 0", "dueRule.days", map[string]any{"dueRule": rule(0), "metricDueRules": []any{}, "expectedRevision": 0}},
		{"days 26", "metricDueRules[0].dueRule.days", map[string]any{"metricDueRules": []any{map[string]any{"metricKey": "on_time_pct", "dueRule": rule(26)}}, "expectedRevision": 0}},
		{"unknown kind", "dueRule.kind", map[string]any{"dueRule": map[string]any{"kind": "calendar_days", "days": 3}, "metricDueRules": []any{}, "expectedRevision": 0}},
		{"unknown metric", "metricDueRules[0].metricKey", map[string]any{"metricDueRules": []any{map[string]any{"metricKey": "nope", "dueRule": rule(3)}}, "expectedRevision": 0}},
		{"duplicate metric", "metricDueRules[1].metricKey", map[string]any{"metricDueRules": []any{
			map[string]any{"metricKey": "on_time_pct", "dueRule": rule(3)}, map[string]any{"metricKey": "on_time_pct", "dueRule": rule(4)},
		}, "expectedRevision": 0}},
	} {
		got := e.expectError(t, 400, "invalid", admin, "PUT", closePath, c.body)
		if path(got) != c.path {
			t.Errorf("%s: detail path = %q (%+v), want %q", c.name, path(got), got.Error.Details, c.path)
		}
	}

	cfg := putDue(t, e, nil, []map[string]any{{"metricKey": "draft_only", "dueRule": rule(5)}}, 0)
	if m, ok := metricClose(cfg, "draft_only"); !ok || m.DueRule.Days != 5 {
		t.Errorf("a draft metric's due rule = %+v", cfg.Metrics)
	}
	if n := len(closeAudits(t, e)); n != 1 {
		t.Errorf("audit entries = %d, want only the valid PUT", n)
	}
}

func TestCloseReadFiltering(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct", "reviews_score"}})
	assign(t, e, map[string]any{"ownerUserId": "u-t1-admin", "metricKeys": []string{"on_time_pct"}, "orgUnitId": "seg-a"})
	putDue(t, e, rule(8), []map[string]any{{"metricKey": "reviews_score", "dueRule": rule(10)}}, 2)

	setScope(t, e, domain.RoleViewer, domain.Scope{OrgUnitIDs: []string{"prod-2"}, MetricKeys: []string{"on_time_pct"}})
	cfg := getClose(t, e, e.tokens["t1-viewer"])
	if cfg.DueRule == nil || cfg.DueRule.Days != 8 || cfg.Revision != 3 {
		t.Errorf("viewer header = %+v", cfg)
	}
	if len(cfg.Metrics) != 1 || cfg.Metrics[0].MetricKey != "on_time_pct" {
		t.Fatalf("viewer metrics = %+v, want only on_time_pct", cfg.Metrics)
	}
	if got := subjectOwners(cfg.Metrics[0]); len(got) != 1 || got["prod-2"] != "u-t1-admin" {
		t.Errorf("viewer subjects = %v, want only prod-2", got)
	}

	cfg = getClose(t, e, e.tokens["t1-contributor"])
	onTime, _ := metricClose(cfg, "on_time_pct")
	if len(cfg.Metrics) != 2 || len(onTime.SubjectOwners) != 2 {
		t.Errorf("contributor sees %+v", cfg.Metrics)
	}
}

func TestCloseFormerOwner(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	assign(t, e, map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"on_time_pct"}})
	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct"}, "orgUnitId": "prod-1"})
	if err := e.store.DeleteMembership(context.Background(), "t1", "u-t1-contributor"); err != nil {
		t.Fatal(err)
	}
	cfg := getClose(t, e, e.tokens["t1-admin"])
	onTime, _ := metricClose(cfg, "on_time_pct")
	if len(onTime.SubjectOwners) != 1 || onTime.SubjectOwners[0].Owner != (OwnerRef{UserId: "u-t1-contributor", State: OwnerStateFormer}) {
		t.Errorf("former subject owner = %+v", onTime.SubjectOwners)
	}
	if onTime.Owner == nil || onTime.Owner.State != OwnerStateActive {
		t.Errorf("default owner = %+v", onTime.Owner)
	}

	var g EntryGrid
	e.expect(t, 200, e.tokens["t1-admin"], "GET", "/scorecards/delivery/entry?period=2026-M09", nil, &g)
	if got := closeRow(t, g, "on_time", "prod-1").Owners; len(got) != 1 || got[0] != (OwnerRef{UserId: "u-t1-contributor", State: OwnerStateFormer}) {
		t.Errorf("entry row owners = %+v, want the former member", got)
	}
	if got := ownerIDs(closeRow(t, g, "on_time", "prod-2").Owners); len(got) != 1 || got[0] != "u-t1-viewer" {
		t.Errorf("prod-2 owners = %v", got)
	}
	var v ScorecardView
	e.expect(t, 200, e.tokens["t1-admin"], "GET", "/scorecards/delivery/view?periods=2026-M09", nil, &v)
	found := false
	for _, r := range v.Rows {
		if r.MetricKey == "on_time_pct" && r.SubjectId == "prod-1" {
			found = true
			if r.Owner == nil || *r.Owner != (OwnerRef{UserId: "u-t1-contributor", State: OwnerStateFormer}) {
				t.Errorf("view prod-1 owner = %+v, want the former member", r.Owner)
			}
		}
	}
	if !found {
		t.Error("view has no on_time_pct row for prod-1")
	}
}

type conflictingStore struct {
	store.Store
	remainingConflicts *int
}

func (s conflictingStore) PutCloseConfig(ctx context.Context, tenantID string, cfg domain.CloseConfig, rev int) (domain.CloseConfig, error) {
	if *s.remainingConflicts > 0 {
		*s.remainingConflicts--
		return domain.CloseConfig{}, store.ErrConflict
	}
	return s.Store.PutCloseConfig(ctx, tenantID, cfg, rev)
}

func TestCloseAssignRetriesConflicts(t *testing.T) {
	fails := 0
	e := newTestEnvWith(t, func(st store.Store) store.Store { return conflictingStore{st, &fails} })
	seedDelivery(t, e)
	body := map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"on_time_pct"}}

	fails = closeAssignRetries - 1
	if res := assign(t, e, body); res.Changed != 1 || res.Config.Revision != 1 {
		t.Errorf("after %d conflicts: %+v", closeAssignRetries-1, res)
	}
	fails = closeAssignRetries
	e.expectError(t, 409, "conflict", e.tokens["t1-admin"], "POST", assignPath, map[string]any{"ownerUserId": "u-t1-admin", "metricKeys": []string{"on_time_pct"}})
	if n := len(closeAudits(t, e)); n != 1 {
		t.Errorf("audit entries = %d, want 1", n)
	}
}

func TestMCPCloseConfigReadOnly(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	admin := e.tokens["t1-admin"]
	assign(t, e, map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"on_time_pct"}})
	putDue(t, e, rule(8), nil, 1)
	auditsBefore := len(closeAudits(t, e))

	for name, args := range map[string]map[string]any{
		"put_close_config":    {"sc": "delivery", "body": map[string]any{"metricDueRules": []any{}, "expectedRevision": 2}},
		"assign_close_owners": {"sc": "delivery", "body": map[string]any{"metricKeys": []string{"on_time_pct"}}},
	} {
		status, raw := e.call(t, admin, "POST", "/mcp", map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args},
		})
		if status != 200 || !strings.Contains(string(raw), "unknown tool") {
			t.Errorf("%s over MCP: %d %s", name, status, raw)
		}
	}
	if n := len(closeAudits(t, e)); n != auditsBefore {
		t.Errorf("MCP writes left audit entries: %d -> %d", auditsBefore, n)
	}

	res := mcpToolCall(t, e, admin, "get_close_config", map[string]any{"sc": "delivery"})
	if res.IsError {
		t.Fatalf("get_close_config: %s", res.Text)
	}
	var got CloseConfig
	if err := json.Unmarshal([]byte(res.Text), &got); err != nil {
		t.Fatalf("get_close_config text %q: %v", res.Text, err)
	}
	if want := getClose(t, e, admin); !reflect.DeepEqual(got, want) {
		t.Errorf("MCP read = %+v, API read = %+v", got, want)
	}
}

func metricRulesOf(cfg CloseConfig) []map[string]any {
	out := []map[string]any{}
	for _, m := range cfg.Metrics {
		if m.DueRule != nil {
			out = append(out, map[string]any{"metricKey": m.MetricKey, "dueRule": rule(m.DueRule.Days)})
		}
	}
	return out
}

func TestCloseExplicitValuesSurviveDefaultChanges(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	admin := e.tokens["t1-admin"]

	cfg := putDue(t, e, rule(8), []map[string]any{{"metricKey": "on_time_pct", "dueRule": rule(8)}}, 0)
	putDue(t, e, rule(12), metricRulesOf(cfg), cfg.Revision)
	cfg = getClose(t, e, admin)
	if m, ok := metricClose(cfg, "on_time_pct"); !ok || m.DueRule == nil || m.DueRule.Days != 8 {
		t.Errorf("on_time_pct rule after the default moved to 12 = %+v, want its own 8", cfg.Metrics)
	}
	var g EntryGrid
	e.expect(t, 200, admin, "GET", "/scorecards/delivery/entry?period=2026-M09", nil, &g)
	if d := closeRow(t, g, "on_time", "prod-1").DueDate; d == nil || d.String() != "2026-10-12" {
		t.Errorf("on_time due = %v, want 2026-10-12 (8 business days after Sep 30)", d)
	}

	contrib, viewer := "u-t1-contributor", "u-t1-viewer"
	assign(t, e, map[string]any{"ownerUserId": contrib, "metricKeys": []string{"on_time_pct"}})
	if res := assign(t, e, map[string]any{"ownerUserId": contrib, "metricKeys": []string{"on_time_pct"}, "orgUnitId": "prod-1"}); res.Changed != 1 {
		t.Errorf("subtree owner equal to the default changed %d, want 1", res.Changed)
	}
	assign(t, e, map[string]any{"ownerUserId": viewer, "metricKeys": []string{"on_time_pct"}})
	e.expect(t, 200, admin, "GET", "/scorecards/delivery/entry?period=2026-M09", nil, &g)
	if got := ownerIDs(closeRow(t, g, "on_time", "prod-1").Owners); len(got) != 1 || got[0] != contrib {
		t.Errorf("prod-1 owners after the default moved = %v, want the subject override %s", got, contrib)
	}
	if got := ownerIDs(closeRow(t, g, "on_time", "prod-2").Owners); len(got) != 1 || got[0] != viewer {
		t.Errorf("prod-2 owners = %v, want the new default %s", got, viewer)
	}
}

func TestCloseStrictBodies(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	admin := e.tokens["t1-admin"]
	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct"}})
	putDue(t, e, rule(8), []map[string]any{{"metricKey": "reviews_score", "dueRule": rule(10)}}, 1)
	before := getClose(t, e, admin)
	audits := len(closeAudits(t, e))

	tooMany := make([]string, 1001)
	for i := range tooMany {
		tooMany[i] = "on_time_pct"
	}
	for _, c := range []struct {
		name, method, url string
		body              map[string]any
		path, message     string
	}{
		{"misspelled owner field", "POST", assignPath, map[string]any{"owner_user_id": "u-t1-viewer", "ownerUserId": nil, "metricKeys": []string{"on_time_pct"}}, "owner_user_id", "unknown field"},
		{"missing owner", "POST", assignPath, map[string]any{"metricKeys": []string{"on_time_pct"}}, "ownerUserId", "is required"},
		{"too many metric keys", "POST", assignPath, map[string]any{"ownerUserId": nil, "metricKeys": tooMany}, "metricKeys", "at most 1000 items"},
		{"null includeItems", "POST", assignPath, map[string]any{"ownerUserId": nil, "metricKeys": []string{"on_time_pct"}, "includeItems": nil}, "includeItems", "must not be null"},
		{"missing metricDueRules", "PUT", closePath, map[string]any{"dueRule": rule(8), "expectedRevision": 2}, "metricDueRules", "is required"},
		{"missing expectedRevision", "PUT", closePath, map[string]any{"metricDueRules": []any{}}, "expectedRevision", "is required"},
		{"unknown nested field", "PUT", closePath, map[string]any{"metricDueRules": []any{map[string]any{"metricKey": "on_time_pct", "dueRule": map[string]any{"kind": "business_days_after_month_end", "days": 3, "weekends": true}}}, "expectedRevision": 2}, "metricDueRules[0].dueRule.weekends", "unknown field"},
		{"null default rule", "PUT", closePath, map[string]any{"dueRule": nil, "metricDueRules": []any{}, "expectedRevision": 2}, "dueRule", "must not be null"},
		{"missing nested rule", "PUT", closePath, map[string]any{"metricDueRules": []any{map[string]any{"metricKey": "on_time_pct"}}, "expectedRevision": 2}, "metricDueRules[0].dueRule", "is required"},
	} {
		got := e.expectError(t, 400, "invalid", admin, c.method, c.url, c.body)
		if len(got.Error.Details) != 1 || got.Error.Details[0].Path != c.path || got.Error.Details[0].Message != c.message {
			t.Errorf("%s: details = %+v, want %s %q", c.name, got.Error.Details, c.path, c.message)
		}
	}
	for _, c := range []struct {
		name, method, url, body, message string
	}{
		{"trailing bytes", "POST", assignPath, `{"metricKeys":["on_time_pct"],"typo":1} x`, "malformed request"},
		{"two values", "PUT", closePath, `{"metricDueRules":[],"expectedRevision":2}{}`, "malformed request"},
		{"not JSON", "PUT", closePath, `dueRule=8`, "malformed request"},
		{"empty", "POST", assignPath, ``, "malformed request"},
		{"null", "PUT", closePath, `null`, "request body is required"},
		{"a second object on the next line", "PUT", closePath, "{\"expectedRevision\":2}\n{}", "malformed request"},
		{"a stray token on the next line", "POST", assignPath, "{\"metricKeys\":[\"x\"],\"typo\":true}\nx", "malformed request"},
		{"a trailing comma", "PUT", closePath, `{"metricDueRules":[],"expectedRevision":2},`, "malformed request"},
	} {
		got := e.expectError(t, 400, "invalid", admin, c.method, c.url, c.body)
		if got.Error.Message != c.message || len(got.Error.Details) != 0 {
			t.Errorf("%s body: error = %q %+v, want %q", c.name, got.Error.Message, got.Error.Details, c.message)
		}
	}
	bad := map[string]any{"metricKeys": []string{"on_time_pct"}, "typo": 1}
	e.expectError(t, 403, "forbidden", e.tokens["t1-viewer"], "POST", assignPath, bad)
	e.expectError(t, 403, "forbidden", e.tokens["t1-viewer"], "PUT", closePath, "{} x")
	got := e.expectError(t, 404, "not_found", e.tokens["t2-admin"], "POST", assignPath, bad)
	if len(got.Error.Details) != 0 {
		t.Errorf("cross-tenant refusal shows schema details: %+v", got.Error.Details)
	}
	if after := getClose(t, e, admin); !reflect.DeepEqual(after, before) {
		t.Errorf("refused bodies changed the config:\n got %+v\nwant %+v", after, before)
	}
	if n := len(closeAudits(t, e)); n != audits {
		t.Errorf("refused bodies left audit entries: %d -> %d", audits, n)
	}

	res := assign(t, e, map[string]any{"ownerUserId": nil, "metricKeys": []string{"on_time_pct"}})
	if _, ok := metricClose(res.Config, "on_time_pct"); res.Changed != 1 || ok {
		t.Errorf("null owner: changed %d, config %+v, want the default owner cleared", res.Changed, res.Config.Metrics)
	}
}

func TestCloseSizeLimits(t *testing.T) {
	ctx := context.Background()
	nearFull := func() domain.CloseConfig {
		cfg := domain.CloseConfig{ScorecardID: "delivery", Metrics: map[string]domain.MetricClose{"on_time_pct": {}}}
		mc := domain.MetricClose{Owner: strings.Repeat("u", domain.MaxCloseConfigSize-10-len(`{"metrics":{"on_time_pct":{"owner":""}}}`))}
		cfg.Metrics["on_time_pct"] = mc
		if n := cfg.Size(); n != domain.MaxCloseConfigSize-10 {
			t.Fatalf("fixture size = %d, want %d", n, domain.MaxCloseConfigSize-10)
		}
		return cfg
	}
	manyOverrides := func() domain.CloseConfig {
		by := map[string]string{}
		for i := range domain.MaxOwnerOverrides {
			by[fmt.Sprintf("gone-%04d", i)] = "u-t1-viewer"
		}
		return domain.CloseConfig{ScorecardID: "delivery", Metrics: map[string]domain.MetricClose{"on_time_pct": {BySubject: by}}}
	}
	const sizeLimit = "this would make the close config larger than its size limit"
	const subjectLimit = "this would store more than the limit of subject owners; set a metric default owner instead"
	for _, c := range []struct {
		name, method, url, path, message string
		seed                             domain.CloseConfig
		body                             map[string]any
	}{
		{"PUT over the byte limit", "PUT", closePath, "metricDueRules", sizeLimit, nearFull(),
			map[string]any{"metricDueRules": []any{map[string]any{"metricKey": "reviews_score", "dueRule": rule(10)}}, "expectedRevision": 1}},
		{"assign over the byte limit", "POST", assignPath, "orgUnitId", subjectLimit, nearFull(),
			map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"on_time_pct"}, "orgUnitId": "prod-1"}},
		{"default owner assign over the byte limit", "POST", assignPath, "metricKeys", sizeLimit, nearFull(),
			map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"reviews_score"}}},
		{"assign over the override limit", "POST", assignPath, "orgUnitId", subjectLimit, manyOverrides(),
			map[string]any{"ownerUserId": "u-t1-viewer", "metricKeys": []string{"on_time_pct"}, "orgUnitId": "prod-1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTestEnv(t)
			seedDelivery(t, e)
			if _, err := e.store.PutCloseConfig(ctx, "t1", c.seed, 0); err != nil {
				t.Fatal(err)
			}
			got := e.expectError(t, 400, "invalid", e.tokens["t1-admin"], c.method, c.url, c.body)
			if len(got.Error.Details) != 1 || got.Error.Details[0].Path != c.path || got.Error.Details[0].Message != c.message {
				t.Errorf("details = %+v, want %s %q", got.Error.Details, c.path, c.message)
			}
			if cfg, err := e.store.GetCloseConfig(ctx, "t1", "delivery"); err != nil || cfg.Revision != 1 {
				t.Errorf("stored revision = %d (%v), want 1", cfg.Revision, err)
			}
			if n := len(closeAudits(t, e)); n != 0 {
				t.Errorf("audit entries = %d, want none", n)
			}
		})
	}
}

func TestCloseEntryRowsFollowMetricScope(t *testing.T) {
	e := newTestEnv(t)
	seedOrg(t, e)
	admin := e.tokens["t1-admin"]
	e.expect(t, 201, admin, "POST", "/org/units", unitJSON{ID: "prod-2", Name: "Product Two", LevelID: "product", ParentID: "seg-a", SourceKeys: []string{}}, nil)
	seedKinds(t, e)
	seedScorecard(t, e, "delivery")
	m := deliveryMethodology()
	m.Metrics[1].Formula, m.Metrics[1].Frequency = "on_time", domain.FrequencyMonthly
	publishedVersion(t, e, "delivery", "Delivery v1", "2026-M01", m)

	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct"}})
	assign(t, e, map[string]any{"ownerUserId": "u-t1-admin", "metricKeys": []string{"reviews_score"}})
	putDue(t, e, rule(8), []map[string]any{{"metricKey": "reviews_score", "dueRule": rule(3)}}, 2)
	setScope(t, e, domain.RoleViewer, domain.Scope{MetricKeys: []string{"on_time_pct"}})

	for _, c := range []struct {
		token  string
		owners []string
		due    string
	}{
		{"t1-admin", []string{"u-t1-contributor", "u-t1-admin"}, "2026-10-05"},
		{"t1-viewer", []string{"u-t1-contributor"}, "2026-10-12"},
	} {
		var g EntryGrid
		e.expect(t, 200, e.tokens[c.token], "GET", "/scorecards/delivery/entry?period=2026-M09", nil, &g)
		row := closeRow(t, g, "on_time", "prod-1")
		if len(row.MetricKeys) != 2 {
			t.Fatalf("fixture: on_time feeds %v, want both metrics", row.MetricKeys)
		}
		if got := ownerIDs(row.Owners); !reflect.DeepEqual(got, c.owners) {
			t.Errorf("%s: owners = %v, want %v", c.token, got, c.owners)
		}
		if row.DueDate == nil || row.DueDate.String() != c.due {
			t.Errorf("%s: due = %v, want %s", c.token, row.DueDate, c.due)
		}
	}
}

func TestCloseOwnerNameFallback(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	ctx := context.Background()
	const email = "nameless.owner@example.test"
	m, err := e.store.GetMembership(ctx, "t1", "u-t1-contributor")
	if err != nil {
		t.Fatal(err)
	}
	m.Name, m.Email = "", email
	if err := e.store.PutMembership(ctx, "t1", m); err != nil {
		t.Fatal(err)
	}
	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct"}})

	urls := []string{closePath, "/scorecards/delivery/entry?period=2026-M09", "/scorecards/delivery/view?periods=2026-M09"}
	for _, tok := range []string{"t1-viewer", "t1-contributor"} {
		for _, url := range urls {
			status, raw := e.call(t, e.tokens[tok], "GET", url, nil)
			if status != 200 || strings.Contains(string(raw), email) || !strings.Contains(string(raw), `"name":"Unnamed member"`) {
				t.Errorf("%s GET %s: %d, want 200 naming the owner Unnamed member without their email: %s", tok, url, status, raw)
			}
		}
	}

	admin := e.tokens["t1-admin"]
	if mc, _ := metricClose(getClose(t, e, admin), "on_time_pct"); mc.Owner == nil || mc.Owner.Name != email {
		t.Errorf("admin close-config owner = %+v, want name %q", mc.Owner, email)
	}
	var g EntryGrid
	e.expect(t, 200, admin, "GET", urls[1], nil, &g)
	if os := closeRow(t, g, "on_time", "prod-1").Owners; len(os) != 1 || os[0].Name != email {
		t.Errorf("admin entry owners = %+v, want name %q", os, email)
	}
	var v ScorecardView
	e.expect(t, 200, admin, "GET", urls[2], nil, &v)
	for _, r := range v.Rows {
		if r.MetricKey == "on_time_pct" && r.SubjectId == "prod-1" && (r.Owner == nil || r.Owner.Name != email) {
			t.Errorf("admin view owner = %+v, want name %q", r.Owner, email)
		}
	}
}

func TestCloseReadFilteringScopes(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	ten := domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 10}
	if _, err := e.store.PutCloseConfig(context.Background(), "t1", domain.CloseConfig{
		ScorecardID: "delivery",
		Metrics: map[string]domain.MetricClose{
			"on_time_pct":   {Owner: "u-t1-contributor", BySubject: map[string]string{"prod-1": "u-t1-admin", "prod-2": "u-t1-admin", "gone-1": "u-t1-viewer"}},
			"reviews_score": {Due: ten, Owner: "u-t1-contributor"},
			"app_defects":   {BySubject: map[string]string{"pay": "u-t1-viewer", "shop": "u-t1-viewer"}},
		},
	}, 0); err != nil {
		t.Fatal(err)
	}

	type seen struct {
		metricLevel bool
		subjects    []string
	}
	for _, c := range []struct {
		name  string
		role  domain.Role
		scope domain.Scope
		want  map[string]seen
	}{
		{"viewer scoped to a unit and a metric", domain.RoleViewer, domain.Scope{OrgUnitIDs: []string{"prod-2"}, MetricKeys: []string{"on_time_pct"}}, map[string]seen{
			"on_time_pct": {true, []string{"prod-2"}},
		}},
		{"viewer scoped to a unit only", domain.RoleViewer, domain.Scope{OrgUnitIDs: []string{"prod-1"}}, map[string]seen{
			"on_time_pct":   {true, []string{"prod-1"}},
			"reviews_score": {true, []string{}},
			"app_defects":   {false, []string{"pay"}},
		}},
		{"viewer scoped outside the item's unit", domain.RoleViewer, domain.Scope{OrgUnitIDs: []string{"prod-2"}}, map[string]seen{
			"on_time_pct":   {true, []string{"prod-2"}},
			"reviews_score": {true, []string{}},
		}},
		{"unscoped viewer", domain.RoleViewer, domain.Scope{}, map[string]seen{
			"on_time_pct":   {true, []string{"prod-1", "prod-2"}},
			"reviews_score": {true, []string{}},
			"app_defects":   {false, []string{"pay"}},
		}},
		{"unscoped contributor", domain.RoleContributor, domain.Scope{}, map[string]seen{
			"on_time_pct":   {true, []string{"prod-1", "prod-2"}},
			"reviews_score": {true, []string{}},
			"app_defects":   {false, []string{"pay", "shop"}},
		}},
		{"contributor scoped to a unit reads every subject", domain.RoleContributor, domain.Scope{OrgUnitIDs: []string{"prod-2"}}, map[string]seen{
			"on_time_pct":   {true, []string{"prod-1", "prod-2"}},
			"reviews_score": {true, []string{}},
			"app_defects":   {false, []string{"pay", "shop"}},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			setScope(t, e, c.role, c.scope)
			cfg := getClose(t, e, e.tokens["t1-"+string(c.role)])
			got := map[string]seen{}
			for _, m := range cfg.Metrics {
				subjects := []string{}
				for _, so := range m.SubjectOwners {
					subjects = append(subjects, so.SubjectId)
				}
				got[m.MetricKey] = seen{m.Owner != nil || m.DueRule != nil, subjects}
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("visible = %+v, want %+v", got, c.want)
			}
			if rs, ok := metricClose(cfg, "reviews_score"); ok && (rs.Owner == nil || rs.Owner.UserId != "u-t1-contributor" || rs.DueRule == nil || rs.DueRule.Days != 10) {
				t.Errorf("reviews_score metric-level settings = %+v", rs)
			}
		})
	}
}

func TestCloseReadFilteringHidesUnreadableMetrics(t *testing.T) {
	seven := domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 7}
	for _, c := range []struct {
		name   string
		scope  domain.Scope
		metric string
	}{
		{"viewer scoped to a unit holding none of the metric's subjects", domain.Scope{OrgUnitIDs: []string{"seg-b"}}, "reviews_score"},
		{"viewer scoped to another product than the metric's items", domain.Scope{OrgUnitIDs: []string{"prod-2"}}, "app_defects"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTestEnv(t)
			seedDelivery(t, e)
			if _, err := e.store.PutCloseConfig(context.Background(), "t1", domain.CloseConfig{
				ScorecardID: "delivery",
				Metrics:     map[string]domain.MetricClose{c.metric: {Due: seven, Owner: "u-t1-contributor", BySubject: map[string]string{"pay": "u-t1-contributor"}}},
				UpdatedBy:   "u-t1-admin",
			}, 0); err != nil {
				t.Fatal(err)
			}
			setScope(t, e, domain.RoleViewer, c.scope)
			viewer := e.tokens["t1-viewer"]
			bodies := map[string]string{}
			for _, path := range []string{closePath, "/scorecards/delivery/entry?period=2026-M09", "/scorecards/delivery/view?periods=2026-M09"} {
				status, raw := e.call(t, viewer, "GET", path, nil)
				if status != 200 {
					t.Fatalf("GET %s = %d: %s", path, status, raw)
				}
				bodies["GET "+path] = string(raw)
			}
			for _, tool := range []struct {
				name string
				args map[string]any
			}{
				{"get_close_config", map[string]any{"sc": "delivery"}},
				{"get_data_entry", map[string]any{"sc": "delivery", "period": "2026-M09"}},
				{"get_scorecard_view", map[string]any{"sc": "delivery", "periods": []string{"2026-M09"}}},
			} {
				res := mcpToolCall(t, e, viewer, tool.name, tool.args)
				if res.IsError {
					t.Fatalf("MCP %s: %s", tool.name, res.Text)
				}
				bodies["MCP "+tool.name] = res.Text
			}
			for where, body := range bodies {
				for _, leak := range []string{"u-t1-contributor", "User u-t1-contributor", "u-t1-admin"} {
					if strings.Contains(body, leak) {
						t.Errorf("%s shows %q: %s", where, leak, body)
					}
				}
			}
			for _, where := range []string{"GET " + closePath, "MCP get_close_config"} {
				for _, leak := range []string{c.metric, `"days":7`} {
					if strings.Contains(bodies[where], leak) {
						t.Errorf("%s shows %q: %s", where, leak, bodies[where])
					}
				}
			}
		})
	}
}
