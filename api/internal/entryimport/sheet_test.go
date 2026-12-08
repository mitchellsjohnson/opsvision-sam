package entryimport

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"opsvision/internal/period"
	"opsvision/internal/xlsx"
)

func month(i int) period.Period { return period.Period{Grain: period.Month, FY: 2026, Index: i} }

func layout() Layout {
	return Layout{
		ScorecardID: "ops", MetricKey: "on_time_pct", MetricName: "On-time delivery: products/apps", VersionID: "v1", FiscalYear: 2026,
		Columns: []Column{
			{Measure: "on_time", MeasureName: "On time", Period: month(1), Label: "Jan 2026"},
			{Measure: "on_time", MeasureName: "On time", Period: month(2), Label: "Feb 2026"},
			{Measure: "committed", MeasureName: "Committed", Period: month(1), Label: "Jan 2026"},
			{Measure: "committed", MeasureName: "Committed", Period: month(2), Label: "Feb 2026"},
		},
		Rows: []RowSubject{{ID: "prod-1", Name: "Product One"}, {ID: "prod-2", Name: "Product Two"}},
		Values: map[Key]Reading{
			key("on_time", "prod-1", month(1)):   Number(0.1 + 0.2),
			key("committed", "prod-1", month(1)): Number(1234567.5),
			key("on_time", "prod-2", month(2)):   NA("Outage"),
		},
	}
}

