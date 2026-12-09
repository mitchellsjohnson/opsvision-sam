package httpapi

import (
	"context"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"opsvision/internal/closing"
	"opsvision/internal/demo"
	"opsvision/internal/domain"
	"opsvision/internal/period"
)

const boardPath = "/scorecards/delivery/close-board"

type cellID struct{ metric, subject string }

func getBoard(t *testing.T, e *testEnv, token, path, query string) CloseBoard {
	t.Helper()
	var b CloseBoard
	e.expect(t, 200, token, "GET", path+"?"+query, nil, &b)
	return b
}

func boardStates(b CloseBoard) map[cellID]CloseState {
	out := map[cellID]CloseState{}
	for _, r := range b.Rows {
		out[cellID{r.MetricKey, r.SubjectId}] = r.State
	}
	return out
}

func boardCells(b CloseBoard) []cellID {
	out := []cellID{}
	for _, r := range b.Rows {
		out = append(out, cellID{r.MetricKey, r.SubjectId})
	}
	return out
}

func boardRow(t *testing.T, b CloseBoard, metric, subject string) CloseBoardRow {
	t.Helper()
	for _, r := range b.Rows {
		if r.MetricKey == metric && r.SubjectId == subject {
			return r
		}
	}
	t.Fatalf("no board row %s/%s in %v", metric, subject, boardCells(b))
	return CloseBoardRow{}
}

func naWrite(measure, subject, p, reason string) map[string]any {
	return map[string]any{"measureKey": measure, "subjectId": subject, "period": p, "naReason": reason, "expectedRevision": 0}
}

func putOverride(t *testing.T, e *testEnv, metric, subject, p string) {
	t.Helper()
	per, err := period.Parse(p)
	if err != nil {
		t.Fatal(err)
	}
	o := domain.Override{MetricKey: metric, SubjectID: subject, Period: per, Value: pf(4), Reason: "counted by hand", By: "u-t1-admin", At: testNow}
	if err := e.store.PutOverride(context.Background(), "t1", "delivery", o); err != nil {
		t.Fatal(err)
	}
}

func seedCloseSeptember(t *testing.T, e *testEnv) {
	t.Helper()
	seedDelivery(t, e)
	putDue(t, e, rule(8), []map[string]any{{"metricKey": "app_defects", "dueRule": rule(20)}}, 0)
	e.expect(t, 200, e.tokens["t1-admin"], "POST", "/scorecards/delivery/data:batch", batchBody(
		wr("on_time", "prod-1", "2026-M09", 9, 0), wr("committed", "prod-1", "2026-M09", 10, 0),
		wr("on_time", "prod-2", "2026-M09", 9, 0),
		naWrite("reviews", "prod-1", "2026-Q3", "no reviews this quarter"),
	), nil)
	putOverride(t, e, "reviews_score", "prod-1", "2026-Q3")
	putOverride(t, e, "reviews_score", "prod-2", "2026-Q3")
}

