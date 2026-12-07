package httpapi

import (
	"context"
	"fmt"
	"opsvision/internal/domain"
	"opsvision/internal/period"
	"strings"
	"testing"
	"time"
)

func TestEntryTemplateIsNeverCached(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	for _, who := range []string{"t1-contributor", "t1-admin"} {
		_, _, h := e.template(t, e.tokens[who], "on_time_pct", 2026)
		if got := h.Get("Cache-Control"); got != "private, no-store" {
			t.Errorf("%s: Cache-Control = %q, want %q", who, got, "private, no-store")
		}
	}
}

func TestEntryTemplateRefusesAMetricWiderThanASheetTakes(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	var measures []domain.Measure
	var keys []string
	for i := 0; i < 26; i++ {
		k := fmt.Sprintf("m%02d", i)
		keys = append(keys, k)
		measures = append(measures, domain.Measure{Key: k, Name: k, Unit: "count", OrgAgg: domain.AggSum, TimeAgg: domain.AggSum})
	}
	pub := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	err := e.store.PutVersion(context.Background(), "t1", domain.MethodologyVersion{
		ID: "v2", ScorecardID: "ops", Name: "v2", Status: domain.VersionPublished, PublishedAt: &pub,
		EffectiveFrom: period.Period{Grain: period.Month, FY: 2026, Index: 1},
		Content: domain.Methodology{
			Measures: measures,
			Metrics: []domain.Metric{{
				Key: "wide", Name: "Wide", Formula: strings.Join(keys, " + "), Format: domain.FormatNumber1,
				Direction: domain.DirectionHigherBetter, Frequency: domain.FrequencyMonthly,
				ReportedAt: []domain.Subject{{Kind: domain.SubjectLevel, ID: "product"}},
				Rule:       domain.StatusRule{Type: domain.RuleBands, Bands: []domain.Band{{Status: "G", Op: ">=", Value: 1}, {Status: "R"}}},
				Targets:    []domain.Target{},
			}},
		},
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	e.expectError(t, 400, "invalid", e.tokens["t1-contributor"], "GET", "/scorecards/ops/entry/template?metric=wide&fiscalYear=2026", nil)
}
