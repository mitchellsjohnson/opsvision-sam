package httpapi

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"opsvision/internal/demo"
	"opsvision/internal/domain"
	"opsvision/internal/store"
)

const (
	workPath     = "/scorecards/delivery/work-list"
	demoWorkPath = "/scorecards/service-fulfillment/work-list"
)

func getWorkAt(t *testing.T, e *testEnv, token, path, query string) WorkList {
	t.Helper()
	var w WorkList
	e.expect(t, 200, token, "GET", path+"?"+query, nil, &w)
	return w
}

func getWork(t *testing.T, e *testEnv, token, query string) WorkList {
	t.Helper()
	return getWorkAt(t, e, token, workPath, query)
}

func taskIDs(w WorkList) []string {
	out := []string{}
	for _, x := range w.Tasks {
		out = append(out, x.Id)
	}
	return out
}

func taskNamed(t *testing.T, w WorkList, id string) WorkTask {
	t.Helper()
	for _, x := range w.Tasks {
		if x.Id == id {
			return x
		}
	}
	t.Fatalf("no task %s in %v", id, taskIDs(w))
	return WorkTask{}
}

// seedWorkSeptember is the close September of the close board tests, with
// the notice deliveries the comment tests use.
func seedWorkSeptember(t *testing.T) *notifyEnv {
	t.Helper()
	n := newNotifyEnv(t)
	seedCloseSeptember(t, n.testEnv)
	return n
}

func TestWorkListDataTasks(t *testing.T) {
	e := seedWorkSeptember(t).testEnv
	admin := e.tokens["t1-admin"]
	w := getWork(t, e, admin, "period=2026-M09")
	want := []string{"data:on_time_pct:prod-2:2026-M09", "data:app_defects:pay:2026-M09", "data:app_defects:shop:2026-M09"}
	if got := taskIDs(w); !slices.Equal(got, want) {
		t.Fatalf("tasks = %v, want %v", got, want)
	}
	if want := (WorkListCounts{Total: 3, Overdue: 1, Data: 3}); w.Counts != want {
		t.Errorf("counts = %+v, want %+v", w.Counts, want)
	}
	if w.Period != "2026-M09" || w.AsOf.String() != "2026-10-15" || w.Lock != nil {
		t.Errorf("header = %s as of %s, lock %+v", w.Period, w.AsOf, w.Lock)
	}
	late := w.Tasks[0]
	if !late.Overdue || late.Action != WorkTaskActionEnterData || late.DueDate == nil || late.DueDate.String() != "2026-10-12" ||
		late.CanAct == nil || !*late.CanAct || late.SubjectId == nil || *late.SubjectId != "prod-2" || late.Detail != "Due 2026-10-12, 3 days late" {
		t.Errorf("late task = %+v", late)
	}
	if missing := w.Tasks[1]; missing.Overdue || missing.Detail != "Missing. Due 2026-10-28" {
		t.Errorf("missing task = %+v", missing)
	}
	// The board and the list agree on what is outstanding.
	b := getBoard(t, e, admin, boardPath, "period=2026-M09")
	if b.Counts.Missing+b.Counts.Late != w.Counts.Data {
		t.Errorf("board has %d missing and late, list %d data tasks", b.Counts.Missing+b.Counts.Late, w.Counts.Data)
	}

	// Entering the data clears the tasks.
	e.expect(t, 200, admin, "POST", "/scorecards/delivery/data:batch", batchBody(
		wr("committed", "prod-2", "2026-M09", 10, 0), wr("on_time", "prod-2", "2026-M09", 9, 1),
		wr("defects", "pay", "2026-M09", 2, 0),
	), nil)
	w = getWork(t, e, admin, "period=2026-M09&category=data")
	if got := taskIDs(w); !slices.Equal(got, []string{"data:app_defects:shop:2026-M09"}) {
		t.Errorf("after entering data: %v", got)
	}
}

