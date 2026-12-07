package httpapi

import (
	"context"
	"fmt"
	"opsvision/internal/objects"
	"opsvision/internal/xlsx/xlsxtest"
	"strings"
	"testing"
)

func TestEntryImportOpensWorkbooksWithinTheEnterDataLimits(t *testing.T) {
	e := newTestEnv(t)
	seedEntry(t, e)
	c := e.tokens["t1-contributor"]
	wb, _, _ := e.template(t, c, "on_time_pct", 2026)

	t.Run("a sheet with far more cells than any template", func(t *testing.T) {
		cells := map[string]any{}
		for row := 6; row < 1006; row++ {
			for col := 3; col < 153; col++ {
				cells[fmt.Sprintf("%s%d", columnLetters(col), row)] = 1.0
			}
		}
		id := e.upload(t, c, edit(t, wb, cells))
		got := e.expectError(t, 400, "invalid", c, "POST", "/scorecards/ops/entry/imports/"+id+"/preview", map[string]string{"period": "2026-M10"})
		if got.Error.Message != entryWorkbookTooLarge {
			t.Errorf("message = %q, want the Enter data one", got.Error.Message)
		}
	})

	t.Run("a cell with far more text than a value needs", func(t *testing.T) {
		id := e.upload(t, c, edit(t, wb, map[string]any{"C4": strings.Repeat("x", 20<<10)}))
		got := e.expectError(t, 400, "invalid", c, "POST", "/scorecards/ops/entry/imports/"+id+"/preview", map[string]string{"period": "2026-M10"})
		if got.Error.Message != entryWorkbookTooLarge {
			t.Errorf("message = %q, want the Enter data one", got.Error.Message)
		}
	})
}

func TestOnlyEnterDataReadsWorkbooksWithTighterLimits(t *testing.T) {
	rows := make([][]any, 1000)
	for r := range rows {
		rows[r] = make([]any, 150)
		for c := range rows[r] {
			rows[r][c] = 1.0
		}
	}
	data := xlsxtest.Build(t, []xlsxtest.Sheet{{Name: "Big", Rows: rows}})
	objs := objects.NewMem("http://objects.test", objects.Signer(testSecret))
	if err := objs.Put(context.Background(), "k", objects.ContentTypeXLSX, data); err != nil {
		t.Fatal(err)
	}
	if _, err := readWorkbook(context.Background(), objs, "k"); err != nil {
		t.Errorf("Admin > Import no longer reads 150,000 cells: %v", err)
	}
	if _, err := readEntryWorkbook(context.Background(), objs, "k"); err == nil {
		t.Error("Enter data read 150,000 cells in one sheet")
	}
}
