package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/periodlock"
	"opsvision/internal/store"
	"opsvision/internal/store/memstore"
)

type revisionJSON struct {
	Via      string   `json:"via"`
	ImportID string   `json:"importId"`
	Periods  []string `json:"periods"`
	Keys     []string `json:"keys"`
}

func revisions(t *testing.T, e *testEnv, sc string) []revisionJSON {
	t.Helper()
	all, err := e.store.ListAudit(context.Background(), "t1", time.Time{}, time.Now().Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var out []revisionJSON
	for _, a := range all {
		if a.Action != "period.revise" {
			continue
		}
		if a.TargetType != "scorecard" || a.TargetID != sc {
			t.Errorf("period.revise target = %s %s, want scorecard %s", a.TargetType, a.TargetID, sc)
		}
		var r revisionJSON
		if err := json.Unmarshal(a.After, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func wantOneRevision(t *testing.T, e *testEnv, sc, via string, periods ...string) revisionJSON {
	t.Helper()
	rs := revisions(t, e, sc)
	if len(rs) != 1 || rs[0].Via != via || !slices.Equal(rs[0].Periods, periods) {
		t.Fatalf("period.revise entries = %+v, want one via %s naming %v", rs, via, periods)
	}
	return rs[0]
}

func wantLocked(t *testing.T, got apiErrorBody, months ...string) {
	t.Helper()
	if !slices.Equal(got.Error.LockedPeriods, months) {
		t.Errorf("lockedPeriods = %v, want %v", got.Error.LockedPeriods, months)
	}
	for _, m := range months {
		if !strings.Contains(got.Error.Message, m) {
			t.Errorf("message %q does not name %s", got.Error.Message, m)
		}
	}
}

func wantDetailPaths(t *testing.T, got apiErrorBody, paths ...string) {
	t.Helper()
	var have []string
	for _, d := range got.Error.Details {
		have = append(have, d.Path)
	}
	if !slices.Equal(have, paths) {
		t.Errorf("details = %+v, want paths %v", got.Error.Details, paths)
	}
}

const batchPath = "/scorecards/ops/data:batch"

func lockedOps(t *testing.T) *testEnv {
	t.Helper()
	e := newTestEnv(t)
	seedEntry(t, e)
	lockMonth(t, e, "ops", "2026-M10")
	return e
}

func contributorOctoberFile(t *testing.T, e *testEnv) []byte {
	t.Helper()
	wb, _, _ := e.template(t, e.tokens["t1-contributor"], "on_time_pct", 2026)
	return edit(t, wb, map[string]any{findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0})
}

type entryLockJSON struct {
	ScorecardID string `json:"scorecardId"`
	Period      string `json:"period"`
}

type entryGridJSON struct {
	Rows []entryRowJSON  `json:"rows"`
	Lock json.RawMessage `json:"lock"`
}

func entryGet(t *testing.T, e *testEnv, token, month string) entryGridJSON {
	t.Helper()
	var g entryGridJSON
	e.expect(t, 200, e.tokens[token], "GET", "/scorecards/ops/entry?period="+month, nil, &g)
	return g
}

func (g entryGridJSON) editableRows() int {
	n := 0
	for _, r := range g.Rows {
		if r.CanEdit {
			n++
		}
	}
	return n
}

// wantLockObject checks that lock is present as an object or as null, as
// wantLock says, and returns the object.
func (g entryGridJSON) wantLockObject(t *testing.T, what string, wantLock bool) *entryLockJSON {
	t.Helper()
	var lock *entryLockJSON
	if err := json.Unmarshal(g.Lock, &lock); err != nil || g.Lock == nil {
		t.Fatalf("%s: lock = %s, want an object or null (%v)", what, g.Lock, err)
	}
	if (lock != nil) != wantLock {
		t.Fatalf("%s: lock = %s, want locked %v", what, g.Lock, wantLock)
	}
	return lock
}

// lockAfterListing locks the month right after the next ListPeriodLocks
// returns, so a handler that reads the locks twice sees two different states.
type lockAfterListing struct {
	store.Store
	month period.Period
	armed *bool
}

func (l lockAfterListing) ListPeriodLocks(ctx context.Context, tenantID, scorecardID string) ([]domain.PeriodLock, error) {
	locks, err := l.Store.ListPeriodLocks(ctx, tenantID, scorecardID)
	if err != nil || !*l.armed {
		return locks, err
	}
	*l.armed = false
	_, _, err = l.Store.PutPeriodLock(ctx, tenantID, domain.PeriodLock{ScorecardID: scorecardID, Period: l.month, LockedBy: "u-t1-admin", LockedAt: testNow})
	return locks, err
}

var lockCases = []struct {
	name string
	run  func(t *testing.T)
}{
	{"batch/contributor/month row", func(t *testing.T) {
		e := lockedOps(t)
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
		wantLocked(t, got, "2026-M10")
		wantDetailPaths(t, got, "writes[0]")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
	}},

	{"batch/contributor/quarter ending in a locked month", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		lockMonth(t, e, "ops", "2026-M12")
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(wr("reviews", "prod-1", "2026-Q4", 3, 0)))
		wantLocked(t, got, "2026-M12")
		e.wantNotStored(t, "reviews", "prod-1", "2026-Q4")
	}},

	{"batch/contributor/quarter with only an earlier month locked", func(t *testing.T) {
		e := lockedOps(t)
		e.expect(t, 200, e.tokens["t1-contributor"], "POST", batchPath, batchBody(wr("reviews", "prod-1", "2026-Q4", 3, 0)), nil)
		e.wantStored(t, "reviews", "prod-1", "2026-Q4", 3, domain.SourceGrid)
	}},

	{"batch/contributor/open row and locked row", func(t *testing.T) {
		e := lockedOps(t)
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(
			wr("on_time", "prod-1", "2026-M11", 4, 0), wr("on_time", "prod-1", "2026-M10", 5, 0),
		))
		wantLocked(t, got, "2026-M10")
		wantDetailPaths(t, got, "writes[1]")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M11")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
	}},

	{"batch/contributor/out-of-scope row in a locked month", func(t *testing.T) {
		e := lockedOps(t)
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(
			wr("on_time", "prod-3", "2026-M10", 5, 0), wr("on_time", "prod-3", "2026-M11", 5, 0),
		))
		wantLocked(t, got, "2026-M10")
		wantDetailPaths(t, got, "writes[0]")
		e.wantNotStored(t, "on_time", "prod-3", "2026-M11")
	}},

	{"batch/contributor/clear in a locked month", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		e.save(t, wr("on_time", "prod-1", "2026-M10", 5, 0))
		lockMonth(t, e, "ops", "2026-M10")
		clear := map[string]any{"measureKey": "on_time", "subjectId": "prod-1", "period": "2026-M10", "clear": true, "expectedRevision": 1}
		e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(clear))
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 5, domain.SourceGrid)
	}},

	{"batch/precedence/viewer and validation before the lock", func(t *testing.T) {
		e := lockedOps(t)
		e.expectError(t, 403, "forbidden", e.tokens["t1-viewer"], "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
		e.expectError(t, 400, "invalid", e.tokens["t1-contributor"], "POST", batchPath, batchBody(
			wr("on_time", "prod-1", "2026-M10", 5, 0), wr("nope", "prod-1", "2026-M11", 5, 0),
		))
	}},

	{"preview/contributor", func(t *testing.T) {
		e := lockedOps(t)
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", "/scorecards/ops/preview", batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
		wantLocked(t, got, "2026-M10")
	}},

	{"batch/contributor PAT", func(t *testing.T) {
		e := lockedOps(t)
		tok := e.createToken(t, e.tokens["t1-contributor"], "Script")
		got := e.expectError(t, 409, "period_locked", tok.Token, "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
		wantLocked(t, got, "2026-M10")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
	}},

	{"batch/contributor MCP", func(t *testing.T) {
		e := lockedOps(t)
		out := mcpToolCall(t, e, e.tokens["t1-contributor"], "batch_save_data", map[string]any{
			"sc": "ops", "body": batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)),
		})
		if !out.IsError || !strings.Contains(out.Text, "period_locked") || !strings.Contains(out.Text, "2026-M10") {
			t.Errorf("MCP batch_save_data = %+v, want a period_locked error naming 2026-M10", out)
		}
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
	}},

	{"batch/admin/month row", func(t *testing.T) {
		e := lockedOps(t)
		e.expect(t, 200, e.tokens["t1-admin"], "POST", batchPath, batchBody(
			wr("on_time", "prod-1", "2026-M10", 5, 0), wr("on_time", "prod-1", "2026-M11", 6, 0),
		), nil)
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 5, domain.SourceGrid)
		r := wantOneRevision(t, e, "ops", "data.batch", "2026-M10")
		if !slices.Equal(r.Keys, []string{"on_time/prod-1/2026-M10"}) {
			t.Errorf("revision keys = %v, want only the locked month's write", r.Keys)
		}
	}},

	{"batch/admin/open month only", func(t *testing.T) {
		e := lockedOps(t)
		e.save(t, wr("on_time", "prod-1", "2026-M11", 6, 0))
		if rs := revisions(t, e, "ops"); len(rs) != 0 {
			t.Errorf("period.revise entries = %+v, want none for an open month", rs)
		}
	}},

	{"batch/contributor/after unlock", func(t *testing.T) {
		e := lockedOps(t)
		contributor := e.tokens["t1-contributor"]
		e.expectError(t, 409, "period_locked", contributor, "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
		unlockMonth(t, e, "ops", "2026-M10")
		e.expect(t, 200, contributor, "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)), nil)
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 5, domain.SourceGrid)
	}},

	{"entry/contributor rows are read only", func(t *testing.T) {
		e := lockedOps(t)
		for token, want := range map[string]bool{"t1-contributor": false, "t1-admin": true} {
			var g struct {
				Rows []entryRowJSON `json:"rows"`
			}
			e.expect(t, 200, e.tokens[token], "GET", "/scorecards/ops/entry?period=2026-M10", nil, &g)
			if len(g.Rows) == 0 {
				t.Fatalf("%s: no entry rows", token)
			}
			for _, r := range g.Rows {
				if r.CanEdit != want {
					t.Errorf("%s: row %s/%s canEdit = %v, want %v", token, r.MeasureKey, r.SubjectID, r.CanEdit, want)
				}
			}
		}
	}},

	{"entry/lock and canEdit come from one read", func(t *testing.T) {
		e := lockedOps(t)
		for _, token := range []string{"t1-contributor", "t1-admin"} {
			for _, c := range []struct {
				month    string
				wantLock bool
			}{{"2026-M10", true}, {"2026-M11", false}} {
				g := entryGet(t, e, token, c.month)
				if len(g.Rows) == 0 {
					t.Fatalf("%s %s: no entry rows", token, c.month)
				}
				lock := g.wantLockObject(t, token+" "+c.month, c.wantLock)
				if lock != nil && (lock.ScorecardID != "ops" || lock.Period != c.month) {
					t.Errorf("%s %s: lock = %s, want ops %s", token, c.month, g.Lock, c.month)
				}
				editable := g.editableRows()
				switch {
				case token == "t1-admin" && editable != len(g.Rows):
					t.Errorf("%s %s: %d of %d rows editable, want all", token, c.month, editable, len(g.Rows))
				case token == "t1-contributor" && c.wantLock && editable != 0:
					t.Errorf("%s %s: %d rows editable in a locked month, want none", token, c.month, editable)
				case token == "t1-contributor" && !c.wantLock && editable == 0:
					t.Errorf("%s %s: no row editable in an open month", token, c.month)
				}
			}
		}
	}},

	{"entry/lock and canEdit agree when the month locks between two reads", func(t *testing.T) {
		oct := period.Period{Grain: period.Month, FY: 2026, Index: 10}
		armed := new(bool)
		e := newTestEnvWith(t, func(st store.Store) store.Store { return lockAfterListing{Store: st, month: oct, armed: armed} })
		seedEntry(t, e)
		for i, wantLock := range []bool{false, true} {
			*armed = i == 0
			g := entryGet(t, e, "t1-contributor", "2026-M10")
			g.wantLockObject(t, "read "+strconv.Itoa(i+1), wantLock)
			if editable := g.editableRows(); (editable == 0) != wantLock {
				t.Errorf("read %d: lock = %s but %d rows are editable", i+1, g.Lock, editable)
			}
		}
	}},

	{"entry/locked month with no version in force still reports its lock", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		lockMonth(t, e, "ops", "2024-M12")
		for _, token := range []string{"t1-contributor", "t1-admin"} {
			g := entryGet(t, e, token, "2024-M12")
			if len(g.Rows) != 0 {
				t.Errorf("%s: %d rows before the first version, want none", token, len(g.Rows))
			}
			g.wantLockObject(t, token, true)
		}
	}},

	{"entry template/contributor leaves out the locked month", func(t *testing.T) {
		e := lockedOps(t)
		wb, _, _ := e.template(t, e.tokens["t1-contributor"], "on_time_pct", 2026)
		labels := map[string]bool{}
		for _, c := range wb.Sheets[0].Cells {
			labels[c.Text] = true
		}
		if labels["Oct 2026"] || !labels["Nov 2026"] {
			t.Errorf("contributor template has Oct 2026 = %v and Nov 2026 = %v, want only Nov", labels["Oct 2026"], labels["Nov 2026"])
		}
	}},

	{"entry import/contributor/locked after the preview", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		contributor := e.tokens["t1-contributor"]
		pv := e.preview(t, contributor, e.upload(t, contributor, contributorOctoberFile(t, e)), "2026-M10")
		if pv.Counts.Changes != 1 {
			t.Fatalf("preview counts = %s, want one change", pv.counts())
		}
		lockMonth(t, e, "ops", "2026-M10")
		applyPath := "/scorecards/ops/entry/imports/" + pv.ImportID + "/apply"
		got := e.expectError(t, 409, "period_locked", contributor, "POST", applyPath, map[string]string{"planId": pv.PlanID})
		wantLocked(t, got, "2026-M10")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
		if n := len(importApplyAudits(t, e)); n != 0 {
			t.Errorf("import.apply audits = %d, want 0", n)
		}

		unlockMonth(t, e, "ops", "2026-M10")
		if n := e.apply(t, contributor, pv); n != 1 {
			t.Errorf("written after unlock = %d, want 1", n)
		}
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 8, domain.SourceImport)
	}},

	{"entry import/contributor/preview of a locked month", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		contributor := e.tokens["t1-contributor"]
		file := contributorOctoberFile(t, e)
		lockMonth(t, e, "ops", "2026-M10")
		pv := e.preview(t, contributor, e.upload(t, contributor, file), "2026-M10")
		if pv.Counts.Changes != 0 || pv.Counts.Skipped != 1 {
			t.Fatalf("preview counts = %s, want the one cell skipped", pv.counts())
		}
		wantEntries(t, "skipped", pv.Skipped, "on_time/prod-1/2026-M10 locked->8")
	}},

	{"entry import/admin/apply", func(t *testing.T) {
		e := lockedOps(t)
		admin := e.tokens["t1-admin"]
		wb, _, _ := e.template(t, admin, "on_time_pct", 2026)
		id := e.upload(t, admin, edit(t, wb, map[string]any{findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0}))
		pv := e.preview(t, admin, id, "2026-M10")
		if n := e.apply(t, admin, pv); n != 1 {
			t.Fatalf("written = %d, want 1", n)
		}
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 8, domain.SourceImport)
		r := wantOneRevision(t, e, "ops", "import.apply", "2026-M10")
		if r.ImportID != id || !slices.Equal(r.Keys, []string{"on_time/prod-1/2026-M10"}) {
			t.Errorf("revision = %+v, want import %s and its one key", r, id)
		}
	}},

	{"workbook import/admin", func(t *testing.T) {
		e := newTestEnv(t)
		seedLegacy(t, e)
		admin := e.tokens["t1-admin"]
		e.putTemplate(t, admin, sampleTemplate(t, "legacy-1"))
		up := e.createImport(t, readSample(t))
		e.parse(t, up.ImportID, "legacy-1")
		lockMonth(t, e, "sc", "2025-M02")
		e.expect(t, 200, admin, "POST", "/imports/"+up.ImportID+"/apply", nil, nil)
		pts, _, err := e.store.ListData(context.Background(), "t1", "sc", []int{2025})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(pts, func(dp domain.DataPoint) bool {
			return writeKey(dp) == "epics_done/north/2025-M02" && dp.Value != nil && *dp.Value == 50
		}) {
			t.Errorf("the workbook's 2025-M02 value was not stored")
		}
		r := wantOneRevision(t, e, "sc", "import.apply", "2025-M02")
		if r.ImportID != up.ImportID || !slices.Contains(r.Keys, "epics_done/north/2025-M02") || slices.Contains(r.Keys, "epics_done/north/2025-M01") {
			t.Errorf("revision = %+v, want import %s and only 2025-M02 keys", r, up.ImportID)
		}
	}},

	{"workbook import/admin/only an override in a locked month", func(t *testing.T) {
		e := newTestEnv(t)
		seedLegacy(t, e)
		admin := e.tokens["t1-admin"]
		e.putTemplate(t, admin, sampleTemplate(t, "legacy-1"))
		up := e.createImport(t, readSample(t))
		e.parse(t, up.ImportID, "legacy-1")
		key := changeSetKey("t1", up.ImportID)
		rc, _, err := e.objs.Get(context.Background(), key)
		if err != nil {
			t.Fatal(err)
		}
		var stored storedChangeSet
		err = json.NewDecoder(rc).Decode(&stored)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		stored.ChangeSet.Data = nil
		if got := len(stored.ChangeSet.Overrides); got != 1 || overrideTarget(stored.ChangeSet.Overrides[0]) != "epics_on_time/south/2025-M01" {
			t.Fatalf("sample overrides = %+v, want the one on epics_on_time/south/2025-M01", stored.ChangeSet.Overrides)
		}
		body, err := json.Marshal(stored)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.objs.Put(context.Background(), key, "application/json", body); err != nil {
			t.Fatal(err)
		}
		lockMonth(t, e, "sc", "2025-M01")
		e.expect(t, 200, admin, "POST", "/imports/"+up.ImportID+"/apply", nil, nil)
		r := wantOneRevision(t, e, "sc", "import.apply", "2025-M01")
		if r.ImportID != up.ImportID || !slices.Equal(r.Keys, []string{"epics_on_time/south/2025-M01"}) {
			t.Errorf("revision = %+v, want import %s naming the override", r, up.ImportID)
		}
	}},

	{"records import/admin/preview and apply per scorecard", func(t *testing.T) {
		e := newTestEnv(t)
		seedRecords(t, e)
		addQualityScorecard(t, e, "sc2")
		applyDefects(t, e)
		lockMonth(t, e, "sc", "2026-M09")

		id := e.createCSVImport(t, "t1", readDefects(t))
		var pv lockedRecordsPreviewJSON
		e.expect(t, 200, e.tokens["t1-admin"], "POST", "/imports/"+id+"/records-preview", recordsBodyAsOf("2026-10-15"), &pv)
		if !slices.ContainsFunc(pv.Story.LockedWaiting, func(l storyLineJSON) bool { return l.Period == "2026-M09" && l.SubjectID == "checkout" }) {
			t.Errorf("lockedWaiting = %+v, want the September checkout line", pv.Story.LockedWaiting)
		}
		for _, l := range pv.Story.Lines {
			if l.Period == "2026-M09" {
				t.Errorf("story line in the locked month: %+v", l)
			}
		}
		if !slices.ContainsFunc(pv.Story.Lines, func(l storyLineJSON) bool { return l.Period == "2026-M10" }) {
			t.Errorf("story lines = %+v, want the open October lines", pv.Story.Lines)
		}

		e.expect(t, 200, e.tokens["t1-admin"], "POST", "/imports/"+id+"/apply", map[string]any{"planId": pv.PlanID, "answers": defectAnswers()}, nil)
		if v := derivedValue(t, e, "sc", "defect_days", "checkout", "2026-M09"); v != 15 {
			t.Errorf("sc's locked September defect days = %v, want 15 unchanged", v)
		}
		if v := derivedValue(t, e, "sc", "defect_days", "checkout", "2026-M10"); v != 15 {
			t.Errorf("sc's open October defect days = %v, want 15", v)
		}
		if v := derivedValue(t, e, "sc2", "defect_days", "checkout", "2026-M09"); v != 30 {
			t.Errorf("sc2's open September defect days = %v, want 30: only sc locks it", v)
		}
	}},

	{"methodology publish/admin", func(t *testing.T) {
		e := newTestEnv(t)
		seedRecords(t, e)
		applyDefects(t, e)
		applyDefectsAsOf(t, e, "2026-10-15")
		sep := derivedValue(t, e, "sc", "defect_points_sum", "checkout", "2026-M09")
		oct := derivedValue(t, e, "sc", "defect_points_sum", "checkout", "2026-M10")
		lockMonth(t, e, "sc", "2026-M09")

		flat := map[string]float64{"P1": 1, "P2": 1, "P3": 1, "P4": 1, "none": 1}
		v := saveDraft(t, e, newDraft(t, e, "sc", "Flat", ""), defectMethodology(flat))
		e.expect(t, 200, e.tokens["t1-admin"], "POST", "/scorecards/sc/versions/"+v.ID+"/publish", map[string]any{"effectiveFrom": "2026-M09"}, nil)
		if got := derivedValue(t, e, "sc", "defect_points_sum", "checkout", "2026-M09"); got != sep {
			t.Errorf("locked September after publish = %v, want %v unchanged", got, sep)
		}
		if got := derivedValue(t, e, "sc", "defect_points_sum", "checkout", "2026-M10"); got == oct {
			t.Errorf("open October after publish = %v, want it recalculated from %v", got, oct)
		}
	}},

	{"batch/admin/clear derived in a locked month", func(t *testing.T) {
		e := newTestEnv(t)
		seedRecords(t, e)
		applyDefects(t, e)
		admin := e.tokens["t1-admin"]
		typed := map[string]any{"measureKey": "defect_points_sum", "subjectId": "checkout", "period": "2026-M09", "value": 900, "expectedRevision": 1}
		e.expect(t, 200, admin, "POST", "/scorecards/sc/data:batch", batchBody(typed), nil)
		lockMonth(t, e, "sc", "2026-M10")
		applyDefectsAsOf(t, e, "2026-10-15")
		if pts := scorecardPoints(t, e, "sc", "2026-M10"); len(pts) != 0 {
			t.Fatalf("locked October was written by the records apply: %+v", pts)
		}
		lockMonth(t, e, "sc", "2026-M09")
		stale := 999.0
		waiting := store.DataWrite{
			Point:            domain.DataPoint{MeasureKey: "defect_points_sum", SubjectID: "billing", Period: sep2026, Value: &stale, Source: domain.SourceRecords},
			ExpectedRevision: store.Unconditional,
		}
		if _, err := e.store.PutDataPoints(context.Background(), "t1", "sc", []store.DataWrite{waiting}); err != nil {
			t.Fatal(err)
		}

		dp, _ := storedPoint(t, e, "defect_points_sum", "checkout", sep2026)
		clear := map[string]any{"measureKey": "defect_points_sum", "subjectId": "checkout", "period": "2026-M09", "clear": true, "expectedRevision": dp.Revision}
		e.expect(t, 200, admin, "POST", "/scorecards/sc/data:batch", batchBody(clear), nil)
		if dp, ok := storedPoint(t, e, "defect_points_sum", "checkout", sep2026); !ok || dp.Source != domain.SourceRecords || dp.Value == nil {
			t.Errorf("cleared September = %+v, want the value from records restored", dp)
		}
		if got := derivedValue(t, e, "sc", "defect_points_sum", "billing", "2026-M09"); got != stale {
			t.Errorf("the clear recalculated another cell of locked September: billing = %v, want %v left waiting", got, stale)
		}
		if pts := scorecardPoints(t, e, "sc", "2026-M10"); len(pts) != 0 {
			t.Errorf("the clear recalculated locked October too: %+v", pts)
		}
		r := wantOneRevision(t, e, "sc", "data.batch", "2026-M09")
		if !slices.Equal(r.Keys, []string{"defect_points_sum/checkout/2026-M09"}) {
			t.Errorf("revision keys = %v, want the cleared cell", r.Keys)
		}
	}},
	{"override/admin on a locked month", func(t *testing.T) {
		e := lockedOps(t)
		body := map[string]any{"metricKey": "on_time_pct", "subjectId": "prod-1", "period": "2026-M10", "status": "R", "reason": "Restated by finance"}
		e.expect(t, 200, e.tokens["t1-admin"], "PUT", "/scorecards/ops/overrides", body, nil)
		_, ovs, err := e.store.ListData(context.Background(), "t1", "ops", []int{2026})
		if err != nil {
			t.Fatal(err)
		}
		if len(ovs) != 1 || ovs[0].Period.String() != "2026-M10" || ovs[0].Status != "R" {
			t.Errorf("overrides = %+v, want the admin's override on the locked month", ovs)
		}
		r := wantOneRevision(t, e, "ops", "override.put", "2026-M10")
		if !slices.Equal(r.Keys, []string{"on_time_pct/prod-1/2026-M10"}) {
			t.Errorf("revision keys = %v, want the override's cell", r.Keys)
		}
	}},

	{"override/admin delete on a locked month", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		admin := e.tokens["t1-admin"]
		body := map[string]any{"metricKey": "on_time_pct", "subjectId": "prod-1", "period": "2026-M10", "status": "R"}
		e.expect(t, 200, admin, "PUT", "/scorecards/ops/overrides", body, nil)
		lockMonth(t, e, "ops", "2026-M10")
		e.expect(t, 204, admin, "DELETE", "/scorecards/ops/overrides?metricKey=on_time_pct&subjectId=prod-1&period=2026-M10", nil, nil)
		_, ovs, err := e.store.ListData(context.Background(), "t1", "ops", []int{2026})
		if err != nil {
			t.Fatal(err)
		}
		if len(ovs) != 0 {
			t.Errorf("overrides = %+v, want the override removed", ovs)
		}
		r := wantOneRevision(t, e, "ops", "override.delete", "2026-M10")
		if !slices.Equal(r.Keys, []string{"on_time_pct/prod-1/2026-M10"}) {
			t.Errorf("revision keys = %v, want the override's cell", r.Keys)
		}
	}},
}