func TestWorkListFilters(t *testing.T) {
	e := seedWorkSeptember(t).testEnv
	admin, contributor, viewer := e.tokens["t1-admin"], e.tokens["t1-contributor"], e.tokens["t1-viewer"]
	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct"}})
	assign(t, e, map[string]any{"ownerUserId": "u-t1-admin", "metricKeys": []string{"app_defects"}, "orgUnitId": "prod-1"})

	cases := []struct {
		name, token, query string
		want               []string
	}{
		{"everyone", admin, "", []string{"data:on_time_pct:prod-2:2026-M09", "data:app_defects:pay:2026-M09", "data:app_defects:shop:2026-M09"}},
		{"assigned to me", admin, "&owner=me", []string{"data:app_defects:pay:2026-M09"}},
		{"unassigned", admin, "&owner=unassigned", []string{"data:app_defects:shop:2026-M09"}},
		{"an owner", admin, "&owner=u-t1-contributor", []string{"data:on_time_pct:prod-2:2026-M09"}},
		{"a category with none", admin, "&category=upload&category=thread", []string{}},
		{"a category", admin, "&category=data&owner=unassigned", []string{"data:app_defects:shop:2026-M09"}},
		{"a contributor sees their own", contributor, "", []string{"data:on_time_pct:prod-2:2026-M09"}},
		{"a contributor cannot widen it", contributor, "&owner=unassigned", []string{"data:on_time_pct:prod-2:2026-M09"}},
		{"a contributor cannot ask for another", contributor, "&owner=u-t1-admin", []string{"data:on_time_pct:prod-2:2026-M09"}},
		{"a contributor filters by category", contributor, "&category=thread", []string{}},
		{"a viewer has none", viewer, "", []string{}},
	}
	for _, c := range cases {
		w := getWork(t, e, c.token, "period=2026-M09"+c.query)
		if got := taskIDs(w); !slices.Equal(got, c.want) {
			t.Errorf("%s: tasks %v, want %v", c.name, got, c.want)
		}
		if w.Counts.Total != len(c.want) {
			t.Errorf("%s: counts %+v for %d tasks", c.name, w.Counts, len(c.want))
		}
	}
	if w := getWork(t, e, viewer, "period=2026-M09"); w.Period != "2026-M09" || w.Tasks == nil {
		t.Errorf("viewer list = %+v", w)
	}
}

func TestWorkListCanAct(t *testing.T) {
	e := seedWorkSeptember(t).testEnv
	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct", "app_defects"}})
	contributor := e.tokens["t1-contributor"]
	setScope(t, e, domain.RoleContributor, domain.Scope{OrgUnitIDs: []string{"prod-2"}})
	w := getWork(t, e, contributor, "period=2026-M09&category=data")
	if len(w.Tasks) != 3 {
		t.Fatalf("contributor tasks = %v", taskIDs(w))
	}
	for id, want := range map[string]bool{"data:on_time_pct:prod-2:2026-M09": true, "data:app_defects:pay:2026-M09": false} {
		if got := taskNamed(t, w, id); got.CanAct == nil || *got.CanAct != want {
			t.Errorf("%s canAct = %v, want %v", id, got.CanAct, want)
		}
	}
}

func TestWorkListErrors(t *testing.T) {
	e := seedWorkSeptember(t).testEnv
	admin := e.tokens["t1-admin"]
	for _, q := range []string{"", "period=nonsense", "period=2026-Q3", "period=2026-M09&owner=", "period=2026-M09&category=nonsense"} {
		e.expectError(t, 400, "invalid", admin, "GET", workPath+"?"+q, nil)
	}
	e.expectError(t, 404, "not_found", admin, "GET", "/scorecards/nope/work-list?period=2026-M09", nil)
	// Another tenant has no such scorecard.
	e.expectError(t, 404, "not_found", e.tokens["t2-admin"], "GET", workPath+"?period=2026-M09", nil)
	e.expectError(t, 401, "unauthorized", "", "GET", workPath+"?period=2026-M09", nil)
}

func startThread(t *testing.T, e *testEnv, token string, target map[string]any, text string) CommentThread {
	t.Helper()
	var th CommentThread
	e.expect(t, 201, token, "POST", threadsPath, map[string]any{"target": target, "text": text}, &th)
	return th
}

