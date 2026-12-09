package httpapi

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"opsvision/internal/changeset"
	"opsvision/internal/domain"
	"opsvision/internal/entryimport"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

type periodLockJSON struct {
	ScorecardID string `json:"scorecardId"`
	Period      string `json:"period"`
	LockedBy    string `json:"lockedBy"`
	LockedAt    string `json:"lockedAt"`
	Reason      string `json:"reason"`
}

type periodLockListJSON struct {
	Locks []periodLockJSON `json:"locks"`
}

func lockMonth(t *testing.T, e *testEnv, sc, month string) {
	t.Helper()
	e.expect(t, 200, e.tokens["t1-admin"], "PUT", "/scorecards/"+sc+"/locks/"+month, nil, nil)
}

func unlockMonth(t *testing.T, e *testEnv, sc, month string) {
	t.Helper()
	e.expect(t, 204, e.tokens["t1-admin"], "DELETE", "/scorecards/"+sc+"/locks/"+month, nil, nil)
}

func auditPayloads(t *testing.T, e *testEnv, action string) []json.RawMessage {
	t.Helper()
	var out []json.RawMessage
	for _, a := range e.audits(t, "t1") {
		if a.Action == action {
			if a.After != nil {
				out = append(out, a.After)
			} else {
				out = append(out, a.Before)
			}
		}
	}
	return out
}

func TestPeriodLockLifecycle(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	admin := e.tokens["t1-admin"]

	var none periodLockListJSON
	e.expect(t, 200, e.tokens["t1-viewer"], "GET", "/scorecards/delivery/locks", nil, &none)
	if none.Locks == nil || len(none.Locks) != 0 {
		t.Fatalf("locks before any lock = %+v, want an empty list", none)
	}

	var first periodLockJSON
	e.expect(t, 200, admin, "PUT", "/scorecards/delivery/locks/2026-M10", map[string]any{"reason": "  Board pack sent "}, &first)
	want := periodLockJSON{ScorecardID: "delivery", Period: "2026-M10", LockedBy: "u-t1-admin", LockedAt: "2026-10-15T12:00:00Z", Reason: "Board pack sent"}
	if first != want {
		t.Fatalf("lock = %+v, want %+v", first, want)
	}
	var again periodLockJSON
	e.expect(t, 200, admin, "PUT", "/scorecards/delivery/locks/2026-M10", map[string]any{"reason": "another"}, &again)
	if again != want {
		t.Errorf("second lock = %+v, want the first lock unchanged %+v", again, want)
	}
	e.expect(t, 200, admin, "PUT", "/scorecards/delivery/locks/2026-M08", nil, nil)
	if got := len(auditPayloads(t, e, "period.lock")); got != 2 {
		t.Errorf("period.lock audit entries = %d, want 2 (one per new lock)", got)
	}

	for _, role := range []string{"t1-admin", "t1-contributor", "t1-viewer"} {
		var list periodLockListJSON
		e.expect(t, 200, e.tokens[role], "GET", "/scorecards/delivery/locks", nil, &list)
		var months []string
		for _, l := range list.Locks {
			months = append(months, l.Period)
		}
		if !slices.Equal(months, []string{"2026-M08", "2026-M10"}) {
			t.Errorf("%s: listed months = %v, want [2026-M08 2026-M10]", role, months)
		}
	}

	e.expect(t, 204, admin, "DELETE", "/scorecards/delivery/locks/2026-M10", nil, nil)
	e.expect(t, 204, admin, "DELETE", "/scorecards/delivery/locks/2026-M10", nil, nil)
	e.expect(t, 204, admin, "DELETE", "/scorecards/delivery/locks/2026-M11", nil, nil)
	unlocks := auditPayloads(t, e, "period.unlock")
	if len(unlocks) != 1 {
		t.Fatalf("period.unlock audit entries = %d, want 1 (only the real unlock)", len(unlocks))
	}
	var removed periodLockJSON
	if err := json.Unmarshal(unlocks[0], &removed); err != nil || removed != want {
		t.Errorf("period.unlock before = %s, want the removed lock", unlocks[0])
	}
	var list periodLockListJSON
	e.expect(t, 200, admin, "GET", "/scorecards/delivery/locks", nil, &list)
	if len(list.Locks) != 1 || list.Locks[0].Period != "2026-M08" {
		t.Errorf("locks after unlock = %+v, want only 2026-M08", list.Locks)
	}
}