func roundTrip(t *testing.T, sheets []xlsx.OutSheet) *xlsx.Workbook {
	t.Helper()
	var buf bytes.Buffer
	if err := xlsx.Write(&buf, sheets); err != nil {
		t.Fatal(err)
	}
	wb, err := xlsx.Open(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return wb
}

func TestSheetRoundTripKeepsAMultiLineNAReason(t *testing.T) {
	l := layout()
	k := key("on_time", "prod-2", month(2))
	l.Values = map[Key]Reading{k: NA("Outage\nback in March")}
	o, err := ParseSheet(roundTrip(t, BuildSheet(l)), "ops")
	if err != nil {
		t.Fatal(err)
	}
	if o.Problems.Total != 0 || len(o.Cells) != 1 || o.Cells[0].Key != k || o.Cells[0].Reading != l.Values[k] {
		t.Errorf("offer = %+v, want the two-line reason back", o)
	}
}

func TestSheetRoundTripOffersThePrefilledValues(t *testing.T) {
	wb := roundTrip(t, BuildSheet(layout()))
	if !IsMetricSheet(wb) {
		t.Fatal("the built workbook is not recognized")
	}
	if len(wb.Sheets) != 2 || wb.Sheets[0].Name != "On-time delivery- products-apps" || wb.Sheets[0].Hidden || wb.Sheets[1].Name != MetaSheet || !wb.Sheets[1].Hidden {
		t.Fatalf("sheets = %q hidden %v, %q hidden %v", wb.Sheets[0].Name, wb.Sheets[0].Hidden, wb.Sheets[1].Name, wb.Sheets[1].Hidden)
	}
	data := wb.Sheets[0]
	for ref, want := range map[string]string{"A3": "Subject", "B3": "ID (do not edit)", "C2": "On time", "E2": "Committed", "C3": "Jan 2026", "F3": "Feb 2026", "A4": "Product One", "B5": "prod-2", "D5": "NA: Outage"} {
		if got := data.Cells[ref].Text; got != want {
			t.Errorf("%s = %q, want %q", ref, got, want)
		}
	}

	o, err := ParseSheet(wb, "ops")
	if err != nil {
		t.Fatal(err)
	}
	if o.Format != FormatMetricSheet || o.Problems.Total != 0 {
		t.Fatalf("offer = %+v", o)
	}
	got := map[Key]Reading{}
	for _, c := range o.Cells {
		got[c.Key] = c.Reading
	}
	want := layout().Values
	if len(got) != len(want) {
		t.Fatalf("cells = %+v, want %+v", o.Cells, want)
	}
	for k, r := range want {
		if got[k] != r {
			t.Errorf("%+v = %+v, want %+v", k, got[k], r)
		}
	}
	if o.Cells[0].Origin != data.Name+"!C4" {
		t.Errorf("first origin = %q", o.Cells[0].Origin)
	}
}

func edited(t *testing.T, rows ...[]any) *xlsx.Workbook {
	t.Helper()
	sheets := BuildSheet(layout())
	sheets[0].Rows = append(sheets[0].Rows[:3], rows...)
	return roundTrip(t, sheets)
}

func TestParseSheetReadsWhatPeopleType(t *testing.T) {
	wb := edited(t,
		[]any{"Renamed row", "prod-2", "1,234.5", " n/a ", "NA - holiday", "N/A: "},
		[]any{"Product One", "prod-1", "-.5", "12,34", "ten", nil},
		[]any{"", "", 7.0},
		[]any{"", "", "   "},
	)
	o, err := ParseSheet(wb, "ops")
	if err != nil {
		t.Fatal(err)
	}
	type got struct {
		key     Key
		reading Reading
	}
	var cells []got
	for _, c := range o.Cells {
		cells = append(cells, got{c.Key, c.Reading})
	}
	want := []got{
		{key("on_time", "prod-2", month(1)), Number(1234.5)},
		{key("on_time", "prod-2", month(2)), NA("")},
		{key("committed", "prod-2", month(1)), NA("holiday")},
		{key("committed", "prod-2", month(2)), NA("")},
		{key("on_time", "prod-1", month(1)), Number(-0.5)},
	}
	if len(cells) != len(want) {
		t.Fatalf("cells = %+v\nwant %+v", cells, want)
	}
	for i := range want {
		if cells[i] != want[i] {
			t.Errorf("cell %d = %+v, want %+v", i, cells[i], want[i])
		}
	}
	name := wb.Sheets[0].Name
	wantProblems := []Problem{
		{Origin: name + "!D5", Message: `cannot read "12,34" as a number or NA`},
		{Origin: name + "!E5", Message: `cannot read "ten" as a number or NA`},
		{Origin: name + "!B6", Message: "row 6 has values but no subject ID"},
	}
	if len(o.Problems.Kept) != len(wantProblems) || o.Problems.Total != len(wantProblems) {
		t.Fatalf("problems = %+v", o.Problems)
	}
	for i := range wantProblems {
		if o.Problems.Kept[i] != wantProblems[i] {
			t.Errorf("problem %d = %+v, want %+v", i, o.Problems.Kept[i], wantProblems[i])
		}
	}
}

func TestParseSheetRefusesAnUnusableMetaSheet(t *testing.T) {
	if _, err := ParseSheet(roundTrip(t, BuildSheet(layout())), "other"); !errors.Is(err, ErrOtherScorecard) {
		t.Errorf("another scorecard: err = %v", err)
	}
	if _, err := ParseSheet(roundTrip(t, []xlsx.OutSheet{{Name: "Data"}}), "ops"); err == nil {
		t.Error("a workbook without the meta sheet parsed")
	}
	for _, tc := range []struct {
		name string
		edit func([][]any) [][]any
		want string
	}{
		{"format", func(m [][]any) [][]any { m[0][1] = "9"; return m }, "format is not supported"},
		{"data sheet", func(m [][]any) [][]any { m[5][1] = "Gone"; return m }, `"Gone" is missing`},
		{"first row", func(m [][]any) [][]any { m[7][1] = "zero"; return m }, "where the data starts"},
		{"column", func(m [][]any) [][]any { m[8][3] = "someday"; return m }, "does not describe a column"},
		{"column past the last one", func(m [][]any) [][]any { m[8][1] = "XFE"; return m }, "does not describe a column"},
		{"subject ID column past the last one", func(m [][]any) [][]any { m[6][1] = "XFE"; return m }, "where the data starts"},
		{"repeated column", func(m [][]any) [][]any { m[9][1] = m[8][1]; return m }, "names column C twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sheets := BuildSheet(layout())
			sheets[1].Rows = tc.edit(sheets[1].Rows)
			_, err := ParseSheet(roundTrip(t, sheets), "ops")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestDataSheetName(t *testing.T) {
	for in, want := range map[string]string{
		"Uptime":                      "Uptime",
		"  ":                          "Data",
		"_OPSVISION_META":             "Data",
		strings.Repeat("abcdefgh", 5): "abcdefghabcdefghabcdefghabcdefg",
	} {
		if got := dataSheetName(in); got != want {
			t.Errorf("dataSheetName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSheetSaysOnlyTheMonthSelectedIsSaved(t *testing.T) {
	title, _ := BuildSheet(layout())[0].Rows[0][0].(string)
	const want = "An import saves only the month selected on Enter data and lists differences in other months without saving them."
	if !strings.Contains(title, want) {
		t.Errorf("instruction row = %q, want it to say %q", title, want)
	}
}