func TestPeriodLockWritePaths(t *testing.T) {
	for _, c := range lockCases {
		t.Run(c.name, c.run)
	}
}

type storyLineJSON struct {
	Period    string `json:"period"`
	MetricKey string `json:"metricKey"`
	SubjectID string `json:"subjectId"`
}

type lockedRecordsPreviewJSON struct {
	PlanID string `json:"planId"`
	Story  struct {
		Lines         []storyLineJSON `json:"lines"`
		LockedWaiting []storyLineJSON `json:"lockedWaiting"`
	} `json:"story"`
}

func recordsBodyAsOf(asOf string) map[string]any {
	b := previewBody(defectAnswers())
	b["asOf"] = asOf
	return b
}

func applyDefectsAsOf(t *testing.T, e *testEnv, asOf string) {
	t.Helper()
	id := e.createCSVImport(t, "t1", readDefects(t))
	plan := previewPlan(t, e, id, recordsBodyAsOf(asOf))
	e.expect(t, 200, e.tokens["t1-admin"], "POST", "/imports/"+id+"/apply", map[string]any{"planId": plan, "answers": defectAnswers()}, nil)
}

func addQualityScorecard(t *testing.T, e *testEnv, id string) {
	t.Helper()
	ctx := context.Background()
	pub := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := e.store.PutScorecard(ctx, "t1", domain.Scorecard{ID: id, Name: "Quality two"}); err != nil {
		t.Fatal(err)
	}
	if err := e.store.PutVersion(ctx, "t1", domain.MethodologyVersion{
		ID: "v1", ScorecardID: id, Name: "2026", Status: domain.VersionPublished, PublishedAt: &pub,
		EffectiveFrom: sep2026, Content: defectMethodology(defectWeights),
	}, 0); err != nil {
		t.Fatal(err)
	}
}