func TestPeriodLockAccess(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	lockMonth(t, e, "delivery", "2026-M10")

	other := e.tokens["t2-admin"]
	e.expectError(t, 404, "not_found", other, "GET", "/scorecards/delivery/locks", nil)
	e.expectError(t, 404, "not_found", other, "PUT", "/scorecards/delivery/locks/2026-M11", nil)
	e.expectError(t, 404, "not_found", other, "DELETE", "/scorecards/delivery/locks/2026-M10", nil)
	e.expectError(t, 404, "not_found", e.tokens["t1-admin"], "PUT", "/scorecards/nope/locks/2026-M10", nil)

	for _, role := range []string{"t1-contributor", "t1-viewer"} {
		e.expectError(t, 403, "forbidden", e.tokens[role], "PUT", "/scorecards/delivery/locks/2026-M11", nil)
		e.expectError(t, 403, "forbidden", e.tokens[role], "DELETE", "/scorecards/delivery/locks/2026-M10", nil)
	}

	admin := e.tokens["t1-admin"]
	for _, p := range []string{"2026-Q4", "2026-FY", "2026-10"} {
		e.expectError(t, 400, "invalid", admin, "PUT", "/scorecards/delivery/locks/"+p, nil)
		e.expectError(t, 400, "invalid", admin, "DELETE", "/scorecards/delivery/locks/"+p, nil)
	}
	long := make([]rune, 281)
	for i := range long {
		long[i] = 'x'
	}
	e.expectError(t, 400, "invalid", admin, "PUT", "/scorecards/delivery/locks/2026-M11", map[string]any{"reason": string(long)})

	var list periodLockListJSON
	e.expect(t, 200, admin, "GET", "/scorecards/delivery/locks", nil, &list)
	if len(list.Locks) != 1 || list.Locks[0].Period != "2026-M10" {
		t.Errorf("locks = %+v, want only 2026-M10: no refused call may change them", list.Locks)
	}
	if got := len(auditPayloads(t, e, "period.lock")) + len(auditPayloads(t, e, "period.unlock")); got != 1 {
		t.Errorf("lock audit entries = %d, want 1", got)
	}
}

func TestSkipReasonsCoverDenials(t *testing.T) {
	for _, d := range entryimport.Denials() {
		if _, ok := skipReasons[d]; !ok {
			t.Errorf("denial %d has no skip reason on the wire", d)
		}
	}
}

func TestPublishReportUnlocked(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	saveSplit(t, e)
	admin := e.tokens["t1-admin"]
	writeMissingSummaries(t, e, admin, "delivery", "2026-M10")
	publish := func() bool {
		t.Helper()
		var out struct {
			Unlocked bool `json:"unlocked"`
		}
		e.expect(t, 200, admin, "POST", "/scorecards/delivery/reports/2026-M10/publish", map[string]any{}, &out)
		return out.Unlocked
	}
	if !publish() {
		t.Error("unlocked = false before the month is locked")
	}
	lockMonth(t, e, "delivery", "2026-M10")
	if publish() {
		t.Error("unlocked = true for a locked month")
	}
}