func TestCloseBoardStates(t *testing.T) {
	e := newTestEnv(t)
	seedCloseSeptember(t, e)
	status, raw := e.call(t, e.tokens["t1-admin"], "GET", boardPath+"?period=2026-M09", nil)
	if status != 200 || !strings.Contains(string(raw), `"lock":null`) {
		t.Fatalf("board: %d %s", status, raw)
	}
	b := getBoard(t, e, e.tokens["t1-admin"], boardPath, "period=2026-M09")
	want := map[cellID]CloseState{
		{"on_time_pct", "prod-1"}:   CloseStateReceived,
		{"on_time_pct", "prod-2"}:   CloseStateLate,
		{"reviews_score", "prod-1"}: CloseStateNotApplicable,
		{"reviews_score", "prod-2"}: CloseStateOverridden,
		{"app_defects", "pay"}:      CloseStateMissing,
		{"app_defects", "shop"}:     CloseStateMissing,
	}
	if got := boardStates(b); !reflect.DeepEqual(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
	wantOrder := []cellID{{"on_time_pct", "prod-1"}, {"on_time_pct", "prod-2"}, {"reviews_score", "prod-1"}, {"reviews_score", "prod-2"}, {"app_defects", "pay"}, {"app_defects", "shop"}}
	if got := boardCells(b); !reflect.DeepEqual(got, wantOrder) {
		t.Errorf("row order = %v, want %v", got, wantOrder)
	}
	if want := (CloseBoardCounts{Total: 6, Missing: 2, Late: 1, Received: 1, Overridden: 1, NotApplicable: 1}); b.Counts != want {
		t.Errorf("counts = %+v, want %+v", b.Counts, want)
	}
	if b.Period != "2026-M09" || b.AsOf.String() != "2026-10-15" || b.Lock != nil {
		t.Errorf("header = %s as of %s, lock %+v", b.Period, b.AsOf, b.Lock)
	}
	late := boardRow(t, b, "on_time_pct", "prod-2")
	if late.DueDate == nil || late.DueDate.String() != "2026-10-12" || late.Period != "2026-M09" || late.MetricName != "On-time delivery" || late.SubjectName != "Product Two" {
		t.Errorf("late row = %+v", late)
	}
	if r := boardRow(t, b, "reviews_score", "prod-2"); r.Period != "2026-Q3" {
		t.Errorf("quarterly row period = %s, want the data period 2026-Q3", r.Period)
	}
	if r := boardRow(t, b, "app_defects", "pay"); r.DueDate == nil || r.DueDate.String() != "2026-10-28" {
		t.Errorf("app_defects due = %v, want the metric's own rule", r.DueDate)
	}

	october := getBoard(t, e, e.tokens["t1-admin"], boardPath, "period=2026-M10")
	if got := boardCells(october); len(got) != 4 || slicesHas(got, cellID{"reviews_score", "prod-1"}) {
		t.Errorf("October expects %v; the quarterly metric is not due before its quarter's last month", got)
	}
}

func slicesHas(cs []cellID, c cellID) bool {
	for _, x := range cs {
		if x == c {
			return true
		}
	}
	return false
}

func TestCloseBoardDueBoundary(t *testing.T) {
	var now atomic.Int64
	e := newTestEnvDeps(t, nil, func(d *Deps) { d.Now = func() time.Time { return time.Unix(0, now.Load()).UTC() } })
	now.Store(testNow.UnixNano())
	seedCloseSeptember(t, e)
	cases := []struct {
		now  time.Time
		want CloseState
	}{
		{time.Date(2026, time.October, 12, 23, 59, 0, 0, time.UTC), CloseStateMissing},
		{time.Date(2026, time.October, 13, 0, 0, 0, 0, time.UTC), CloseStateLate},
	}
	for _, c := range cases {
		now.Store(c.now.UnixNano())
		b := getBoard(t, e, e.tokens["t1-admin"], boardPath, "period=2026-M09")
		if r := boardRow(t, b, "on_time_pct", "prod-2"); r.State != c.want || r.DueDate.String() != "2026-10-12" {
			t.Errorf("at %s: state %s due %s, want %s", c.now, r.State, r.DueDate, c.want)
		}
		if b.AsOf.String() != c.now.Format("2006-01-02") {
			t.Errorf("at %s: asOf %s", c.now, b.AsOf)
		}
	}
}

func TestCloseBoardOwnerFilter(t *testing.T) {
	e := newTestEnv(t)
	seedCloseSeptember(t, e)
	ctx := context.Background()
	gone := domain.Membership{UserID: "u-t1-gone", Email: "gone@example.test", Name: "Gone", Role: domain.RoleViewer,
		Scope: domain.Scope{OrgUnitIDs: []string{}, MetricKeys: []string{}}, CreatedAt: testNow}
	if err := e.store.PutMembership(ctx, "t1", gone); err != nil {
		t.Fatal(err)
	}
	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct"}})
	assign(t, e, map[string]any{"ownerUserId": "u-t1-admin", "metricKeys": []string{"app_defects"}, "orgUnitId": "prod-1"})
	assign(t, e, map[string]any{"ownerUserId": "u-t1-gone", "metricKeys": []string{"reviews_score"}})
	if err := e.store.DeleteMembership(ctx, "t1", "u-t1-gone"); err != nil {
		t.Fatal(err)
	}
	admin, contributor := e.tokens["t1-admin"], e.tokens["t1-contributor"]
	cases := []struct {
		name, token, owner string
		want               []cellID
		counts             CloseBoardCounts
	}{
		{"a user id", admin, "u-t1-contributor", []cellID{{"on_time_pct", "prod-1"}, {"on_time_pct", "prod-2"}},
			CloseBoardCounts{Total: 2, Received: 1, Late: 1}},
		{"me as the contributor", contributor, "me", []cellID{{"on_time_pct", "prod-1"}, {"on_time_pct", "prod-2"}},
			CloseBoardCounts{Total: 2, Received: 1, Late: 1}},
		{"me as the admin", admin, "me", []cellID{{"app_defects", "pay"}}, CloseBoardCounts{Total: 1, Missing: 1}},
		{"unassigned", admin, "unassigned", []cellID{{"app_defects", "shop"}}, CloseBoardCounts{Total: 1, Missing: 1}},
		{"a former owner", admin, "u-t1-gone", []cellID{{"reviews_score", "prod-1"}, {"reviews_score", "prod-2"}},
			CloseBoardCounts{Total: 2, NotApplicable: 1, Overridden: 1}},
		{"nobody's id", admin, "u-t1-viewer", []cellID{}, CloseBoardCounts{}},
	}
	for _, c := range cases {
		b := getBoard(t, e, c.token, boardPath, "period=2026-M09&owner="+url.QueryEscape(c.owner))
		if got := boardCells(b); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: rows %v, want %v", c.name, got, c.want)
		}
		if b.Counts != c.counts {
			t.Errorf("%s: counts %+v, want %+v", c.name, b.Counts, c.counts)
		}
	}

	b := getBoard(t, e, admin, boardPath, "period=2026-M09")
	if o := boardRow(t, b, "reviews_score", "prod-1").Owner; o == nil || *o != (OwnerRef{UserId: "u-t1-gone", State: OwnerStateFormer}) {
		t.Errorf("former owner = %+v", o)
	}
	if o := boardRow(t, b, "on_time_pct", "prod-1").Owner; o == nil || *o != (OwnerRef{UserId: "u-t1-contributor", Name: "User u-t1-contributor", State: OwnerStateActive}) {
		t.Errorf("active owner = %+v", o)
	}
	if o := boardRow(t, b, "app_defects", "shop").Owner; o != nil {
		t.Errorf("unassigned row owner = %+v", o)
	}
}

