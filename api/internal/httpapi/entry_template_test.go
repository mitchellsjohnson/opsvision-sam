package httpapi

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/xlsx"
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

func TestEntryTemplateServesOnlySheetsAnImportTakesBackFilledIn(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	c := e.tokens["t1-contributor"]
	wb, _, _ := e.template(t, c, "on_time_pct", 2026)
	sh := wb.Sheets[0]
	rowNums := sh.RowNumbers()
	last, width := rowNums[len(rowNums)-1], 0
	for sh.Cells[xlsx.ColumnName(width+1)+"3"].Text != "" {
		width++
	}
	grid := last * width
	filled := map[string]any{}
	for r := 1; r <= last; r++ {
		for col := 1; col <= width; col++ {
			ref := xlsx.ColumnName(col) + strconv.Itoa(r)
			if _, ok := sh.Cells[ref]; ok {
				continue
			}
			if r < 4 {
				filled[ref] = "note"
			} else {
				filled[ref] = 1.0
			}
		}
	}
	if len(filled) == 0 {
		t.Fatal("the sheet has no blank cell, so filling it in proves nothing")
	}
	old := entryImportLimits
	t.Cleanup(func() { entryImportLimits = old })

	entryImportLimits.MaxCells = grid
	wb, _, _ = e.template(t, c, "on_time_pct", 2026)
	e.preview(t, c, e.upload(t, c, edit(t, wb, filled)), "2026-M10")

	entryImportLimits.MaxCells = grid - 1
	got := e.expectError(t, 400, "invalid", c, "GET", "/scorecards/ops/entry/template?metric=on_time_pct&fiscalYear=2026", nil)
	if len(got.Error.Details) != 1 || !strings.Contains(got.Error.Details[0].Message, fmt.Sprintf("would have %d cells when filled in, more than an import from Enter data takes (%d)", grid, grid-1)) {
		t.Errorf("error = %+v, want it to say the filled-in sheet has more cells than an import takes", got.Error)
	}
}

func TestEntryTemplateWithNamesLongerThanACellTakesImportsUnchanged(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	ctx := context.Background()
	long := func(name string) string { return name + strings.Repeat("x", 17<<10) }
	if len(long("")) <= entryImportLimits.MaxCellBytes {
		t.Fatalf("a %d-byte name is not over the %d bytes a cell takes", len(long("")), entryImportLimits.MaxCellBytes)
	}
	if err := e.store.PutOrgUnit(ctx, "t1", domain.OrgUnit{ID: "prod-1", Name: long("Product One"), LevelID: "product", ParentID: "seg-a", SourceKeys: []string{}}); err != nil {
		t.Fatal(err)
	}
	sum := func(key, name string) domain.Measure {
		return domain.Measure{Key: key, Name: name, Unit: "count", OrgAgg: domain.AggSum, TimeAgg: domain.AggSum}
	}
	pub := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	err := e.store.PutVersion(ctx, "t1", domain.MethodologyVersion{
		ID: "v2", ScorecardID: "ops", Name: "v2", Status: domain.VersionPublished, PublishedAt: &pub,
		EffectiveFrom: period.Period{Grain: period.Month, FY: 2026, Index: 1},
		Content: domain.Methodology{
			Measures: []domain.Measure{sum("on_time", long("On time")), sum("committed", "Committed")},
			Metrics: []domain.Metric{{
				Key: "on_time_pct", Name: long("On-time delivery"), Formula: "100 * on_time / committed", Format: domain.FormatNumber1,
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
	c := e.tokens["t1-contributor"]
	e.save(t, wr("on_time", "prod-1", "2026-M10", 7, 0))
	_, raw, _ := e.template(t, c, "on_time_pct", 2026)
	pv := e.preview(t, c, e.upload(t, c, raw), "2026-M10")
	if pv.Counts.Changes != 0 || pv.Counts.Problems != 0 || pv.Counts.Unchanged == 0 {
		t.Errorf("counts = %s, want the saved value unchanged and no changes or problems: %+v", pv.counts(), pv.Problems)
	}
}