func scorecardPoints(t *testing.T, e *testEnv, sc, per string) []domain.DataPoint {
	t.Helper()
	p, err := period.Parse(per)
	if err != nil {
		t.Fatal(err)
	}
	pts, _, err := e.store.ListData(context.Background(), "t1", sc, []int{p.FY})
	if err != nil {
		t.Fatal(err)
	}
	var out []domain.DataPoint
	for _, dp := range pts {
		if dp.Period == p {
			out = append(out, dp)
		}
	}
	return out
}

func derivedValue(t *testing.T, e *testEnv, sc, measure, subject, per string) float64 {
	t.Helper()
	for _, dp := range scorecardPoints(t, e, sc, per) {
		if dp.MeasureKey == measure && dp.SubjectID == subject && dp.Value != nil {
			return *dp.Value
		}
	}
	t.Fatalf("no %s/%s/%s on %s", measure, subject, per, sc)
	return 0
}

type lockOutcome int

const (
	refused lockOutcome = iota + 1
	revised
	lockedUntouched
)

func (o lockOutcome) String() string {
	return map[lockOutcome]string{refused: "was refused with 409 period_locked", revised: "succeeded with a period.revise entry", lockedUntouched: "succeeded leaving locked months unchanged"}[o]
}

func (o lockOutcome) met(c opCall) bool {
	ok := c.status >= 200 && c.status < 300
	switch o {
	case refused:
		return c.status == http.StatusConflict && c.code == codePeriodLocked
	case revised:
		return ok && c.revised
	case lockedUntouched:
		return ok && c.lockedUntouched
	}
	return false
}