func TestReportRevisedAfterAdminEditOfLockedMonth(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	saveSplit(t, e)
	admin, contributor, viewer := e.tokens["t1-admin"], e.tokens["t1-contributor"], e.tokens["t1-viewer"]
	writeMissingSummaries(t, e, admin, "delivery", "2026-M10")
	e.expect(t, 200, admin, "POST", "/scorecards/delivery/reports/2026-M10/publish", map[string]any{}, nil)
	lockMonth(t, e, "delivery", "2026-M10")

	e.expectError(t, 409, "period_locked", contributor, "POST", "/scorecards/delivery/data:batch", batchBody(wr("on_time", "prod-1", "2026-M10", 220, 1)))
	var doc map[string]any
	e.expect(t, 200, viewer, "GET", "/scorecards/delivery/reports/2026-M10", nil, &doc)
	if doc["dataRevised"] != false {
		t.Fatalf("dataRevised = %v after a refused write, want false", doc["dataRevised"])
	}

	e.expect(t, 200, admin, "POST", "/scorecards/delivery/data:batch", batchBody(wr("on_time", "prod-1", "2026-M10", 220, 1)), nil)
	e.expect(t, 200, viewer, "GET", "/scorecards/delivery/reports/2026-M10", nil, &doc)
	if doc["live"] != false || doc["dataRevised"] != true {
		t.Fatalf("report after the admin's revision: live = %v, dataRevised = %v; want a published report flagged revised", doc["live"], doc["dataRevised"])
	}
	if n := len(auditPayloads(t, e, "period.revise")); n != 1 {
		t.Errorf("period.revise entries = %d, want 1", n)
	}
}

// lockBeforeWrite stores the lock after the handler has checked the locks and
// before its PutDataPoints commits, or right after the commit when afterCommit
// is set.
type lockBeforeWrite struct {
	store.Store
	month       period.Period
	armed       *bool
	afterCommit bool
}

func (l lockBeforeWrite) PutDataPoints(ctx context.Context, tenantID, scorecardID string, pts []store.DataWrite, guards ...store.WriteGuard) ([]domain.DataPoint, error) {
	if !*l.armed {
		return l.Store.PutDataPoints(ctx, tenantID, scorecardID, pts, guards...)
	}
	*l.armed = false
	lock := func() error {
		_, _, err := l.Store.PutPeriodLock(ctx, tenantID, domain.PeriodLock{ScorecardID: scorecardID, Period: l.month, LockedBy: "u-t1-admin", LockedAt: testNow})
		return err
	}
	if !l.afterCommit {
		if err := lock(); err != nil {
			return nil, err
		}
		return l.Store.PutDataPoints(ctx, tenantID, scorecardID, pts, guards...)
	}
	saved, err := l.Store.PutDataPoints(ctx, tenantID, scorecardID, pts, guards...)
	if err != nil {
		return nil, err
	}
	return saved, lock()
}

// unlockBeforeWrite removes the lock after the handler has checked the locks
// and before its PutDataPoints commits.
type unlockBeforeWrite struct {
	store.Store
	month period.Period
	armed *bool
}

func (u unlockBeforeWrite) PutDataPoints(ctx context.Context, tenantID, scorecardID string, pts []store.DataWrite, guards ...store.WriteGuard) ([]domain.DataPoint, error) {
	if *u.armed {
		*u.armed = false
		if _, _, err := u.Store.DeletePeriodLock(ctx, tenantID, scorecardID, u.month); err != nil {
			return nil, err
		}
	}
	return u.Store.PutDataPoints(ctx, tenantID, scorecardID, pts, guards...)
}