func TestCloseBoardScopeFilter(t *testing.T) {
	e := newTestEnv(t)
	seedCloseSeptember(t, e)
	admin := e.tokens["t1-admin"]
	cases := []struct {
		scope string
		want  []cellID
	}{
		{"seg-a", []cellID{{"on_time_pct", "prod-1"}, {"on_time_pct", "prod-2"}, {"reviews_score", "prod-1"}, {"reviews_score", "prod-2"}, {"app_defects", "pay"}}},
		{"prod-1", []cellID{{"on_time_pct", "prod-1"}, {"reviews_score", "prod-1"}, {"app_defects", "pay"}}},
		{"seg-b", []cellID{}},
	}
	for _, c := range cases {
		b := getBoard(t, e, admin, boardPath, "period=2026-M09&scope="+c.scope)
		if got := boardCells(b); !reflect.DeepEqual(got, c.want) {
			t.Errorf("scope %s: rows %v, want %v", c.scope, got, c.want)
		}
		if b.Counts.Total != len(c.want) {
			t.Errorf("scope %s: total %d, want %d", c.scope, b.Counts.Total, len(c.want))
		}
	}

	unknown := e.expectError(t, 400, "invalid", admin, "GET", boardPath+"?period=2026-M09&scope=nowhere", nil)
	if len(unknown.Error.Details) != 1 || unknown.Error.Details[0].Path != "scope" {
		t.Fatalf("unknown scope details = %+v", unknown.Error.Details)
	}
	setScope(t, e, domain.RoleViewer, domain.Scope{OrgUnitIDs: []string{"prod-1"}})
	viewer := e.tokens["t1-viewer"]
	own := boardCells(getBoard(t, e, viewer, boardPath, "period=2026-M09&scope=prod-1"))
	if len(own) != 3 {
		t.Errorf("viewer at its own unit sees %v", own)
	}
	if above := boardCells(getBoard(t, e, viewer, boardPath, "period=2026-M09&scope=seg-a")); !reflect.DeepEqual(above, own) {
		t.Errorf("viewer scoped to prod-1 asking for seg-a sees %v, want only its readable rows %v", above, own)
	}
}