func TestWorkListThreadTasks(t *testing.T) {
	e := seedWorkSeptember(t).testEnv
	admin, contributor := e.tokens["t1-admin"], e.tokens["t1-contributor"]
	cell := map[string]any{"kind": "data_point", "metricKey": "on_time_pct", "subjectId": "prod-1", "period": "2026-M09"}
	assigned := startThread(t, e, admin, cell, "Can you confirm the count?")
	late := startThread(t, e, admin, periodTarget(), "Close notes")
	startThread(t, e, admin, metricTarget(), "Nobody is assigned here")
	assignTo := func(id, due string) {
		t.Helper()
		e.expect(t, 200, admin, "PATCH", threadsPath+"/"+id, map[string]any{"assign": map[string]any{"assigneeId": "u-t1-contributor", "dueDate": due}}, nil)
	}
	assignTo(assigned.Id, "2026-10-30")
	assignTo(late.Id, "2026-10-01")

	w := getWork(t, e, contributor, "period=2026-M09&category=thread")
	if got, want := taskIDs(w), []string{"thread:" + late.Id, "thread:" + assigned.Id}; !slices.Equal(got, want) {
		t.Fatalf("thread tasks = %v, want %v; overdue first", got, want)
	}
	first := w.Tasks[0]
	if !first.Overdue || first.Action != WorkTaskActionOpenThread || first.ThreadId == nil || *first.ThreadId != late.Id ||
		first.ThreadTarget == nil || first.ThreadTarget.Kind != CommentTargetKindPeriod || first.Owner == nil || first.Owner.UserId != "u-t1-contributor" {
		t.Errorf("overdue thread task = %+v", first)
	}
	if second := w.Tasks[1]; second.Overdue || second.SubjectId == nil || *second.SubjectId != "prod-1" {
		t.Errorf("open thread task = %+v", second)
	}
	// The same threads show for any month; the admin sees them for everyone.
	if n := getWork(t, e, admin, "period=2026-M10&category=thread&owner=u-t1-contributor").Counts.Thread; n != 2 {
		t.Errorf("admin sees %d threads", n)
	}
	if n := getWork(t, e, admin, "period=2026-M09&category=thread&owner=me").Counts.Thread; n != 0 {
		t.Errorf("admin owns %d threads", n)
	}

	// Resolving clears the task.
	e.expect(t, 200, contributor, "PATCH", threadsPath+"/"+late.Id, map[string]any{"resolved": true}, nil)
	if got := taskIDs(getWork(t, e, contributor, "period=2026-M09&category=thread")); !slices.Equal(got, []string{"thread:" + assigned.Id}) {
		t.Errorf("after resolving: %v", got)
	}
	// A viewer is given none, assigned or not.
	if n := getWork(t, e, e.tokens["t1-viewer"], "period=2026-M09").Counts.Total; n != 0 {
		t.Errorf("viewer has %d tasks", n)
	}
}

func TestWorkListCloseReadiness(t *testing.T) {
	e := seedWorkSeptember(t).testEnv
	admin, contributor := e.tokens["t1-admin"], e.tokens["t1-contributor"]
	closeOnly := "period=2026-M09&category=close"
	if n := getWork(t, e, admin, closeOnly).Counts.Close; n != 0 {
		t.Fatalf("close tasks while data is outstanding: %d", n)
	}
	e.expect(t, 200, admin, "POST", "/scorecards/delivery/data:batch", batchBody(
		wr("committed", "prod-2", "2026-M09", 10, 0), wr("on_time", "prod-2", "2026-M09", 9, 1),
		wr("defects", "pay", "2026-M09", 2, 0), wr("defects", "shop", "2026-M09", 3, 0),
	), nil)
	// The new numbers are off track: the month is not ready until they are explained.
	if got := taskIDs(getWork(t, e, admin, "period=2026-M09")); !slices.Equal(got, []string{"explanation:on_time_pct:acme:2026-M09"}) {
		t.Fatalf("tasks with an unexplained result = %v", got)
	}
	startThread(t, e, admin, map[string]any{"kind": "metric", "metricKey": "on_time_pct"}, "Two products slipped.")
	// A thread explains the result, yet the Report cannot be published without the summary.
	if got := taskIDs(getWork(t, e, admin, "period=2026-M09")); !slices.Equal(got, []string{"close:lock:2026-M09"}) {
		t.Fatalf("tasks with an explained result = %v", got)
	}
	e.expect(t, 200, admin, "PUT", "/scorecards/delivery/metric-summaries/on_time_pct/2026-M09", summaryBody("Two products slipped.", nil, 0), nil)
	w := getWork(t, e, admin, "period=2026-M09")
	if got, want := taskIDs(w), []string{"close:lock:2026-M09", "close:publish:2026-M09"}; !slices.Equal(got, want) {
		t.Fatalf("ready month tasks = %v, want %v", got, want)
	}
	if w.Tasks[0].Action != WorkTaskActionLockMonth || w.Tasks[1].Action != WorkTaskActionPublishReport || w.Tasks[0].Owner != nil {
		t.Errorf("close tasks = %+v", w.Tasks)
	}
	// Admins only; and not for a month that has not begun.
	if got := taskIDs(getWork(t, e, contributor, closeOnly)); len(got) != 0 {
		t.Errorf("contributor close tasks = %v", got)
	}
	if got := taskIDs(getWork(t, e, admin, "period=2026-M12&category=close")); len(got) != 0 {
		t.Errorf("a future month has close tasks = %v", got)
	}

	e.expect(t, 200, admin, "PUT", "/scorecards/delivery/locks/2026-M09", map[string]string{"reason": "closed"}, nil)
	w = getWork(t, e, admin, "period=2026-M09")
	if got := taskIDs(w); !slices.Equal(got, []string{"close:publish:2026-M09"}) || w.Lock == nil {
		t.Fatalf("after locking: %v, lock %+v", got, w.Lock)
	}
	e.expect(t, 200, admin, "POST", "/scorecards/delivery/reports/2026-M09/publish", map[string]any{}, nil)
	if got := taskIDs(getWork(t, e, admin, "period=2026-M09")); len(got) != 0 {
		t.Fatalf("after publishing: %v", got)
	}

	// Data revised after publication asks for a new revision.
	e.expect(t, 200, admin, "PUT", "/scorecards/delivery/locks/2026-M09", nil, nil)
	e.expect(t, 200, admin, "POST", "/scorecards/delivery/data:batch", batchBody(wr("defects", "shop", "2026-M09", 4, 1)), nil)
	w = getWork(t, e, admin, "period=2026-M09")
	if got := taskIDs(w); !slices.Equal(got, []string{"close:republish:2026-M09"}) || w.Tasks[0].Action != WorkTaskActionRepublishReport {
		t.Fatalf("after revising: %v", got)
	}
	e.expect(t, 200, admin, "POST", "/scorecards/delivery/reports/2026-M09/publish", map[string]any{}, nil)
	if got := taskIDs(getWork(t, e, admin, "period=2026-M09")); len(got) != 0 {
		t.Errorf("after republishing: %v", got)
	}
}

