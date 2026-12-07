package dynamostore

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"opsvision/internal/domain"
)

func TestCloseConfigItemRoundTrip(t *testing.T) {
	cfg := domain.CloseConfig{
		ScorecardID: "sc",
		Due:         domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 8},
		Metrics: map[string]domain.MetricClose{
			"x": {Owner: "auth0|a", BySubject: map[string]string{"u": "auth0|b"}},
			"y": {Due: domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 3}},
		},
		Revision:  2,
		UpdatedBy: "auth0|admin",
		UpdatedAt: time.Date(2026, time.October, 5, 12, 30, 15, 0, time.UTC),
	}
	it, err := newCloseConfigItem("t1", cfg, 2)
	if err != nil {
		t.Fatal(err)
	}
	if it.PK != "T#t1" || it.SK != "CLOSECFG#sc" {
		t.Errorf("close config keys = %+v", it.keys)
	}
	got, err := roundTrip(t, it).domain()
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "close config", got, cfg)

	bare := domain.CloseConfig{ScorecardID: "sc", Revision: 1}
	bi, err := newCloseConfigItem("t1", bare, 1)
	if err != nil {
		t.Fatal(err)
	}
	if bi.Body != "{}" {
		t.Errorf("bare body = %s, want {}", bi.Body)
	}
	gotBare, err := roundTrip(t, bi).domain()
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "bare close config", gotBare, bare)
}

func overrides(n, metrics int) domain.CloseConfig {
	cfg := domain.CloseConfig{ScorecardID: "sc", Metrics: map[string]domain.MetricClose{}}
	for i := range n {
		key := fmt.Sprintf("metric_%02d", i%metrics)
		mc := cfg.Metrics[key]
		if mc.BySubject == nil {
			mc.BySubject = map[string]string{}
		}
		subject := fmt.Sprintf("%064d", i)
		mc.BySubject[subject] = "auth0|" + strings.Repeat("u", 34)
		cfg.Metrics[key] = mc
	}
	return cfg
}

func TestCloseConfigSizeLimit(t *testing.T) {
	full := overrides(domain.MaxOwnerOverrides, 16)
	if len(full.Metrics["metric_00"].BySubject) == 0 || len(full.Metrics["metric_00"].BySubject[fmt.Sprintf("%064d", 0)]) != 40 {
		t.Fatal("fixture: want 40-character user IDs")
	}
	if _, err := newCloseConfigItem("t1", full, 1); err != nil {
		t.Fatalf("%d overrides: %v", domain.MaxOwnerOverrides, err)
	}
	_, err := newCloseConfigItem("t1", overrides(4*domain.MaxOwnerOverrides, 16), 1)
	if !errors.Is(err, domain.ErrCloseConfigTooLarge) {
		t.Fatalf("oversized config: err = %v, want a size limit error", err)
	}
}
