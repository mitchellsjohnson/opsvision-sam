package httpapi

import (
	"encoding/json"
	"slices"
	"testing"

	"opsvision/internal/entryimport"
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