func TestWorkListExplanations(t *testing.T) {
	e := newDemoEnv(t)
	admin, contributor := e.tokens["admin"], e.tokens["contributor"]
	q := "period=2026-M10&category=explanation"
	w := getWorkAt(t, e, admin, demoWorkPath, q)
	var want []string
	for _, c := range append(slices.Clone(demo.SummaryStale), demo.SummaryMissing...) {
		want = append(want, "explanation:"+c.MetricKey+":acme:2026-M10")
	}
	got := taskIDs(w)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("explanation tasks = %v, want %v", got, want)
	}
	missing := taskNamed(t, w, "explanation:support_backlog:acme:2026-M10")
	if missing.SummaryState == nil || *missing.SummaryState != SummaryStateMissing || missing.Action != WorkTaskActionWriteSummary || !*missing.CanAct ||
		missing.Status == nil || *missing.Status != "R" || missing.ThreadTarget == nil || missing.ThreadTarget.Kind != CommentTargetKindMetric {
		t.Errorf("missing task = %+v", missing)
	}
	stale := taskNamed(t, w, "explanation:spend_vs_plan:acme:2026-M10")
	if stale.SummaryState == nil || *stale.SummaryState != SummaryStateStale {
		t.Errorf("stale task = %+v", stale)
	}
	// The same slots the close board lists as needed.
	if b := getBoard(t, e, admin, "/scorecards/service-fulfillment/close-board", "period=2026-M10"); len(b.ExecSummaries.Needed) != len(w.Tasks) {
		t.Errorf("board needs %d summaries, list has %d", len(b.ExecSummaries.Needed), len(w.Tasks))
	}
	// A contributor is only given what is assigned to them, and cannot write the summary.
	c := getWorkAt(t, e, contributor, demoWorkPath, q)
	if got := taskIDs(c); !slices.Equal(got, []string{"explanation:spend_vs_plan:acme:2026-M10", "explanation:support_backlog:acme:2026-M10"}) &&
		!slices.Equal(got, []string{"explanation:support_backlog:acme:2026-M10", "explanation:spend_vs_plan:acme:2026-M10"}) {
		t.Fatalf("contributor explanation tasks = %v", got)
	}
	if x := taskNamed(t, c, "explanation:support_backlog:acme:2026-M10"); x.Action != WorkTaskActionOpenThread || *x.CanAct {
		t.Errorf("contributor task = %+v", x)
	}

	// A comment thread on the metric explains it; resolving it keeps it explained.
	var th CommentThread
	e.expect(t, 201, admin, "POST", "/scorecards/service-fulfillment/comment-threads", map[string]any{
		"target": map[string]any{"kind": "metric", "metricKey": "support_backlog"}, "text": "A vendor outage drove it."}, &th)
	if got := taskIDs(getWorkAt(t, e, admin, demoWorkPath, q)); slices.Contains(got, "explanation:support_backlog:acme:2026-M10") || len(got) != len(want)-1 {
		t.Errorf("a live thread leaves the task: %v", got)
	}
	e.expect(t, 200, admin, "PATCH", "/scorecards/service-fulfillment/comment-threads/"+th.Id, map[string]any{"resolved": true}, nil)
	if got := taskIDs(getWorkAt(t, e, admin, demoWorkPath, q)); slices.Contains(got, "explanation:support_backlog:acme:2026-M10") || len(got) != len(want)-1 {
		t.Errorf("a resolved thread brings the task back: %v", got)
	}
	// A thread does not settle a stale summary, but rewriting it does.
	e.expect(t, 201, admin, "POST", "/scorecards/service-fulfillment/comment-threads", map[string]any{
		"target": map[string]any{"kind": "metric", "metricKey": "spend_vs_plan"}, "text": "Looking."}, nil)
	if got := taskIDs(getWorkAt(t, e, admin, demoWorkPath, q)); !slices.Contains(got, "explanation:spend_vs_plan:acme:2026-M10") {
		t.Errorf("a thread cleared a stale summary: %v", got)
	}
	e.expect(t, 200, admin, "PUT", summaryPath("support_backlog", "2026-M10"), summaryBody("Vendor outage.", nil, 0), nil)
	var stored metricSummaryJSON
	e.expect(t, 200, admin, "GET", summaryPath("spend_vs_plan", "2026-M10"), nil, &stored)
	e.expect(t, 200, admin, "PUT", summaryPath("spend_vs_plan", "2026-M10"), summaryBody("Plan was revised.", nil, stored.Revision), nil)
	if got := taskIDs(getWorkAt(t, e, admin, demoWorkPath, q)); len(got) != len(want)-2 {
		t.Errorf("after writing summaries: %v", got)
	}
}