type lockDecision struct {
	lockCase string
	want     lockOutcome
	reason   string
}

var lockCoverage = map[string]lockDecision{
	"batchSaveData":        {lockCase: "batch/contributor/month row", want: refused},
	"previewData":          {lockCase: "preview/contributor", want: refused},
	"previewEntryImport":   {lockCase: "entry import/contributor/preview of a locked month", want: lockedUntouched},
	"applyEntryImport":     {lockCase: "entry import/contributor/locked after the preview", want: refused},
	"applyImport":          {lockCase: "workbook import/admin", want: revised},
	"previewRecordsImport": {lockCase: "records import/admin/preview and apply per scorecard", want: lockedUntouched},
	"publishVersion":       {lockCase: "methodology publish/admin", want: lockedUntouched},
	"putOverride":          {lockCase: "override/admin on a locked month", want: revised},
	"deleteOverride":       {lockCase: "override/admin delete on a locked month", want: revised},

	"lockPeriod":                  {reason: "writes the lock itself"},
	"unlockPeriod":                {reason: "writes the lock itself"},
	"publishReport":               {reason: "freezes a report snapshot; writes no data points"},
	"putReportSummary":            {reason: "report text, not data"},
	"draftReportSummary":          {reason: "a private draft, not data"},
	"putMetricSummary":            {reason: "exec summary text, not data"},
	"deleteMetricSummary":         {reason: "exec summary text, not data"},
	"draftMetricSummary":          {reason: "a private draft, not data"},
	"createVersion":               {reason: "a draft methodology; publishing it is the write"},
	"putVersion":                  {reason: "a draft methodology; publishing it is the write"},
	"validateVersion":             {reason: "writes nothing"},
	"createEntryImport":           {reason: "creates an upload; previewing and applying it are covered"},
	"createWorkbookExport":        {reason: "builds a file from the request body; reads and writes nothing stored"},
	"createImportUpload":          {reason: "creates an upload; applying it is covered"},
	"parseImport":                 {reason: "stores a parsed change set; applying it is covered"},
	"inspectImport":               {reason: "reads the upload"},
	"sampleRecords":               {reason: "reads records"},
	"putRecordType":               {reason: "record type settings, not data"},
	"replaceImportTemplates":      {reason: "import templates, not data"},
	"putImportTemplate":           {reason: "import templates, not data"},
	"createScorecard":             {reason: "a new scorecard has no data"},
	"putCloseConfig":              {reason: "close owners and due rules, not data"},
	"assignCloseOwners":           {reason: "close owners and due rules, not data"},
	"putDefaultLayout":            {reason: "layout, not data"},
	"putMyLayout":                 {reason: "layout, not data"},
	"putMyPreferences":            {reason: "preferences, not data"},
	"createMyToken":               {reason: "access tokens, not data"},
	"deleteMyToken":               {reason: "access tokens, not data"},
	"putMyAssistantCredential":    {reason: "assistant settings, not data"},
	"deleteMyAssistantCredential": {reason: "assistant settings, not data"},
	"putAssistantSettings":        {reason: "assistant settings, not data"},
	"putSlackWebhook":             {reason: "notification settings, not data"},
	"deleteSlackWebhook":          {reason: "notification settings, not data"},
	"testSlackWebhook":            {reason: "posts a test message; writes no data"},
	"createCommentThread":         {reason: "comments, not data; a locked month stays open for discussion"},
	"addComment":                  {reason: "comments, not data; a locked month stays open for discussion"},
	"updateCommentThread":         {reason: "comments, not data; a locked month stays open for discussion"},
	"createAssistantThread":       {reason: "assistant threads, not data"},
	"deleteAssistantThread":       {reason: "assistant threads, not data"},
	"postAssistantMessage":        {reason: "the assistant channel cannot write data"},
	"createOperatorTenant":        {reason: "a new tenant has no data"},
	"inviteMember":                {reason: "membership, not data"},
	"updateMember":                {reason: "membership, not data"},
	"putOrgLevels":                {reason: "org structure, not data"},
	"createOrgUnit":               {reason: "org structure, not data"},
	"updateOrgUnit":               {reason: "org structure, not data"},
	"createOrgMove":               {reason: "org structure, not data"},
	"createItemKind":              {reason: "tracked items, not data"},
	"createItem":                  {reason: "tracked items, not data"},
	"updateItem":                  {reason: "tracked items, not data"},
}

