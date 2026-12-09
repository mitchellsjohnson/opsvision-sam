package httpapi

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"opsvision/internal/auth"
	"opsvision/internal/domain"
	"opsvision/internal/store"
)

type closeOutageStore struct {
	store.Store
	configDown, membersDown *atomic.Bool
}

func (s closeOutageStore) GetCloseConfig(ctx context.Context, tenantID, scorecardID string) (domain.CloseConfig, error) {
	if s.configDown.Load() {
		return domain.CloseConfig{}, errors.New("close config read failed")
	}
	return s.Store.GetCloseConfig(ctx, tenantID, scorecardID)
}

func (s closeOutageStore) ListMemberships(ctx context.Context, tenantID string) ([]domain.Membership, error) {
	if s.membersDown.Load() {
		return nil, errors.New("member list read failed")
	}
	return s.Store.ListMemberships(ctx, tenantID)
}

var closeOutages = []struct {
	name string
	down func(closeOutageStore) *atomic.Bool
}{
	{"close config read fails", func(s closeOutageStore) *atomic.Bool { return s.configDown }},
	{"member list read fails", func(s closeOutageStore) *atomic.Bool { return s.membersDown }},
}

// seedCloseOutage seeds an owner, a due rule and September numbers for
// prod-1, and returns the store whose switches make close reads fail.
func seedCloseOutage(t *testing.T) (*testEnv, closeOutageStore) {
	t.Helper()
	var outage closeOutageStore
	e := newTestEnvWith(t, func(st store.Store) store.Store {
		outage = closeOutageStore{st, &atomic.Bool{}, &atomic.Bool{}}
		return outage
	})
	seedDelivery(t, e)
	assign(t, e, map[string]any{"ownerUserId": "u-t1-contributor", "metricKeys": []string{"on_time_pct"}})
	putDue(t, e, rule(8), nil, 1)
	e.expect(t, 200, e.tokens["t1-admin"], "POST", "/scorecards/delivery/data:batch", batchBody(
		wr("on_time", "prod-1", "2026-M09", 45, 0), wr("committed", "prod-1", "2026-M09", 50, 0),
	), nil)
	return e, outage
}

func expectCloseConfigFails(t *testing.T, e *testEnv) {
	t.Helper()
	if status, raw := e.call(t, e.tokens["t1-admin"], "GET", closePath, nil); status != 500 {
		t.Errorf("GET close-config during the outage = %d %s, want 500", status, raw)
	}
}

func TestScorecardViewWithoutCloseConfig(t *testing.T) {
	for _, o := range closeOutages {
		t.Run(o.name, func(t *testing.T) { testScorecardViewOutage(t, o.down) })
	}
}

func testScorecardViewOutage(t *testing.T, which func(closeOutageStore) *atomic.Bool) {
	e, outage := seedCloseOutage(t)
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

	which(outage).Store(true)
	expectCloseConfigFails(t, e)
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
	for _, o := range closeOutages {
		t.Run(o.name, func(t *testing.T) { testDataEntryOutage(t, o.down) })
	}
}

func testDataEntryOutage(t *testing.T, which func(closeOutageStore) *atomic.Bool) {
	e, outage := seedCloseOutage(t)
	const path = "/scorecards/delivery/entry?period=2026-M09"

	var healthy EntryGrid
	e.expect(t, 200, e.tokens["t1-admin"], "GET", path, nil, &healthy)
	if healthy.CloseUnavailable != nil {
		t.Errorf("healthy grid: closeUnavailable = %v, want it omitted", *healthy.CloseUnavailable)
	}
	if r := closeRow(t, healthy, "on_time", "prod-1"); len(r.Owners) == 0 || r.DueDate == nil {
		t.Fatalf("fixture: healthy row owners %v, due %v; want both", r.Owners, r.DueDate)
	}

	which(outage).Store(true)
	expectCloseConfigFails(t, e)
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

func TestAwaitCloseIndex(t *testing.T) {
	p := auth.Principal{Tenant: &domain.Tenant{ID: "t1"}}
	loadFailed := func() (closeIndex, error) { return closeIndex{}, errors.New("close config read failed") }

	if _, ok, err := awaitCloseIndex(context.Background(), loadFailed, p, "delivery"); ok || err != nil {
		t.Errorf("failed load on a live request: ok %v, err %v; want not ok and no error", ok, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := func() (closeIndex, error) { return closeIndex{}, ctx.Err() }
	if _, ok, err := awaitCloseIndex(ctx, canceled, p, "delivery"); ok || !errors.Is(err, context.Canceled) {
		t.Errorf("load on a cancelled request: ok %v, err %v; want not ok and context.Canceled", ok, err)
	}

	if _, ok, err := awaitCloseIndex(context.Background(), func() (closeIndex, error) { return closeIndex{}, nil }, p, "delivery"); !ok || err != nil {
		t.Errorf("good load: ok %v, err %v; want ok", ok, err)
	}
}
