package httpapi

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"opsvision/internal/domain"
	"opsvision/internal/store"
)

type closeOutageStore struct {
	store.Store
	down *atomic.Bool
}

func (s closeOutageStore) GetCloseConfig(ctx context.Context, tenantID, scorecardID string) (domain.CloseConfig, error) {
	if s.down.Load() {
		return domain.CloseConfig{}, errors.New("close config read failed")
	}
	return s.Store.GetCloseConfig(ctx, tenantID, scorecardID)
}

// seedCloseOutage seeds an owner, a due rule and September numbers for
// prod-1, and returns the switch that makes close config reads fail.
func seedCloseOutage(t *testing.T) (*testEnv, *atomic.Bool) {
	t.Helper()
	down := &atomic.Bool{}
	e := newTestEnvWith(t, func(st store.Store) store.Store { return closeOutageStore{st, down} })
	seedDelivery(t, e)
	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct"}})
	putDue(t, e, rule(8), nil, 1)
	e.expect(t, 200, e.tokens["t1-admin"], "POST", "/scorecards/delivery/data:batch", batchBody(
		wr("on_time", "prod-1", "2026-M09", 45, 0), wr("committed", "prod-1", "2026-M09", 50, 0),
	), nil)
	return e, down
}

func TestScorecardViewWithoutCloseConfig(t *testing.T) {
	e, down := seedCloseOutage(t)
	const path = "/scorecards/delivery/view?periods=2026-M09"
	row := func(v ScorecardView) ViewRow {
		t.Helper()
		for _, r := range v.Rows {
			if r.MetricKey == "on_time_pct" && r.SubjectId == "prod-1" {
				return r
			}
		}
		t.Fatal("view has no on_time_pct row for prod-1")
		return ViewRow{}
	}

	var healthy ScorecardView
	e.expect(t, 200, e.tokens["t1-admin"], "GET", path, nil, &healthy)
	if healthy.CloseUnavailable != nil {
		t.Errorf("healthy view: closeUnavailable = %v, want it omitted", *healthy.CloseUnavailable)
	}
	if r := row(healthy); r.Owner == nil || r.Cells[0].DueDate == nil {
		t.Fatalf("fixture: healthy row owner %v, due %v; want both", r.Owner, r.Cells[0].DueDate)
	}

	down.Store(true)
	var v ScorecardView
	e.expect(t, 200, e.tokens["t1-admin"], "GET", path, nil, &v)
	if v.CloseUnavailable == nil || !*v.CloseUnavailable {
		t.Errorf("closeUnavailable = %v, want true", v.CloseUnavailable)
	}
	r := row(v)
	if c := r.Cells[0]; c.Value == nil || *c.Value != 90 {
		t.Errorf("on-time value = %v, want 90", c.Value)
	}
	if r.Owner != nil {
		t.Errorf("owner = %+v, want none", r.Owner)
	}
	for _, c := range r.Cells {
		if c.DueDate != nil {
			t.Errorf("cell %s due = %v, want none", c.Period, c.DueDate)
		}
	}
}

func TestDataEntryWithoutCloseConfig(t *testing.T) {
	e, down := seedCloseOutage(t)
	const path = "/scorecards/delivery/entry?period=2026-M09"

	var healthy EntryGrid
	e.expect(t, 200, e.tokens["t1-admin"], "GET", path, nil, &healthy)
	if healthy.CloseUnavailable != nil {
		t.Errorf("healthy grid: closeUnavailable = %v, want it omitted", *healthy.CloseUnavailable)
	}
	if r := closeRow(t, healthy, "on_time", "prod-1"); len(r.Owners) == 0 || r.DueDate == nil {
		t.Fatalf("fixture: healthy row owners %v, due %v; want both", r.Owners, r.DueDate)
	}

	down.Store(true)
	var g EntryGrid
	e.expect(t, 200, e.tokens["t1-admin"], "GET", path, nil, &g)
	if g.CloseUnavailable == nil || !*g.CloseUnavailable {
		t.Errorf("closeUnavailable = %v, want true", g.CloseUnavailable)
	}
	r := closeRow(t, g, "on_time", "prod-1")
	if r.Value == nil || *r.Value != 45 {
		t.Errorf("on_time value = %v, want 45", r.Value)
	}
	for _, r := range g.Rows {
		if len(r.Owners) != 0 || r.DueDate != nil {
			t.Errorf("%s/%s: owners %v, due %v; want none", r.MeasureKey, r.SubjectId, r.Owners, r.DueDate)
		}
	}
}