func TestCloseBoardStateFilter(t *testing.T) {
	e := newTestEnv(t)
	seedCloseSeptember(t, e)
	admin := e.tokens["t1-admin"]
	all := getBoard(t, e, admin, boardPath, "period=2026-M09")
	b := getBoard(t, e, admin, boardPath, "period=2026-M09&state=late&state=missing")
	want := []cellID{{"on_time_pct", "prod-2"}, {"app_defects", "pay"}, {"app_defects", "shop"}}
	if got := boardCells(b); !reflect.DeepEqual(got, want) {
		t.Errorf("late or missing rows = %v, want %v", got, want)
	}
	if b.Counts != all.Counts {
		t.Errorf("counts under a state filter = %+v, want the unfiltered %+v", b.Counts, all.Counts)
	}
	if got := boardCells(getBoard(t, e, admin, boardPath, "period=2026-M09&state=not_applicable")); !reflect.DeepEqual(got, []cellID{{"reviews_score", "prod-1"}}) {
		t.Errorf("not applicable rows = %v", got)
	}
}

func TestCloseBoardReadScope(t *testing.T) {
	e := newTestEnv(t)
	seedCloseSeptember(t, e)
	viewer := e.tokens["t1-viewer"]
	summaryCounts := func(token string) MetricSummaryCounts {
		var l MetricSummaryList
		e.expect(t, 200, token, "GET", "/scorecards/delivery/metric-summaries?period=2026-M09&countsOnly=true", nil, &l)
		return l.Counts
	}
	sum := func(c MetricSummaryCounts) int { return c.Missing + c.Stale + c.Written + c.Optional }

	adminBoard := getBoard(t, e, e.tokens["t1-admin"], boardPath, "period=2026-M09")
	if adminBoard.ExecSummaries.Counts != summaryCounts(e.tokens["t1-admin"]) {
		t.Errorf("admin summary counts %+v differ from the list's", adminBoard.ExecSummaries.Counts)
	}

	setScope(t, e, domain.RoleViewer, domain.Scope{MetricKeys: []string{"on_time_pct"}})
	b := getBoard(t, e, viewer, boardPath, "period=2026-M09")
	if got := boardCells(b); !reflect.DeepEqual(got, []cellID{{"on_time_pct", "prod-1"}, {"on_time_pct", "prod-2"}}) {
		t.Errorf("metric-scoped viewer rows = %v", got)
	}
	if want := (CloseBoardCounts{Total: 2, Received: 1, Late: 1}); b.Counts != want {
		t.Errorf("metric-scoped viewer counts = %+v, want %+v", b.Counts, want)
	}
	byMetric := b.ExecSummaries.Counts
	if byMetric != summaryCounts(viewer) || sum(byMetric) != 1 || sum(adminBoard.ExecSummaries.Counts) != 3 {
		t.Errorf("metric-scoped summary counts %+v, list %+v, admin %+v", byMetric, summaryCounts(viewer), adminBoard.ExecSummaries.Counts)
	}

	setScope(t, e, domain.RoleViewer, domain.Scope{OrgUnitIDs: []string{"prod-2"}})
	b = getBoard(t, e, viewer, boardPath, "period=2026-M09")
	if got := boardCells(b); !reflect.DeepEqual(got, []cellID{{"on_time_pct", "prod-2"}, {"reviews_score", "prod-2"}}) {
		t.Errorf("unit-scoped viewer rows = %v; pay is under prod-1 and shop is unattached", got)
	}
	if want := (CloseBoardCounts{Total: 2, Late: 1, Overridden: 1}); b.Counts != want {
		t.Errorf("unit-scoped viewer counts = %+v, want %+v", b.Counts, want)
	}
	if b.ExecSummaries.Counts != summaryCounts(viewer) || sum(b.ExecSummaries.Counts) != 0 || len(b.ExecSummaries.Needed) != 0 {
		t.Errorf("unit-scoped viewer reads no company cell, yet summary counts %+v, needed %d", b.ExecSummaries.Counts, len(b.ExecSummaries.Needed))
	}
}

