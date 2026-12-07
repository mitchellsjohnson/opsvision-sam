package legacy

import (
	"strings"
	"testing"

	"opsvision/internal/changeset"
	"opsvision/internal/period"
	"opsvision/internal/xlsx"
)

func TestParseValuesReadsOnlyValuesWithTheirCells(t *testing.T) {
	wb := openSheets(t, sampleSheets())
	vals := ParseValues(wb, sampleTemplate(), sampleBase(t))

	type at struct {
		measure, subject string
		p                period.Period
	}
	got := map[at]ValueCell{}
	for _, c := range vals.Cells {
		got[at{c.Write.Point.MeasureKey, c.Write.Point.SubjectID, c.Write.Point.Period}] = c
	}
	for _, tc := range []struct {
		key       at
		sheet     string
		ref       string
		value     float64
		naContain string
	}{
		{at{"epics_done", "north", mon(1)}, "Scorecard", "F3", 48, ""},
		{at{"epics_total", "north", mon(1)}, "Scorecard", "F3", 66, ""},
		{at{"epics_done", "south", mon(3)}, "Scorecard", "H4", 10, ""},
	} {
		c, ok := got[tc.key]
		if !ok {
			t.Errorf("no value for %+v; findings %+v", tc.key, vals.Findings)
			continue
		}
		if c.Sheet != tc.sheet || c.Ref != tc.ref {
			t.Errorf("%+v came from %s!%s, want %s!%s", tc.key, c.Sheet, c.Ref, tc.sheet, tc.ref)
		}
		dp := c.Write.Point
		switch {
		case tc.naContain != "":
			if dp.Value != nil || !strings.Contains(dp.NAReason, tc.naContain) {
				t.Errorf("%+v = %+v, want not available", tc.key, dp)
			}
		case dp.Value == nil || *dp.Value != tc.value:
			t.Errorf("%+v = %v, want %v", tc.key, dp.Value, tc.value)
		}
	}

	full := ParseWorkbook(wb, sampleTemplate(), sampleBase(t))
	if len(full.VersionText) == 0 {
		t.Fatal("the sample has methodology text, so the comparison below proves nothing")
	}
	if len(vals.Cells) != len(full.Data) {
		t.Errorf("%d values, want the %d data writes the full parse makes", len(vals.Cells), len(full.Data))
	}
	for _, f := range vals.Findings {
		if f.Sheet == "Methodology" || strings.Contains(f.Message, "methodology computes") || strings.Contains(f.Message, "comment") {
			t.Errorf("finding %+v is not about reading a value", f)
		}
	}
}

func TestParseValuesKeepsCellProblemsToTheirCells(t *testing.T) {
	sheets := sampleSheets()
	sheets[0].Rows[2][5] = "no data this month"
	vals := ParseValues(openSheets(t, sheets[:1]), sampleTemplate(), sampleBase(t))
	var na, h6 int
	for _, c := range vals.Cells {
		dp := c.Write.Point
		switch c.Ref {
		case "F3":
			if dp.Value != nil || dp.NAReason != "no data this month" {
				t.Errorf("F3 wrote %+v, want not available with the cell's text", dp)
			}
			na++
		case "H6":
			h6++
		}
	}
	if na != 2 {
		t.Errorf("F3 wrote %d points, want both measures of the ratio", na)
	}
	if h6 != 0 {
		t.Errorf("the unreadable #N/A in H6 wrote %d points", h6)
	}
	found := false
	for _, f := range vals.Findings {
		if f.Sheet == "Scorecard" && f.Cell == "H6" && f.Severity == changeset.SeverityWarn {
			found = true
		}
	}
	if !found {
		t.Errorf("findings = %+v, want a warning at Scorecard!H6", vals.Findings)
	}
	// 12 mapped cells of two measures each, less the unreadable one.
	if len(vals.Cells) != 22 {
		t.Errorf("%d values, want 22: the readable cells around a problem are still read", len(vals.Cells))
	}
}

func TestTemplateCovers(t *testing.T) {
	tpl := sampleTemplate()
	if !tpl.Covers(openSheets(t, sampleSheets())) {
		t.Error("the sample workbook is not covered by its template")
	}
	if !tpl.Covers(&xlsx.Workbook{Sheets: []xlsx.Sheet{{Name: " scorecard "}}}) {
		t.Error("sheet names should match the way the parser matches them")
	}
	if tpl.Covers(&xlsx.Workbook{Sheets: []xlsx.Sheet{{Name: "Methodology"}}}) {
		t.Error("a workbook without the data sheet is covered")
	}
	if (Template{}).Covers(&xlsx.Workbook{Sheets: []xlsx.Sheet{{Name: "Scorecard"}}}) {
		t.Error("a template with no sheets covers a workbook")
	}
}
