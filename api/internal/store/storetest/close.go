package storetest

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"opsvision/internal/domain"
	"opsvision/internal/store"
)

func closeConfig(t *testing.T, s store.Store) {
	ctx := context.Background()
	tn := newTenant(t, s)
	must(t, s.PutScorecard(ctx, tn, domain.Scorecard{ID: "delivery", Name: "Delivery"}))

	_, err := s.GetCloseConfig(ctx, tn, "delivery")
	wantErr(t, err, store.ErrNotFound)

	cfg := domain.CloseConfig{
		ScorecardID: "delivery",
		Due:         domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 8},
		Metrics: map[string]domain.MetricClose{
			"uptime":  {Owner: "auth0|ann", BySubject: map[string]string{"payments": "auth0|bob", "svc-1": "auth0|cy"}},
			"quality": {Due: domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 10}},
		},
		Revision:  99,
		UpdatedBy: "auth0|admin",
		UpdatedAt: at(3),
	}
	got, err := s.PutCloseConfig(ctx, tn, cfg, 0)
	must(t, err)
	want := cfg
	want.Revision = 1
	wantEq(t, "created", got, want)

	_, err = s.PutCloseConfig(ctx, tn, cfg, 0)
	wantErr(t, err, store.ErrConflict)

	read, err := s.GetCloseConfig(ctx, tn, "delivery")
	must(t, err)
	wantEq(t, "read", read, want)

	read.Metrics["uptime"].BySubject["payments"] = "auth0|mallory"
	read.Metrics["new"] = domain.MetricClose{Owner: "x"}
	again, err := s.GetCloseConfig(ctx, tn, "delivery")
	must(t, err)
	wantEq(t, "read after mutating a returned copy", again, want)

	next := want
	next.Due = domain.DueRule{}
	next.Metrics = map[string]domain.MetricClose{"uptime": {Owner: "auth0|bob"}}
	got, err = s.PutCloseConfig(ctx, tn, next, 1)
	must(t, err)
	if got.Revision != 2 {
		t.Fatalf("update revision = %d, want 2", got.Revision)
	}
	next.Metrics["uptime"] = domain.MetricClose{Owner: "auth0|changed-after-put"}
	read, err = s.GetCloseConfig(ctx, tn, "delivery")
	must(t, err)
	wantEq(t, "updated", read.Metrics, map[string]domain.MetricClose{"uptime": {Owner: "auth0|bob"}})
	if !read.Due.IsZero() {
		t.Fatalf("due = %+v, want cleared", read.Due)
	}

	_, err = s.PutCloseConfig(ctx, tn, next, 1)
	wantErr(t, err, store.ErrConflict)
	_, err = s.PutCloseConfig(ctx, tn, domain.CloseConfig{ScorecardID: "other"}, 1)
	wantErr(t, err, store.ErrConflict)

	_, err = s.GetCloseConfig(ctx, tn, "other")
	wantErr(t, err, store.ErrNotFound)
	_, err = s.GetCloseConfig(ctx, newTenant(t, s), "delivery")
	wantErr(t, err, store.ErrNotFound)

	big := domain.CloseConfig{ScorecardID: "big", Metrics: map[string]domain.MetricClose{
		"uptime": {Owner: "auth0|" + strings.Repeat("a", domain.MaxCloseConfigSize)},
	}}
	_, err = s.PutCloseConfig(ctx, tn, big, 0)
	wantErr(t, err, domain.ErrCloseConfigTooLarge)
	many := domain.CloseConfig{ScorecardID: "big", Metrics: map[string]domain.MetricClose{"uptime": {BySubject: map[string]string{}}}}
	for i := range domain.MaxOwnerOverrides + 1 {
		many.Metrics["uptime"].BySubject[fmt.Sprintf("s%d", i)] = "auth0|ann"
	}
	_, err = s.PutCloseConfig(ctx, tn, many, 0)
	wantErr(t, err, domain.ErrCloseConfigTooLarge)
	_, err = s.GetCloseConfig(ctx, tn, "big")
	wantErr(t, err, store.ErrNotFound)

	scs, err := s.ListScorecards(ctx, tn)
	must(t, err)
	wantEq(t, "scorecards after a close config put", scs, []domain.Scorecard{{ID: "delivery", Name: "Delivery"}})
}