func TestWorkListUnitCells(t *testing.T) {
	e := newDemoEnv(t)
	admin := e.tokens["admin"]
	company := getWorkAt(t, e, admin, demoWorkPath, "period=2026-M10&category=explanation")
	all := getWorkAt(t, e, admin, demoWorkPath, "period=2026-M10&category=explanation&includeUnitCells=true")
	if all.Counts.Explanation <= company.Counts.Explanation {
		t.Fatalf("unit cells add nothing: %d company, %d with units", company.Counts.Explanation, all.Counts.Explanation)
	}
	var unit WorkTask
	for _, x := range all.Tasks {
		if x.SummaryState == nil {
			unit = x
			break
		}
	}
	if unit.Action != WorkTaskActionOpenThread || unit.ThreadTarget == nil || unit.ThreadTarget.Kind != CommentTargetKindDataPoint ||
		unit.Status == nil || (*unit.Status != "Y" && *unit.Status != "R") || *unit.SubjectId == "acme" {
		t.Fatalf("unit task = %+v", unit)
	}
	e.expect(t, 201, admin, "POST", "/scorecards/service-fulfillment/comment-threads", map[string]any{"target": unit.ThreadTarget, "text": "Known."}, nil)
	after := getWorkAt(t, e, admin, demoWorkPath, "period=2026-M10&category=explanation&includeUnitCells=true")
	if after.Counts.Explanation != all.Counts.Explanation-1 || slices.Contains(taskIDs(after), unit.Id) {
		t.Errorf("a thread on the cell leaves its task: %d of %d", after.Counts.Explanation, all.Counts.Explanation)
	}
	// Off by default, and a viewer reads none.
	if getWorkAt(t, e, e.tokens["viewer"], demoWorkPath, "period=2026-M10&includeUnitCells=true").Counts.Total != 0 {
		t.Error("viewer has tasks")
	}
}