func TestPeriodLockedBetweenCheckAndWrite(t *testing.T) {
	oct := period.Period{Grain: period.Month, FY: 2026, Index: 10}
	newEnv := func(t *testing.T) (*testEnv, *bool) {
		armed := new(bool)
		e := newTestEnvWith(t, func(st store.Store) store.Store { return lockBeforeWrite{Store: st, month: oct, armed: armed} })
		seedEntry(t, e)
		return e, armed
	}

	t.Run("data:batch", func(t *testing.T) {
		e, armed := newEnv(t)
		*armed = true
		got := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batchPath, batchBody(
			wr("on_time", "prod-1", "2026-M11", 4, 0), wr("on_time", "prod-1", "2026-M10", 5, 0),
		))
		wantLocked(t, got, "2026-M10")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M11")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
		if n := len(auditPayloads(t, e, "data.batch")); n != 0 {
			t.Errorf("data.batch audits = %d, want 0", n)
		}
	})

	t.Run("entry import apply", func(t *testing.T) {
		e, armed := newEnv(t)
		contributor := e.tokens["t1-contributor"]
		pv := e.preview(t, contributor, e.upload(t, contributor, contributorOctoberFile(t, e)), "2026-M10")
		*armed = true
		got := e.expectError(t, 409, "period_locked", contributor, "POST", "/scorecards/ops/entry/imports/"+pv.ImportID+"/apply", map[string]string{"planId": pv.PlanID})
		wantLocked(t, got, "2026-M10")
		e.wantNotStored(t, "on_time", "prod-1", "2026-M10")
		if n := len(importApplyAudits(t, e)); n != 0 {
			t.Errorf("import.apply audits = %d, want 0", n)
		}
	})

	t.Run("admin writes stay allowed", func(t *testing.T) {
		e, armed := newEnv(t)
		*armed = true
		e.expect(t, 200, e.tokens["t1-admin"], "POST", batchPath, batchBody(
			wr("on_time", "prod-1", "2026-M11", 4, 0), wr("on_time", "prod-1", "2026-M10", 5, 0),
		), nil)
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 5, domain.SourceGrid)
		r := wantOneRevision(t, e, "ops", revisionDataBatch, "2026-M10")
		if !slices.Equal(r.Keys, []string{"on_time/prod-1/2026-M10"}) {
			t.Errorf("revision keys = %v, want only the month locked mid-request", r.Keys)
		}
	})

	t.Run("contributor write locked after commit is not a revision", func(t *testing.T) {
		armed := new(bool)
		e := newTestEnvWith(t, func(st store.Store) store.Store {
			return lockBeforeWrite{Store: st, month: oct, armed: armed, afterCommit: true}
		})
		seedEntry(t, e)
		*armed = true
		e.expect(t, 200, e.tokens["t1-contributor"], "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)), nil)
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 5, domain.SourceGrid)
		if *armed {
			t.Fatal("the lock was never stored after the write")
		}
		if n := len(auditPayloads(t, e, "period.revise")); n != 0 {
			t.Errorf("period.revise entries = %d, want 0 for a contributor's write into an open month", n)
		}
	})

	t.Run("admin write into a month unlocked mid-request is revised", func(t *testing.T) {
		armed := new(bool)
		e := newTestEnvWith(t, func(st store.Store) store.Store { return unlockBeforeWrite{Store: st, month: oct, armed: armed} })
		seedEntry(t, e)
		lockMonth(t, e, "ops", "2026-M10")
		*armed = true
		e.expect(t, 200, e.tokens["t1-admin"], "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)), nil)
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 5, domain.SourceGrid)
		if *armed {
			t.Fatal("the lock was never removed during the write")
		}
		wantOneRevision(t, e, "ops", revisionDataBatch, "2026-M10")
	})

	t.Run("admin entry import apply is revised", func(t *testing.T) {
		e, armed := newEnv(t)
		admin := e.tokens["t1-admin"]
		wb, _, _ := e.template(t, admin, "on_time_pct", 2026)
		pv := e.preview(t, admin, e.upload(t, admin, edit(t, wb, map[string]any{findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0})), "2026-M10")
		*armed = true
		e.expect(t, 200, admin, "POST", "/scorecards/ops/entry/imports/"+pv.ImportID+"/apply", map[string]string{"planId": pv.PlanID}, nil)
		e.wantStored(t, "on_time", "prod-1", "2026-M10", 8, domain.SourceImport)
		if r := wantOneRevision(t, e, "ops", revisionImportApply, "2026-M10"); r.ImportID != pv.ImportID {
			t.Errorf("revision import = %q, want %q", r.ImportID, pv.ImportID)
		}
	})
}

