package xlsx

import (
	"bytes"
	"math"
	"strings"
	"testing"
)

func build(t *testing.T, sheets []OutSheet) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := Write(&buf, sheets); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWriteRoundTripsThroughOpen(t *testing.T) {
	b := build(t, []OutSheet{
		{Name: "Data", Rows: [][]any{
			{"Subject", "=SUM(A1:A2)", 1234.5, 7, true, nil, 0.1 + 0.2},
		}},
		{Name: "_meta", Hidden: true, Rows: [][]any{{"format", "1"}}},
	})
	wb := mustOpen(t, b)
	if len(wb.Sheets) != 2 || wb.Sheets[0].Name != "Data" || wb.Sheets[0].Hidden || !wb.Sheets[1].Hidden {
		t.Fatalf("sheets = %+v", wb.Sheets)
	}
	sh := wb.Sheets[0]
	if c := cell(t, sh, "B1"); c.Text != "=SUM(A1:A2)" || c.Formula != "" || c.Number != nil {
		t.Errorf("text that looks like a formula = %+v, want plain text", c)
	}
	if c := cell(t, sh, "C1"); c.Number == nil || *c.Number != 1234.5 {
		t.Errorf("C1 = %+v", c)
	}
	if c := cell(t, sh, "D1"); c.Number == nil || *c.Number != 7 {
		t.Errorf("D1 = %+v", c)
	}
	if c := cell(t, sh, "E1"); c.Text != "TRUE" {
		t.Errorf("E1 = %+v", c)
	}
	if _, ok := sh.Cells["F1"]; ok {
		t.Errorf("nil wrote a cell")
	}
	if c := cell(t, sh, "G1"); c.Number == nil || *c.Number != 0.1+0.2 {
		t.Errorf("G1 = %+v, want the exact float64", c)
	}
	if c := cell(t, wb.Sheets[1], "B1"); c.Text != "1" || c.Number != nil {
		t.Errorf("meta B1 = %+v, want the text 1", c)
	}
}

func TestWriteRoundTripsXMLSpecialText(t *testing.T) {
	texts := []string{`R&D <north> "quoted" 'single'`, "  leading and trailing  ", "a & b\nsecond line", "<c r=\"A1\"/>"}
	row := make([]any, len(texts))
	for i, s := range texts {
		row[i] = s
	}
	const name = `R&D 'Q4' <draft>`
	wb := mustOpen(t, build(t, []OutSheet{{Name: name, Rows: [][]any{row}}}))
	if len(wb.Sheets) != 1 || wb.Sheets[0].Name != name {
		t.Fatalf("sheets = %+v, want one named %q", wb.Sheets, name)
	}
	for i, want := range texts {
		ref := ColumnName(i+1) + "1"
		if c := cell(t, wb.Sheets[0], ref); c.Text != want {
			t.Errorf("%s = %q, want %q", ref, c.Text, want)
		}
	}
}

func TestWriteRefusesWhatExcelRefuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sheets []OutSheet
		want   string
	}{
		{"empty name", []OutSheet{{Name: ""}}, "no name"},
		{"long name", []OutSheet{{Name: strings.Repeat("x", MaxSheetNameRunes+1)}}, "longer than 31"},
		{"bad character", []OutSheet{{Name: "Q2/Q3"}}, "contains one of"},
		{"repeated name", []OutSheet{{Name: "Data"}, {Name: "data"}}, "used twice"},
		{"NaN", []OutSheet{{Name: "Data", Rows: [][]any{{math.NaN()}}}}, "not a finite number"},
		{"infinity", []OutSheet{{Name: "Data", Rows: [][]any{{nil, math.Inf(1)}}}}, "B1"},
		{"unsupported type", []OutSheet{{Name: "Data", Rows: [][]any{{float32(1)}}}}, "unsupported cell type float32"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			err := Write(&buf, tc.sheets)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
	var buf bytes.Buffer
	if err := Write(&buf, []OutSheet{{Name: strings.Repeat("é", MaxSheetNameRunes)}}); err != nil {
		t.Errorf("a 31-character name is refused: %v", err)
	}
}