func TestWorkListUploadTasks(t *testing.T) {
	e := newDemoEnv(t)
	admin := e.tokens["admin"]
	ctx := context.Background()
	put := func(source string) {
		t.Helper()
		body := `{"name":"Epics export","recordType":"epic","source":"` + source + `","file":{"format":"csv","headerRow":1},"fullExport":false,"fields":{}}`
		if err := e.store.PutTemplate(ctx, demo.TenantID, store.Template{ID: "epics-export", Name: "Epics export", Profile: "records", Body: []byte(body)}); err != nil {
			t.Fatal(err)
		}
	}
	q := "period=2026-M10&category=upload"
	// The demo's incident template feeds no measure of a metric, so it has no task.
	if n := getWorkAt(t, e, admin, demoWorkPath, q).Counts.Upload; n != 0 {
		t.Fatalf("upload tasks before the template: %d", n)
	}
	put("epic-tracker")
	w := getWorkAt(t, e, admin, demoWorkPath, q)
	if got := taskIDs(w); !slices.Equal(got, []string{"upload:epics-export:2026-M10"}) {
		t.Fatalf("upload tasks = %v", got)
	}
	x := w.Tasks[0]
	if !x.Overdue || x.Action != WorkTaskActionImport || x.TemplateId == nil || *x.TemplateId != "epics-export" || x.DueDate == nil || x.DueDate.String() != "2026-11-11" {
		t.Errorf("upload task = %+v", x)
	}
	// Contributors do not import.
	if n := getWorkAt(t, e, e.tokens["contributor"], demoWorkPath, q).Counts.Upload; n != 0 {
		t.Errorf("contributor upload tasks: %d", n)
	}
	// A month that closes no metric fed by the records has none.
	if n := getWorkAt(t, e, admin, demoWorkPath, "period=2026-M06&category=upload").Counts.Upload; n != 0 {
		t.Errorf("upload tasks before records start: %d", n)
	}

	// An upload as of before the month ends does not count; one as of its last day does.
	sn := domain.Snapshot{ID: "sn-early", RecordType: "epic", Source: "epic-tracker", TemplateID: "epics-export", AsOf: domain.Date{Time: demoNow.AddDate(0, -1, -15)}, CreatedAt: demoNow, Counts: map[string]int{}}
	if err := e.store.ApplySnapshot(ctx, demo.TenantID, sn, nil); err != nil {
		t.Fatal(err)
	}
	if n := getWorkAt(t, e, admin, demoWorkPath, q).Counts.Upload; n != 1 {
		t.Fatalf("an early upload clears the task: %d", n)
	}
	d, _ := domain.ParseDate("2026-10-31")
	sn = domain.Snapshot{ID: "sn-end", RecordType: "epic", Source: "epic-tracker", TemplateID: "epics-export", AsOf: d, CreatedAt: demoNow, Counts: map[string]int{}}
	if err := e.store.ApplySnapshot(ctx, demo.TenantID, sn, nil); err != nil {
		t.Fatal(err)
	}
	if got := getWorkAt(t, e, admin, demoWorkPath, q); got.Counts.Upload != 0 || !reflect.DeepEqual(got.Tasks, []WorkTask{}) {
		t.Errorf("after the upload: %+v", got)
	}
}

func TestWorkListResolvedThreadsStayExplanations(t *testing.T) {
	e := newDemoEnv(t)
	admin := e.tokens["admin"]
	const sc = "/scorecards/service-fulfillment/comment-threads"
	q := "period=2026-M10&includeUnitCells=true"
	before := getWorkAt(t, e, admin, demoWorkPath, q)
	var unit WorkTask
	for _, x := range before.Tasks {
		if x.Category == WorkTaskCategoryExplanation && x.SummaryState == nil {
			unit = x
			break
		}
	}
	if unit.Id == "" {
		t.Fatal("no unit cell task to explain")
	}
	const metricTask = "explanation:support_backlog:acme:2026-M10"
	resolveAfterAssigning := func(target any, text string) {
		t.Helper()
		var th CommentThread
		e.expect(t, 201, admin, "POST", sc, map[string]any{"target": target, "text": text}, &th)
		e.expect(t, 200, admin, "PATCH", sc+"/"+th.Id, map[string]any{"assign": map[string]any{"assigneeId": "dev|contributor", "dueDate": "2026-11-20"}}, nil)
		if !slices.Contains(taskIDs(getWorkAt(t, e, admin, demoWorkPath, q)), "thread:"+th.Id) {
			t.Fatalf("assigned thread %s has no task", th.Id)
		}
		e.expect(t, 200, admin, "PATCH", sc+"/"+th.Id, map[string]any{"resolved": true}, nil)
	}
	resolveAfterAssigning(map[string]any{"kind": "metric", "metricKey": "support_backlog"}, "A vendor outage drove it.")
	resolveAfterAssigning(unit.ThreadTarget, "Known.")

	after := getWorkAt(t, e, admin, demoWorkPath, q)
	got := taskIDs(after)
	if after.Counts.Thread != 0 {
		t.Errorf("resolved threads still have tasks: %v", got)
	}
	if slices.Contains(got, metricTask) || slices.Contains(got, unit.Id) {
		t.Errorf("a resolved thread resurrected an explanation: %v", got)
	}
	if after.Counts.Explanation != before.Counts.Explanation-2 {
		t.Errorf("explanations %d, want %d", after.Counts.Explanation, before.Counts.Explanation-2)
	}
	// A stale summary stays a task until the summary is updated.
	if !slices.Contains(got, "explanation:spend_vs_plan:acme:2026-M10") {
		t.Errorf("stale summary task gone: %v", got)
	}
}