func TestCloseBoardCanEnter(t *testing.T) {
	e := newTestEnv(t)
	seedCloseSeptember(t, e)
	setScope(t, e, domain.RoleContributor, domain.Scope{OrgUnitIDs: []string{"prod-1"}})
	canEnter := func(token string) map[cellID]bool {
		out := map[cellID]bool{}
		for _, r := range getBoard(t, e, token, boardPath, "period=2026-M09").Rows {
			out[cellID{r.MetricKey, r.SubjectId}] = r.CanEnter
		}
		return out
	}
	want := map[cellID]bool{
		{"on_time_pct", "prod-1"}: true, {"on_time_pct", "prod-2"}: false,
		{"reviews_score", "prod-1"}: true, {"reviews_score", "prod-2"}: false,
		{"app_defects", "pay"}: true, {"app_defects", "shop"}: false,
	}
	if got := canEnter(e.tokens["t1-contributor"]); !reflect.DeepEqual(got, want) {
		t.Errorf("contributor canEnter = %v, want %v", got, want)
	}
	for c, ok := range canEnter(e.tokens["t1-viewer"]) {
		if ok {
			t.Errorf("viewer may enter %v", c)
		}
	}
	for c, ok := range canEnter(e.tokens["t1-admin"]) {
		if !ok {
			t.Errorf("admin may not enter %v", c)
		}
	}
}

func TestCloseBoardMatchesEnterData(t *testing.T) {
	e := newDemoEnv(t)
	path := "/scorecards/" + demo.ScorecardID
	for _, month := range []string{"2026-M09", "2026-M10"} {
		var g EntryGrid
		e.expect(t, 200, e.tokens["admin"], "GET", path+"/entry?period="+month, nil, &g)
		want := map[cellID]bool{}
		for _, r := range g.Rows {
			for _, k := range r.MetricKeys {
				want[cellID{k, r.SubjectId}] = true
			}
		}
		b := getBoard(t, e, e.tokens["admin"], path+"/close-board", "period="+month)
		got := map[cellID]bool{}
		for _, c := range boardCells(b) {
			if got[c] {
				t.Errorf("%s: %v appears twice", month, c)
			}
			got[c] = true
		}
		if len(want) == 0 || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: board has %d (metric, subject) pairs, Enter data %d; they must be the same set", month, len(got), len(want))
		}
	}
}

func TestCloseBoardSummariesMatchTheList(t *testing.T) {
	e := newDemoEnv(t)
	path := "/scorecards/" + demo.ScorecardID
	type slot struct {
		metric string
		state  SummaryState
		period string
	}
	for _, role := range []string{"admin", "contributor", "viewer"} {
		token := e.tokens[role]
		var counts, all MetricSummaryList
		e.expect(t, 200, token, "GET", path+"/metric-summaries?period=2026-M10&countsOnly=true", nil, &counts)
		e.expect(t, 200, token, "GET", path+"/metric-summaries?period=2026-M10&state=all", nil, &all)
		if all.NextCursor != nil {
			t.Fatalf("%s: the list is paged; compare every page", role)
		}
		want := []slot{}
		for _, s := range all.Items {
			if s.State == SummaryStateMissing || s.State == SummaryStateStale {
				want = append(want, slot{s.MetricKey, s.State, s.Period})
			}
		}
		b := getBoard(t, e, token, path+"/close-board", "period=2026-M10")
		got := []slot{}
		for _, s := range b.ExecSummaries.Needed {
			got = append(got, slot{s.MetricKey, s.State, s.Period})
		}
		if b.ExecSummaries.Counts != counts.Counts {
			t.Errorf("%s: board summary counts %+v, list %+v", role, b.ExecSummaries.Counts, counts.Counts)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: needed %v, want the list's missing and stale %v", role, got, want)
		}
		if role == "admin" && len(want) == 0 {
			t.Errorf("admin: the demo month needs no summary, so this test proves nothing")
		}
	}
}

