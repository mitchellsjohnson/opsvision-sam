package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"opsvision/internal/auth"
	"opsvision/internal/domain"
	"opsvision/internal/entryimport"
	"opsvision/internal/legacy"
	"opsvision/internal/period"
	"opsvision/internal/xlsx"
	"opsvision/internal/xlsx/xlsxtest"
)

func (e *testEnv) rawPreview(t *testing.T, token, id string) (int, []byte) {
	t.Helper()
	return e.call(t, token, "POST", "/scorecards/ops/entry/imports/"+id+"/preview", map[string]string{"period": "2026-M10"})
}

func (e *testEnv) planSize(t *testing.T, importID string) int64 {
	t.Helper()
	rc, n, err := e.objs.Get(context.Background(), entryPlanKey("t1", importID))
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	return n
}

func TestEntryImportBoundsTheTextItEchoes(t *testing.T) {
	const textBytes = 10 << 10
	const room = 32 << 10
	huge := strings.Repeat("x", textBytes)

	t.Run("one-metric sheet", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		c := e.tokens["t1-contributor"]
		wb, _, _ := e.template(t, c, "on_time_pct", 2026)
		cells := map[string]any{}
		for col := 3; col <= 26; col++ {
			for row := 4; row <= 5; row++ {
				cells[fmt.Sprintf("%s%d", xlsx.ColumnName(col), row)] = huge
			}
		}
		id := e.upload(t, c, edit(t, wb, cells))
		status, raw := e.rawPreview(t, c, id)
		if status != 200 {
			t.Fatalf("preview: status %d: %.200s", status, raw)
		}
		if len(raw) > room {
			t.Errorf("48 unreadable cells of %d KiB each gave a %d KiB preview, want at most %d KiB", textBytes>>10, len(raw)>>10, room>>10)
		}
		if n := e.planSize(t, id); n > room {
			t.Errorf("the stored plan is %d KiB, want at most %d KiB", n>>10, room>>10)
		}
	})

	t.Run("legacy workbook", func(t *testing.T) {
		e := newTestEnv(t)
		seedEntry(t, e)
		e.putTemplate(t, e.tokens["t1-admin"], templateJSON{ID: "ops-workbook", Name: "Operations workbook", Profile: "legacy_workbook", Body: tplBody(t, legacyEntryTemplate)})
		c := e.tokens["t1-contributor"]
		bad := huge + " 1" // text with a digit is not read as a reason for NA
		data := xlsxtest.Build(t, []xlsxtest.Sheet{
			{Name: "FY2025", Rows: [][]any{{"Metric", "Oct"}, {"Product One", bad}}},
			{Name: "FY2026", Rows: [][]any{{"Metric", "Sep", "Oct"},
				{"Product One", bad, bad}, {"Product Three", nil, bad}, {"Product One defects", nil, bad}, {"Product Two", bad, bad}}},
		})
		id := e.upload(t, c, data)
		status, raw := e.rawPreview(t, c, id)
		if status != 200 {
			t.Fatalf("preview: status %d: %.200s", status, raw)
		}
		if len(raw) > room {
			t.Errorf("unreadable cells of %d KiB each gave a %d KiB preview, want at most %d KiB", textBytes>>10, len(raw)>>10, room>>10)
		}
		if n := e.planSize(t, id); n > room {
			t.Errorf("the stored plan is %d KiB, want at most %d KiB", n>>10, room>>10)
		}
	})
}

func TestEntryImportCountsEveryProblemButKeepsOnlySome(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	c := e.tokens["t1-contributor"]
	wb, _, _ := e.template(t, c, "on_time_pct", 2026)
	cells := map[string]any{}
	const rows, cols = 300, 24
	for row := 6; row < 6+rows; row++ {
		cells[fmt.Sprintf("B%d", row)] = "prod-1"
		for col := 3; col < 3+cols; col++ {
			cells[fmt.Sprintf("%s%d", xlsx.ColumnName(col), row)] = "oops"
		}
	}
	id := e.upload(t, c, edit(t, wb, cells))
	pv := e.preview(t, c, id, "2026-M10")
	if want := rows * cols; pv.Counts.Problems != want {
		t.Errorf("counts.problems = %d, want every one of the %d unreadable cells", pv.Counts.Problems, want)
	}
	if len(pv.Problems) != maxEntryPreviewList {
		t.Errorf("%d problems listed, want %d", len(pv.Problems), maxEntryPreviewList)
	}
	if n := e.planSize(t, id); n > 64<<10 {
		t.Errorf("the stored plan of %d problems is %d KiB, want at most 64 KiB", rows*cols, n>>10)
	}
	if n := e.apply(t, c, pv); n != 0 {
		t.Errorf("written = %d, want 0", n)
	}
}

