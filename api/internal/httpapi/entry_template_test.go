package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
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

func TestEntryTemplateServesOnlySheetsAnImportTakesBack(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	c := e.tokens["t1-contributor"]
	_, raw, _ := e.template(t, c, "on_time_pct", 2026)
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	most := 0
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "xl/worksheets/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		most = max(most, strings.Count(string(b), "<c "))
	}
	old := entryImportLimits
	t.Cleanup(func() { entryImportLimits = old })

	entryImportLimits.MaxCells = most
	_, raw, _ = e.template(t, c, "on_time_pct", 2026)
	id := e.upload(t, c, raw)
	if pv := e.preview(t, c, id, "2026-M10"); pv.Counts.Problems != 0 {
		t.Errorf("the unchanged sheet of %d cells previews with problems: %+v", most, pv.Problems)
	}

	entryImportLimits.MaxCells = most - 1
	got := e.expectError(t, 400, "invalid", c, "GET", "/scorecards/ops/entry/template?metric=on_time_pct&fiscalYear=2026", nil)
	if len(got.Error.Details) != 1 || !strings.Contains(got.Error.Details[0].Message, fmt.Sprintf("would have %d cells, more than an import from Enter data takes (%d)", most, most-1)) {
		t.Errorf("error = %+v, want it to say the sheet has more cells than an import takes", got.Error)
	}
}
