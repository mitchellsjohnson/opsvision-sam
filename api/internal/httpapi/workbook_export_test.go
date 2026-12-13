package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"opsvision/internal/xlsx"
)

func (e *testEnv) workbook(t *testing.T, token string, body any) (int, []byte, http.Header) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", e.srv.URL+"/v1/exports/workbook", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, buf.Bytes(), resp.Header
}

func TestWorkbookExportWritesTheSheetsAsGiven(t *testing.T) {
	e := newTestEnv(t)
	body := map[string]any{
		"fileName": "Table 2026-M10",
		"sheets": []any{map[string]any{"name": "Table", "rows": []any{
			[]any{map[string]any{"text": "Metric"}, map[string]any{"text": "Value"}},
			[]any{map[string]any{"text": "=HYPERLINK(\"x\")"}, map[string]any{"number": 12.5}, map[string]any{}},
		}}},
	}
	status, raw, h := e.workbook(t, e.tokens["t1-viewer"], body)
	if status != 200 {
		t.Fatalf("status %d: %s", status, raw)
	}
	if got := h.Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := h.Get("Content-Disposition"); got != `attachment; filename="Table 2026-M10.xlsx"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	wb, err := xlsx.Open(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	sh := wb.Sheets[0]
	if sh.Name != "Table" || sh.Cells["A1"].Text != "Metric" {
		t.Errorf("sheet = %q, A1 = %q", sh.Name, sh.Cells["A1"].Text)
	}
	if c := sh.Cells["A2"]; c.Formula != "" || !strings.HasPrefix(c.Text, "=HYPERLINK") {
		t.Errorf("A2 = %+v, want plain text", c)
	}
	if c := sh.Cells["B2"]; c.Number == nil || *c.Number != 12.5 {
		t.Errorf("B2 = %+v, want 12.5", c)
	}
}

func TestWorkbookExportRefusesWhatExcelWould(t *testing.T) {
	e := newTestEnv(t)
	tok := e.tokens["t1-viewer"]
	sheet := func(name string) any {
		return map[string]any{"name": name, "rows": []any{}}
	}
	long := strings.Repeat("x", 32)
	for name, body := range map[string]any{
		"bad sheet name":  map[string]any{"fileName": "a", "sheets": []any{sheet("a/b")}},
		"long name":       map[string]any{"fileName": "a", "sheets": []any{sheet(long)}},
		"no sheets":       map[string]any{"fileName": "a", "sheets": []any{}},
		"bad file name":   map[string]any{"fileName": "../a", "sheets": []any{sheet("a")}},
		"duplicate names": map[string]any{"fileName": "a", "sheets": []any{sheet("a"), sheet("A")}},
		"long text": map[string]any{"fileName": "a", "sheets": []any{map[string]any{"name": "a", "rows": []any{
			[]any{map[string]any{"text": strings.Repeat("y", maxExportCell+1)}},
		}}}},
	} {
		e.expectError(t, 400, "invalid", tok, "POST", "/exports/workbook", body)
		_ = name
	}
	if status, _, _ := e.workbook(t, "", map[string]any{"fileName": "a", "sheets": []any{sheet("a")}}); status != 401 {
		t.Errorf("no token: status %d, want 401", status)
	}
}