func TestEveryWriteOperationHasALockDecision(t *testing.T) {
	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*testing.T){}
	for _, c := range lockCases {
		cases[c.name] = c.run
	}
	seen := map[string]bool{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if method == http.MethodGet {
				continue
			}
			id := operationID(op.OperationID)
			seen[id] = true
			d, ok := lockCoverage[id]
			switch {
			case !ok:
				t.Errorf("%s %s (%s) has no lock decision in lockCoverage", method, path, id)
			case d.lockCase != "" && (cases[d.lockCase] == nil || d.want == 0 || d.reason != ""):
				t.Errorf("%s: lock case %q needs to be in lockCases, with an outcome and no reason", id, d.lockCase)
			case d.lockCase == "" && (d.reason == "" || d.want != 0):
				t.Errorf("%s: a lock decision without a lock case needs a reason and no outcome", id)
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(lockCoverage)) {
		d := lockCoverage[id]
		if !seen[id] {
			t.Errorf("lockCoverage lists %s, which is not a write operation of the API", id)
		}
		run := cases[d.lockCase]
		if run == nil {
			continue
		}
		rec := &opRecorder{}
		t.Run(id, func(t *testing.T) {
			opRecorders.Store(t, rec)
			t.Cleanup(func() { opRecorders.Delete(t) })
			run(t)
		})
		calls := rec.calls
		if !slices.ContainsFunc(calls, func(c opCall) bool { return c.op == id && c.locked && d.want.met(c) }) {
			t.Errorf("%s: lock case %q sent no %s request against a locked month that %s; it sent %+v", id, d.lockCase, id, d.want, calls)
		}
	}
}