type failingRevise struct{ store.Store }

func (f failingRevise) AppendAudit(ctx context.Context, tenantID string, e domain.AuditEntry) error {
	if e.Action == "period.revise" {
		return errors.New("injected audit failure")
	}
	return f.Store.AppendAudit(ctx, tenantID, e)
}

func TestFailedRevisionAuditKeepsTheRevisionInTheLog(t *testing.T) {
	const overridesPath = "/scorecards/ops/overrides"
	const overrideQuery = "?metricKey=on_time_pct&subjectId=prod-1&period=2026-M10"
	override := map[string]any{"metricKey": "on_time_pct", "subjectId": "prod-1", "period": "2026-M10", "status": "R"}
	overrides := func(t *testing.T, e *testEnv) []domain.Override {
		t.Helper()
		_, ovs, err := e.store.ListData(context.Background(), "t1", "ops", []int{2026})
		if err != nil {
			t.Fatal(err)
		}
		return ovs
	}
	var workbookImport string
	cases := []struct {
		name    string
		seed    func(t *testing.T, e *testEnv)
		sc      string
		month   string
		before  func(t *testing.T, e *testEnv)
		write   func(t *testing.T, e *testEnv)
		stored  func(t *testing.T, e *testEnv)
		channel string
		key     string
	}{
		{
			name: "data batch",
			write: func(t *testing.T, e *testEnv) {
				e.expectError(t, 500, "internal", e.tokens["t1-admin"], "POST", batchPath, batchBody(wr("on_time", "prod-1", "2026-M10", 5, 0)))
			},
			stored:  func(t *testing.T, e *testEnv) { e.wantStored(t, "on_time", "prod-1", "2026-M10", 5, domain.SourceGrid) },
			channel: "data.batch",
			key:     "on_time/prod-1/2026-M10",
		},
		{
			name: "override put",
			write: func(t *testing.T, e *testEnv) {
				e.expectError(t, 500, "internal", e.tokens["t1-admin"], "PUT", overridesPath, override)
			},
			stored: func(t *testing.T, e *testEnv) {
				if ovs := overrides(t, e); len(ovs) != 1 || ovs[0].Status != "R" {
					t.Errorf("overrides = %+v, want the admin's override stored", ovs)
				}
			},
			channel: "override.put",
			key:     "on_time_pct/prod-1/2026-M10",
		},
		{
			name: "override delete",
			before: func(t *testing.T, e *testEnv) {
				e.expect(t, 200, e.tokens["t1-admin"], "PUT", overridesPath, override, nil)
			},
			write: func(t *testing.T, e *testEnv) {
				e.expectError(t, 500, "internal", e.tokens["t1-admin"], "DELETE", overridesPath+overrideQuery, nil)
			},
			stored: func(t *testing.T, e *testEnv) {
				if ovs := overrides(t, e); len(ovs) != 0 {
					t.Errorf("overrides = %+v, want the override removed", ovs)
				}
			},
			channel: "override.delete",
			key:     "on_time_pct/prod-1/2026-M10",
		},
		{
			name: "entry import apply",
			write: func(t *testing.T, e *testEnv) {
				admin := e.tokens["t1-admin"]
				wb, _, _ := e.template(t, admin, "on_time_pct", 2026)
				pv := e.preview(t, admin, e.upload(t, admin, edit(t, wb, map[string]any{findCell(t, wb, "On time", "Oct 2026", "prod-1"): 8.0})), "2026-M10")
				e.expectError(t, 500, "internal", admin, "POST", "/scorecards/ops/entry/imports/"+pv.ImportID+"/apply", map[string]string{"planId": pv.PlanID})
			},
			stored: func(t *testing.T, e *testEnv) {
				e.wantStored(t, "on_time", "prod-1", "2026-M10", 8, domain.SourceImport)
			},
			channel: changeset.AuditAction,
			key:     "on_time/prod-1/2026-M10",
		},
		{
			name:  "workbook import apply",
			seed:  seedLegacy,
			sc:    "sc",
			month: "2025-M02",
			before: func(t *testing.T, e *testEnv) {
				e.putTemplate(t, e.tokens["t1-admin"], sampleTemplate(t, "legacy-1"))
				workbookImport = e.createImport(t, readSample(t)).ImportID
				e.parse(t, workbookImport, "legacy-1")
			},
			write: func(t *testing.T, e *testEnv) {
				e.expectError(t, 500, "internal", e.tokens["t1-admin"], "POST", "/imports/"+workbookImport+"/apply", nil)
			},
			stored: func(t *testing.T, e *testEnv) {
				pts, _, err := e.store.ListData(context.Background(), "t1", "sc", []int{2025})
				if err != nil {
					t.Fatal(err)
				}
				if !slices.ContainsFunc(pts, func(dp domain.DataPoint) bool {
					return writeKey(dp) == "epics_done/north/2025-M02" && dp.Value != nil && *dp.Value == 50
				}) {
					t.Errorf("the workbook's 2025-M02 value was not stored")
				}
				im, err := e.store.GetImport(context.Background(), "t1", workbookImport)
				if err != nil || im.Status != importApplied {
					t.Errorf("import status = %q (err %v), want %q: the import is marked applied before the revision audit", im.Status, err, importApplied)
				}
				e.expectError(t, 409, "conflict", e.tokens["t1-admin"], "POST", "/imports/"+workbookImport+"/apply", nil)
			},
			channel: changeset.AuditAction,
			key:     "epics_done/north/2025-M02",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			sc, month, seed := cmp.Or(c.sc, "ops"), cmp.Or(c.month, "2026-M10"), seedEntry
			if c.seed != nil {
				seed = c.seed
			}
			e := newTestEnvWith(t, func(st store.Store) store.Store { return failingRevise{st} })
			seed(t, e)
			if c.before != nil {
				c.before(t, e)
			}
			channelAudits := func() int {
				if c.channel == changeset.AuditAction {
					return len(importApplyAudits(t, e))
				}
				return len(auditPayloads(t, e, c.channel))
			}
			channelBefore := channelAudits()
			lockMonth(t, e, sc, month)
			c.write(t, e)

			c.stored(t, e)
			if n := channelAudits() - channelBefore; n != 1 {
				t.Errorf("%s audits of the write = %d, want 1: the write and its channel audit come before the revision audit", c.channel, n)
			}
			if n := len(auditPayloads(t, e, "period.revise")); n != 0 {
				t.Errorf("period.revise audits = %d, want 0", n)
			}
			var line string
			for l := range strings.Lines(logs.String()) {
				if strings.Contains(l, "period.revise audit failed") {
					line = l
				}
			}
			for _, want := range []string{"scorecard=" + sc, month, c.key} {
				if !strings.Contains(line, want) {
					t.Errorf("log line %q does not name %s", line, want)
				}
			}
		})
	}
}

func TestMCPLocksButCannotUnlock(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	admin := e.tokens["t1-admin"]

	if out := mcpToolCall(t, e, admin, "lock_period", map[string]any{"sc": "delivery", "period": "2026-M10"}); out.IsError {
		t.Fatalf("MCP lock_period = %+v", out)
	}
	status, raw := e.call(t, admin, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "unlock_period", "arguments": map[string]any{"sc": "delivery", "period": "2026-M10"}},
	})
	if status != 200 || !strings.Contains(string(raw), "unknown tool") {
		t.Fatalf("unlock over MCP: %d %s", status, raw)
	}
	var list periodLockListJSON
	e.expect(t, 200, admin, "GET", "/scorecards/delivery/locks", nil, &list)
	if len(list.Locks) != 1 || list.Locks[0].Period != "2026-M10" {
		t.Errorf("locks = %+v, want 2026-M10 locked over MCP and still locked", list.Locks)
	}
}
