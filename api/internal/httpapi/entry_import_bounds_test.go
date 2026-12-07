package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"opsvision/internal/auth"
	"opsvision/internal/xlsx"
	"opsvision/internal/xlsx/xlsxtest"
	"strings"
	"testing"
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
				cells[fmt.Sprintf("%s%d", columnLetters(col), row)] = huge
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
			cells[fmt.Sprintf("%s%d", columnLetters(col), row)] = "oops"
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
	if pv.Counts.Problems < 2*rows {
		t.Errorf("counts.problems = %d, want at least the %d unreadable cells", pv.Counts.Problems, 2*rows)
	}
	if len(pv.Problems) != maxEntryPreviewList {
		t.Errorf("%d problems listed, want %d", len(pv.Problems), maxEntryPreviewList)
	}
}