// The embedded spec capitalizes operation IDs.
func operationID(specID string) string {
	return strings.ToLower(specID[:1]) + specID[1:]
}

type opCall struct {
	op              string
	status          int
	code            string
	locked          bool // a month of the tenant was locked before the request was sent
	revised         bool
	lockedUntouched bool
}

type opRecorder struct {
	mu    sync.Mutex
	calls []opCall
}

var opRecorders sync.Map // *testing.T -> *opRecorder

func recorderFor(t *testing.T) (*opRecorder, bool) {
	rec, ok := opRecorders.Load(t)
	if !ok {
		return nil, false
	}
	return rec.(*opRecorder), true
}

func (r *opRecorder) wrap(t *testing.T, next http.Handler, st *memstore.Store) http.Handler {
	routes := specRoutes(t)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		op, ok := routes.match(req.Method, strings.TrimPrefix(req.URL.Path, "/v1"))
		if !ok {
			next.ServeHTTP(w, req)
			return
		}
		before := lockedStateOf(t, st)
		cw := &capturingWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(cw, req)
		after := lockedStateOf(t, st)
		var body apiErrorBody
		_ = json.Unmarshal(cw.body.Bytes(), &body)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.calls = append(r.calls, opCall{
			op:              op,
			status:          cw.status,
			code:            body.Error.Code,
			locked:          before.locked,
			revised:         after.revisions > before.revisions,
			lockedUntouched: maps.Equal(before.points, after.points),
		})
	})
}

type capturingWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *capturingWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *capturingWriter) Write(b []byte) (int, error) {
	w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

type route struct {
	method string
	re     *regexp.Regexp
	op     string
	fixed  int
}

type routeTable []route

func specRoutes(t *testing.T) routeTable {
	t.Helper()
	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	param := regexp.MustCompile(`\{[^}]+\}`)
	var out routeTable
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			literals := param.Split(path, -1)
			quoted := make([]string, len(literals))
			for i, l := range literals {
				quoted[i] = regexp.QuoteMeta(l)
			}
			out = append(out, route{
				method: method,
				re:     regexp.MustCompile("^" + strings.Join(quoted, "[^/]+") + "$"),
				op:     operationID(op.OperationID),
				fixed:  len(strings.Join(literals, "")),
			})
		}
	}
	return out
}

func (rt routeTable) match(method, path string) (string, bool) {
	best := -1
	for i, r := range rt {
		if r.method == method && r.re.MatchString(path) && (best < 0 || r.fixed > rt[best].fixed) {
			best = i
		}
	}
	if best < 0 {
		return "", false
	}
	return rt[best].op, true
}

type lockedState struct {
	locked    bool
	revisions int
	points    map[string]int
}

func lockedStateOf(t *testing.T, st *memstore.Store) lockedState {
	t.Helper()
	ctx := context.Background()
	out := lockedState{points: map[string]int{}}
	scs, err := st.ListScorecards(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range scs {
		locks, err := st.ListPeriodLocks(ctx, "t1", sc.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(locks) == 0 {
			continue
		}
		out.locked = true
		var years []int
		for _, l := range locks {
			years = append(years, l.Period.FY)
		}
		pts, _, err := st.ListData(ctx, "t1", sc.ID, years)
		if err != nil {
			t.Fatal(err)
		}
		set := periodlock.New(locks)
		for _, dp := range pts {
			if _, ok := set.Covering(dp.Period); ok {
				out.points[sc.ID+"/"+writeKey(dp)] = dp.Revision
			}
		}
	}
	all, err := st.ListAudit(ctx, "t1", time.Time{}, time.Now().Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range all {
		if a.Action == "period.revise" {
			out.revisions++
		}
	}
	return out
}