func TestCloseBoardErrors(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	e.expectError(t, 404, "not_found", e.tokens["t2-admin"], "GET", boardPath+"?period=2026-M09", nil)
	e.expectError(t, 404, "not_found", e.tokens["t1-admin"], "GET", "/scorecards/nope/close-board?period=2026-M09", nil)
	admin := e.tokens["t1-admin"]
	for name, c := range map[string]struct{ query, path string }{
		"a quarter":      {"period=2026-Q3", "period"},
		"not a period":   {"period=2026-09", "period"},
		"a bad state":    {"period=2026-M09&state=done", "state[0]"},
		"an empty owner": {"period=2026-M09&owner=", "owner"},
	} {
		got := e.expectError(t, 400, "invalid", admin, "GET", boardPath+"?"+c.query, nil)
		if len(got.Error.Details) != 1 || got.Error.Details[0].Path != c.path {
			t.Errorf("%s: details %+v, want one at %s", name, got.Error.Details, c.path)
		}
	}
}

func TestCloseBoardNoVersion(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	b := getBoard(t, e, e.tokens["t1-admin"], boardPath, "period=2025-M10")
	if len(b.Rows) != 0 || b.Counts != (CloseBoardCounts{}) || len(b.ExecSummaries.Needed) != 0 {
		t.Errorf("a month before the methodology: %+v", b)
	}
}

func TestAPICloseStateCoversEveryState(t *testing.T) {
	seen := map[CloseState]bool{}
	for _, s := range closing.States {
		w := apiCloseState(s)
		if !w.Valid() || seen[w] {
			t.Errorf("state %d maps to %q, invalid or taken", s, w)
		}
		seen[w] = true
		if back, ok := parseCloseState(w); !ok || back != s {
			t.Errorf("parseCloseState(%q) = %d, %v; want %d", w, back, ok, s)
		}
	}
	if len(seen) != len(closing.States) {
		t.Errorf("%d wire states for %d states", len(seen), len(closing.States))
	}
}

func TestCloseBoardLockedMonth(t *testing.T) {
	e := newTestEnv(t)
	seedCloseSeptember(t, e)
	status, raw := e.call(t, e.tokens["t1-admin"], "PUT", "/scorecards/delivery/locks/2026-M09", map[string]string{"reason": "September published"})
	if status != 200 {
		t.Fatalf("lock: %d %s", status, raw)
	}
	adminBoard := getBoard(t, e, e.tokens["t1-admin"], boardPath, "period=2026-M09")
	if adminBoard.Lock == nil || adminBoard.Lock.Period != "2026-M09" || adminBoard.Lock.Reason != "September published" {
		t.Fatalf("admin lock = %+v, want 2026-M09 lock", adminBoard.Lock)
	}
	if !boardRow(t, adminBoard, "on_time_pct", "prod-2").CanEnter {
		t.Errorf("admin canEnter = false on locked month, want true")
	}
	contribBoard := getBoard(t, e, e.tokens["t1-contributor"], boardPath, "period=2026-M09")
	if contribBoard.Lock == nil || contribBoard.Lock.Reason != "September published" {
		t.Fatalf("contributor lock = %+v, want 2026-M09 lock", contribBoard.Lock)
	}
	if boardRow(t, contribBoard, "on_time_pct", "prod-1").CanEnter {
		t.Errorf("contributor canEnter = true on locked month, want false")
	}
}