func TestLegacyOriginsCutAWorkbookSheetNameThatOnlyMatchesAfterTrimming(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	e.putTemplate(t, e.tokens["t1-admin"], templateJSON{ID: "ops-workbook", Name: "Operations workbook", Profile: "legacy_workbook", Body: tplBody(t, legacyEntryTemplate)})
	ctx := context.Background()
	tenant, err := e.store.GetTenant(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	wb := openedLegacyWorkbook(t)
	for i := range wb.Sheets {
		wb.Sheets[i].Name = strings.Repeat(" ", 1<<20) + wb.Sheets[i].Name
	}
	offer, err := e.api.readOffer(ctx, auth.Principal{Tenant: &tenant, UserID: "u-t1-contributor"}, "ops", wb)
	if err != nil {
		t.Fatal(err)
	}
	if len(offer.Cells) == 0 {
		t.Fatal("the workbook offered nothing")
	}
	for _, c := range offer.Cells {
		if len(c.Origin) > 128 {
			t.Fatalf("origin of a cell is %d bytes: %.60q", len(c.Origin), c.Origin)
		}
	}
	for _, p := range offer.Problems.Kept {
		if len(p.Origin) > 128 {
			t.Fatalf("origin of a problem is %d bytes: %.60q", len(p.Origin), p.Origin)
		}
	}
}

func openedLegacyWorkbook(t *testing.T) *xlsx.Workbook {
	t.Helper()
	data := legacyEntryWorkbook(t)
	wb, err := xlsx.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return wb
}

func TestEntryImportCountsEveryLegacyProblemButKeepsOnlySome(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	e.putTemplate(t, e.tokens["t1-admin"], templateJSON{ID: "ops-workbook", Name: "Operations workbook", Profile: "legacy_workbook", Body: tplBody(t, legacyEntryTemplate)})
	c := e.tokens["t1-contributor"]
	const rows = 300
	fy26 := [][]any{{"Metric", "Sep", "Oct"}}
	for i := 0; i < rows; i++ {
		fy26 = append(fy26, []any{"Product Two", "about 1", "about 2"})
	}
	data := xlsxtest.Build(t, []xlsxtest.Sheet{{Name: "FY2025", Rows: [][]any{{"Metric", "Oct"}}}, {Name: "FY2026", Rows: fy26}})
	pv := e.preview(t, c, e.upload(t, c, data), "2026-M10")
	// Each row's two cells are unreadable, and the template's other four rows
	// are not in the file.
	if want := 2*rows + 4; pv.Counts.Problems != want {
		t.Errorf("counts.problems = %d, want %d", pv.Counts.Problems, want)
	}
	if len(pv.Problems) != maxEntryPreviewList {
		t.Errorf("%d problems listed, want %d", len(pv.Problems), maxEntryPreviewList)
	}
}

// The widest sheet a meta sheet may describe, for as many subjects as fit
// in the cell limit, with every value the longest reason an import takes.
func TestEntryImportAppliesTheWidestSheetOfLongReasons(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	ctx := context.Background()
	const units = 320
	l := entryimport.Layout{ScorecardID: "ops", MetricKey: "on_time_pct", MetricName: "On-time delivery", VersionID: "v1", FiscalYear: 2026,
		Values: map[entryimport.Key]entryimport.Reading{}}
	for i := 0; i < units; i++ {
		id := fmt.Sprintf("wide-%03d", i)
		if err := e.store.PutOrgUnit(ctx, "t1", domain.OrgUnit{ID: id, Name: id, LevelID: "product", ParentID: "seg-a", SourceKeys: []string{}}); err != nil {
			t.Fatal(err)
		}
		l.Rows = append(l.Rows, entryimport.RowSubject{ID: id, Name: id})
	}
	oct := period.Period{Grain: period.Month, FY: 2026, Index: 10}
	for fy := 2026; len(l.Columns) < entryimport.MaxColumns; fy-- {
		for _, g := range []struct {
			grain period.Grain
			n     int
		}{{period.Month, 12}, {period.Quarter, 4}} {
			for i := 1; i <= g.n && len(l.Columns) < entryimport.MaxColumns; i++ {
				for _, m := range []string{"on_time", "committed"} {
					if len(l.Columns) < entryimport.MaxColumns {
						l.Columns = append(l.Columns, entryimport.Column{Measure: m, MeasureName: m, Period: period.Period{Grain: g.grain, FY: fy, Index: i}, Label: "x"})
					}
				}
			}
		}
	}
	reason := entryimport.NA(strings.Repeat("<", entryimport.MaxNAReasonRunes))
	for _, s := range l.Rows {
		for _, c := range l.Columns {
			l.Values[entryimport.Key{Measure: c.Measure, Subject: s.ID, Period: c.Period}] = reason
		}
	}
	var buf bytes.Buffer
	if err := xlsx.Write(&buf, entryimport.BuildSheet(l)); err != nil {
		t.Fatal(err)
	}
	c := e.tokens["t1-contributor"]
	pv := e.preview(t, c, e.upload(t, c, buf.Bytes()), oct.String())
	if pv.Counts.Changes != 2*units || pv.Counts.Problems != 0 || pv.Counts.OtherMonths+pv.Counts.Skipped != (len(l.Columns)-2)*units {
		t.Fatalf("preview counts = %s, want %d changes and every other cell listed", pv.counts(), 2*units)
	}
	if n := e.planSize(t, pv.ImportID); n > 2<<20 {
		t.Errorf("the stored plan is %d KiB, want at most 2 MiB", n>>10)
	}
	if n := e.apply(t, c, pv); n != 2*units {
		t.Errorf("written = %d, want %d", n, 2*units)
	}
}

func TestALegacyWorkbookKeepsAsManyProblemsAsAPreviewLists(t *testing.T) {
	if legacy.MaxValueFindings != entryimport.MaxKept {
		t.Errorf("legacy keeps %d findings, but a preview lists %d problems", legacy.MaxValueFindings, entryimport.MaxKept)
	}
}
