package httpapi

import (
	"context"
	"reflect"
	"testing"

	"opsvision/internal/auth"
)

type scopedTokenJSON struct {
	accessTokenJSON
	MeasureKeys []string `json:"measureKeys"`
	OrgUnitIDs  []string `json:"orgUnitIds"`
}

func (e *testEnv) createScopedToken(t *testing.T, caller string, measures, units []string) scopedTokenJSON {
	t.Helper()
	var out scopedTokenJSON
	e.expect(t, 201, caller, "POST", "/me/tokens", map[string]any{"name": "Ingest", "measureKeys": measures, "orgUnitIds": units}, &out)
	return out
}

func TestCreateScopedToken(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	admin := e.tokens["t1-admin"]

	tok := e.createScopedToken(t, admin, []string{"on_time", "on_time", "committed"}, []string{"prod-1"})
	if len(tok.MeasureKeys) != 2 || len(tok.OrgUnitIDs) != 1 || tok.Token == "" {
		t.Fatalf("created = %+v", tok)
	}
	stored, err := e.store.TokenByHash(context.Background(), auth.HashToken(tok.Token))
	if err != nil || len(stored.Scope.MeasureKeys) != 2 || stored.Scope.OrgUnitIDs[0] != "prod-1" {
		t.Fatalf("stored = %+v, %v", stored, err)
	}

	var list struct {
		Tokens []scopedTokenJSON `json:"tokens"`
	}
	e.expect(t, 200, admin, "GET", "/me/tokens", nil, &list)
	if len(list.Tokens) != 1 || len(list.Tokens[0].MeasureKeys) != 2 || list.Tokens[0].Token != "" {
		t.Fatalf("list = %+v", list)
	}

	e.expectError(t, 400, "invalid", admin, "POST", "/me/tokens", map[string]any{"name": "x", "orgUnitIds": []string{"nope"}})
	e.expectError(t, 400, "invalid", admin, "POST", "/me/tokens", map[string]any{"name": "x", "measureKeys": []string{"Bad Key"}})
	// A scoped token cannot create another token.
	e.expectError(t, 403, "forbidden", tok.Token, "POST", "/me/tokens", map[string]any{"name": "again"})
}

func TestScopedTokenWrites(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	const batch = "/scorecards/delivery/data:batch"
	admin := e.tokens["t1-admin"]

	tok := e.createScopedToken(t, admin, []string{"on_time"}, []string{"prod-1"})

	var saved savedJSON
	e.expect(t, 200, tok.Token, "POST", batch, batchBody(wr("on_time", "prod-1", "2026-M10", 200, 0)), &saved)
	if len(saved.Saved) != 1 || saved.Saved[0].EnteredBy != "u-t1-admin" {
		t.Fatalf("saved = %+v", saved)
	}
	if got := auditChannelOf(t, e, "t1", "data.batch"); got != "api" {
		t.Errorf("audit channel = %q, want api", got)
	}

	// Outside the token's measures, outside its org units, or both: nothing is saved.
	for _, w := range map[string]map[string]any{
		"measure": wr("committed", "prod-1", "2026-M10", 240, 0),
		"unit":    wr("on_time", "prod-2", "2026-M10", 240, 0),
		"item":    wr("defects", "pay", "2026-M10", 1, 0),
	} {
		e.expectError(t, 403, "forbidden", tok.Token, "POST", batch, batchBody(wr("on_time", "prod-1", "2026-M10", 201, 1), w))
	}
	var entry entryJSON
	e.expect(t, 200, admin, "GET", "/scorecards/delivery/entry?period=2026-M10", nil, &entry)
	for _, r := range entry.Rows {
		if r.MeasureKey == "on_time" && r.SubjectID == "prod-1" && r.Revision != 1 {
			t.Errorf("revision = %d, want 1: a refused batch writes nothing", r.Revision)
		}
	}

	// The grid still works for the same person, and a descendant is covered.
	e.expect(t, 200, admin, "POST", batch, batchBody(wr("committed", "prod-2", "2026-M10", 282, 0)), nil)
	seg := e.createScopedToken(t, admin, nil, []string{"seg-a"})
	e.expect(t, 200, seg.Token, "POST", batch, batchBody(wr("on_time", "prod-2", "2026-M10", 240, 0)), nil)
	e.expectError(t, 403, "forbidden", seg.Token, "POST", batch, batchBody(wr("on_time", "seg-b", "2026-M10", 1, 0)))

	// A token never exceeds its owner's role.
	viewer := e.createScopedToken(t, e.tokens["t1-viewer"], []string{"on_time"}, nil)
	e.expectError(t, 403, "forbidden", viewer.Token, "POST", batch, batchBody(wr("on_time", "prod-1", "2026-M10", 1, 0)))
}

func TestScopedTokenLockedPeriod(t *testing.T) {
	e := newTestEnv(t)
	seedDelivery(t, e)
	const batch = "/scorecards/delivery/data:batch"
	tok := e.createScopedToken(t, e.tokens["t1-contributor"], []string{"on_time"}, []string{"prod-1"})
	lockMonth(t, e, "delivery", "2026-M10")

	grid := e.expectError(t, 409, "period_locked", e.tokens["t1-contributor"], "POST", batch, batchBody(wr("on_time", "prod-1", "2026-M10", 200, 0)))
	api := e.expectError(t, 409, "period_locked", tok.Token, "POST", batch, batchBody(wr("on_time", "prod-1", "2026-M10", 200, 0)))
	if !reflect.DeepEqual(grid, api) {
		t.Errorf("api refusal = %+v, grid refusal = %+v", api, grid)
	}
}
