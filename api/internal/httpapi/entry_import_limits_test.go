package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"opsvision/internal/objects"
	"opsvision/internal/xlsx"
	"opsvision/internal/xlsx/xlsxtest"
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
				cells[fmt.Sprintf("%s%d", xlsx.ColumnName(col), row)] = 1.0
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
		want := "Cell " + wb.Sheets[0].Name + "!C4 holds more text than an import from Enter data takes. Shorten it and choose the file again."
		if got.Error.Message != want {
			t.Errorf("message = %q, want %q", got.Error.Message, want)
		}
	})

	t.Run("a long cell on a sheet with a long name", func(t *testing.T) {
		long := strings.Repeat("S", 3*xlsx.EchoRunes)
		file := rewritePart(t, edit(t, wb, map[string]any{"C4": strings.Repeat("x", 20<<10)}), "xl/workbook.xml", func(s string) string {
			return strings.Replace(s, `name="`+wb.Sheets[0].Name+`"`, `name="`+long+`"`, 1)
		})
		id := e.upload(t, c, file)
		got := e.expectError(t, 400, "invalid", c, "POST", "/scorecards/ops/entry/imports/"+id+"/preview", map[string]string{"period": "2026-M10"})
		want := "Cell " + strings.Repeat("S", xlsx.EchoRunes) + "…!C4 holds more text than an import from Enter data takes. Shorten it and choose the file again."
		if got.Error.Message != want {
			t.Errorf("message = %q, want %q", got.Error.Message, want)
		}
	})

	t.Run("a file the reader refuses for what it quotes", func(t *testing.T) {
		bad := strings.Repeat("Q", 100<<10)
		file := rewritePart(t, edit(t, wb, nil), "xl/worksheets/sheet1.xml", func(s string) string {
			return strings.Replace(s, `<c r="`, `<c r="`+bad, 1)
		})
		id := e.upload(t, c, file)
		got := e.expectError(t, 400, "invalid", c, "POST", "/scorecards/ops/entry/imports/"+id+"/preview", map[string]string{"period": "2026-M10"})
		if n := utf8.RuneCountInString(got.Error.Message); n > entryReaderErrorRunes+1 || !strings.Contains(got.Error.Message, "invalid cell reference") {
			t.Errorf("message of %d runes = %.80q…, want the reader's cut to %d", n, got.Error.Message, entryReaderErrorRunes)
		}
	})
}

// rewritePart is the xlsx file data with the part name replaced by what
// change makes of it.
func rewritePart(t *testing.T, data []byte, name string, change func(string) string) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	found := false
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == name {
			b, found = []byte(change(string(b))), true
		}
		w, err := zw.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatalf("the file has no part %s", name)
	}
	return buf.Bytes()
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
	if _, err := readWorkbook(context.Background(), objs, "k", xlsx.DefaultLimits(), error.Error); err != nil {
		t.Errorf("Admin > Import no longer reads 150,000 cells: %v", err)
	}
	if _, err := readWorkbook(context.Background(), objs, "k", entryImportLimits, entryReadRefusal); err == nil {
		t.Error("Enter data read 150,000 cells in one sheet")
	}
}