func TestWorkListLockedMonth(t *testing.T) {
	e := seedWorkSeptember(t).testEnv
	admin := e.tokens["t1-admin"]
	cell := map[string]any{"kind": "data_point", "metricKey": "on_time_pct", "subjectId": "prod-1", "period": "2026-M09"}
	th := startThread(t, e, admin, cell, "Can you confirm the count?")
	e.expect(t, 200, admin, "PATCH", threadsPath+"/"+th.Id, map[string]any{"assign": map[string]any{"assigneeId": "u-t1-contributor", "dueDate": "2026-10-30"}}, nil)

	open := getWork(t, e, admin, "period=2026-M09")
	if open.Counts.Data == 0 {
		t.Fatalf("an open month has no data tasks: %v", taskIDs(open))
	}
	e.expect(t, 200, admin, "PUT", "/scorecards/delivery/locks/2026-M09", map[string]string{"reason": "closed"}, nil)
	w := getWork(t, e, admin, "period=2026-M09")
	if w.Lock == nil || w.Counts.Data != 0 || w.Counts.Upload != 0 {
		t.Fatalf("locked month: lock %+v, tasks %v", w.Lock, taskIDs(w))
	}
	if !slices.Contains(taskIDs(w), "thread:"+th.Id) {
		t.Errorf("the open thread task was dropped: %v", taskIDs(w))
	}
	if !slices.Contains(taskIDs(w), "close:publish:2026-M09") || slices.Contains(taskIDs(w), "close:lock:2026-M09") {
		t.Errorf("locked month close tasks: %v", taskIDs(w))
	}
	// Unlocking brings the data tasks back.
	e.expect(t, 204, admin, "DELETE", "/scorecards/delivery/locks/2026-M09", nil, nil)
	if n := getWork(t, e, admin, "period=2026-M09").Counts.Data; n != open.Counts.Data {
		t.Errorf("after unlocking: %d data tasks, want %d", n, open.Counts.Data)
	}
}

func TestWorkListLockedMonthUploads(t *testing.T) {
	e := newDemoEnv(t)
	admin := e.tokens["admin"]
	body := `{"name":"Epics export","recordType":"epic","source":"epic-tracker","file":{"format":"csv","headerRow":1},"fullExport":false,"fields":{}}`
	if err := e.store.PutTemplate(context.Background(), demo.TenantID, store.Template{ID: "epics-export", Name: "Epics export", Profile: "records", Body: []byte(body)}); err != nil {
		t.Fatal(err)
	}
	q := "period=2026-M10&category=upload"
	if n := getWorkAt(t, e, admin, demoWorkPath, q).Counts.Upload; n != 1 {
		t.Fatalf("upload tasks = %d", n)
	}
	e.expect(t, 200, admin, "PUT", "/scorecards/service-fulfillment/locks/2026-M10", nil, nil)
	if w := getWorkAt(t, e, admin, demoWorkPath, q); w.Counts.Upload != 0 || w.Lock == nil {
		t.Errorf("a locked month keeps upload tasks: %v", taskIDs(w))
	}
	// Unwritten exec summaries stay tasks: the publish gate still waits for them.
	if n := getWorkAt(t, e, admin, demoWorkPath, "period=2026-M10&category=explanation").Counts.Explanation; n == 0 {
		t.Error("explanation tasks sunset with the lock")
	}
}
