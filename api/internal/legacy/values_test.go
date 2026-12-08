package legacy

import (
	"runtime"
	"strconv"
	"strings"
	"testing"

	"opsvision/internal/changeset"
	"opsvision/internal/domain"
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
		if want := tc.sheet + "!" + tc.ref; c.Origin != want {
			t.Errorf("%+v came from %s, want %s", tc.key, c.Origin, want)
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
		switch c.Origin {
		case "Scorecard!F3":
			if dp.Value != nil || dp.NAReason != "no data this month" {
				t.Errorf("F3 wrote %+v, want not available with the cell's text", dp)
			}
			na++
		case "Scorecard!H6":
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

func TestParseValuesQuotesWorkbookTextWithinTheEchoLimit(t *testing.T) {
	bad := strings.Repeat("x", 900) + " 1"
	sheets := sampleSheets()
	sheets[0].Rows[2][5] = bad
	sheets[0].Rows[3][0] = bad

	quoted := func(fs []changeset.Finding) (long, short int) {
		for _, f := range fs {
			if f.Severity == changeset.SeverityInfo || !strings.Contains(f.Message, "xxxx") {
				continue
			}
			long += len(f.Message) + len(f.Sheet) + len(f.Cell)
			short++
		}
		return
	}

	vals := ParseValues(openSheets(t, sheets[:1]), sampleTemplate(), sampleBase(t))
	size, n := quoted(vals.Findings)
	if n == 0 {
		t.Fatalf("no finding quotes the bad cell: %+v", vals.Findings)
	}
	if size > n*400 {
		t.Errorf("%d findings that quote the cell are %d bytes together, want at most %d", n, size, n*400)
	}
	explained := false
	for _, f := range vals.Findings {
		if strings.Contains(f.Message, "xxxx") && !strings.Contains(f.Message, "…") {
			t.Errorf("finding %q quotes the text without marking the cut", f.Message)
		}
		explained = explained || strings.HasSuffix(f.Message, "but the text is not in a known format")
	}
	if !explained {
		t.Errorf("no finding keeps the converter's whole explanation: %+v", vals.Findings)
	}

	whole := ParseWorkbook(openSheets(t, sheets[:1]), sampleTemplate(), sampleBase(t))
	if size, _ := quoted(whole.Findings); size < 900 {
		t.Errorf("Admin > Import findings are %d bytes; they were not meant to change", size)
	}
}

func TestParseValuesRefusesACellLongerThanAnyValueUnread(t *testing.T) {
	sheets := sampleSheets()
	sheets[0].Rows[2][5] = "48|66 | 73% | Y " + strings.Repeat("x", maxValueCellBytes)
	wb := openSheets(t, sheets[:1])

	var at []changeset.Finding
	for _, f := range ParseValues(wb, sampleTemplate(), sampleBase(t)).Findings {
		if f.Cell == "F3" {
			at = append(at, f)
		}
	}
	want := "Scorecard!F3: the cell holds more than 1024 bytes of text, more than any value: not imported"
	if len(at) != 1 || at[0].Message != want || at[0].Severity != changeset.SeverityError {
		t.Errorf("findings at F3 = %+v, want one error %q", at, want)
	}

	for _, f := range ParseWorkbook(wb, sampleTemplate(), sampleBase(t)).Findings {
		if f.Cell == "F3" && strings.Contains(f.Message, "more than any value") {
			t.Errorf("Admin > Import refused the long cell unread: %+v", f)
		}
	}
}

func TestParseValuesKeepsTheFirstFindingsAndCountsAll(t *testing.T) {
	base := ParseValues(openSheets(t, sampleSheets()[:1]), sampleTemplate(), sampleBase(t))
	sheets := sampleSheets()
	const repeats = 300
	southUptime := sheets[0].Rows[6]
	for i := 0; i < repeats; i++ {
		sheets[0].Rows = append(sheets[0].Rows, southUptime)
	}
	vals := ParseValues(openSheets(t, sheets[:1]), sampleTemplate(), sampleBase(t))
	// Each repeat writes two measures in each of three months again.
	if want := base.FindingsTotal + repeats*3*2; vals.FindingsTotal != want {
		t.Errorf("%d findings counted, want %d", vals.FindingsTotal, want)
	}
	if len(vals.Findings) != MaxValueFindings {
		t.Errorf("%d findings kept, want %d", len(vals.Findings), MaxValueFindings)
	}
	for _, f := range vals.Findings {
		if f.Severity == changeset.SeverityInfo {
			t.Errorf("info finding kept: %+v", f)
		}
	}
}

func TestDataSheetFindsEachRowWithOneLookup(t *testing.T) {
	tpl := sampleTemplate()
	const unmapped, sheetRows = 200, 2000
	for i := 0; i < unmapped; i++ {
		tpl.Rows = append(tpl.Rows, RowMap{Sheet: "Scorecard", Label: "Never there " + strconv.Itoa(i), Metric: "uptime", Subject: "north", Convert: "uptime_percent",
			Measures: map[string]string{"down": "seconds_down", "period": "seconds_in_period"}})
	}
	sheets := sampleSheets()
	for i := 0; i < sheetRows; i++ {
		sheets[0].Rows = append(sheets[0].Rows, scRow("Other row "+strconv.Itoa(i), nil, nil, nil, nil, nil))
	}
	wb, in := openSheets(t, sheets[:1]), sampleBase(t)
	// Each sheet row costs its own label's normalization; a scan of every
	// template row for each sheet row costs about 2,000 x 200 x 8.
	allocs := testing.AllocsPerRun(2, func() { ParseValues(wb, tpl, in) })
	if limit := float64(20*sheetRows + 50*len(tpl.Rows)); allocs > limit {
		t.Errorf("ParseValues made %.0f allocations for %d sheet rows and %d template rows, want at most %.0f", allocs, sheetRows, len(tpl.Rows), limit)
	}
}

func TestDataSheetPrefersTheMappingScopedToTheSection(t *testing.T) {
	tpl := sampleTemplate()
	unscoped := RowMap{Sheet: "Scorecard", Label: "south  SEGMENT", Metric: "uptime", Subject: "north", Convert: "uptime_percent",
		Measures: map[string]string{"down": "seconds_down", "period": "seconds_in_period"}}
	tpl.Rows = append([]RowMap{unscoped}, tpl.Rows...)
	vals := ParseValues(openSheets(t, sampleSheets()[:1]), tpl, sampleBase(t))
	if len(vals.Cells) == 0 {
		t.Fatalf("no values; findings %+v", vals.Findings)
	}
	subjects := map[string]string{}
	for _, c := range vals.Cells {
		subjects[c.Origin] = c.Write.Point.SubjectID
	}
	if subjects["Scorecard!F4"] != "south" || subjects["Scorecard!F7"] != "south" {
		t.Errorf("subjects by cell = %v, want south for F4 and F7: a mapping scoped to the section wins over an earlier unscoped one", subjects)
	}
}

func TestParseValuesRaisesNoFindingForTheYTDColumn(t *testing.T) {
	base := baseInput(t, versions(allMeasures, []domain.Metric{valueMetric("m")}))
	meas := map[string]string{"value": "val"}
	tpl := dataTemplate(row("Note", "m", "north", "value", meas), row("Long", "m", "south", "value", meas))
	wb := openSheets(t, dataSheet(
		[]any{"Note", "10", "20", nil, "about 30 so far"},
		[]any{"Long", "10", "20", nil, "30 " + strings.Repeat("x", 2*maxValueCellBytes)},
	))
	noYTD := dataTemplate(tpl.Rows...)
	noYTD.Sheets[0].YTDColumn = ""

	without := ParseValues(wb, noYTD, base)
	vals := ParseValues(wb, tpl, base)
	if vals.FindingsTotal != without.FindingsTotal || len(vals.Cells) != len(without.Cells) {
		t.Errorf("with a YTD column: %d findings and %d values, want the %d and %d without one; findings %+v",
			vals.FindingsTotal, len(vals.Cells), without.FindingsTotal, len(without.Cells), vals.Findings)
	}
	for _, f := range vals.Findings {
		if strings.HasPrefix(f.Cell, "E") {
			t.Errorf("finding on the YTD column: %+v", f)
		}
	}

	ytd := 0
	for _, f := range ParseWorkbook(wb, tpl, base).Findings {
		if f.Cell == "E2" || f.Cell == "E3" {
			ytd++
		}
	}
	if ytd != 2 {
		t.Errorf("Admin > Import raised %d findings on E2 and E3, want 2", ytd)
	}
}

func TestParseValuesSkipsLabelsLongerThanAnyValueUnread(t *testing.T) {
	const longRows = 200
	sheets := sampleSheets()[:1]
	base := ParseValues(openSheets(t, sheets), sampleTemplate(), sampleBase(t))
	long := strings.Repeat("A ", 8<<10)
	for i := 0; i < longRows; i++ {
		sheets[0].Rows = append(sheets[0].Rows, scRow(long, nil, nil, "1", "2", "3"))
	}
	wb, tpl, in := openSheets(t, sheets), sampleTemplate(), sampleBase(t)

	var vals Values
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	vals = ParseValues(wb, tpl, in)
	runtime.ReadMemStats(&after)
	// Normalizing one such label allocates about 190 KiB, so reading them
	// all allocates about 40 MiB.
	if alloc, limit := after.TotalAlloc-before.TotalAlloc, uint64(4<<20); alloc > limit {
		t.Errorf("ParseValues allocated %d KiB for %d long labels, want at most %d KiB", alloc>>10, longRows, limit>>10)
	}
	if vals.FindingsTotal != base.FindingsTotal || len(vals.Cells) != len(base.Cells) {
		t.Errorf("%d findings and %d values, want the %d and %d of the sheet without the long labels",
			vals.FindingsTotal, len(vals.Cells), base.FindingsTotal, len(base.Cells))
	}
}

func TestParseValuesSkipsLabelsLongerThanTheTemplateCanMatchUnread(t *testing.T) {
	const longRows = 2000
	sheets := sampleSheets()[:1]
	base := ParseValues(openSheets(t, sheets), sampleTemplate(), sampleBase(t))
	long := strings.Repeat("A ", maxValueCellBytes/2)
	for i := 0; i < longRows; i++ {
		sheets[0].Rows = append(sheets[0].Rows, scRow(long, nil, nil, "1", "2", "3"))
	}
	wb, tpl, in := openSheets(t, sheets), sampleTemplate(), sampleBase(t)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	vals := ParseValues(wb, tpl, in)
	runtime.ReadMemStats(&after)
	// Normalizing one such label allocates about 13 KiB, so reading them all
	// allocates about 26 MiB.
	if alloc, limit := after.TotalAlloc-before.TotalAlloc, uint64(2<<20); alloc > limit {
		t.Errorf("ParseValues allocated %d KiB for %d labels of %d bytes, want at most %d KiB", alloc>>10, longRows, len(long), limit>>10)
	}
	if vals.FindingsTotal != base.FindingsTotal || len(vals.Cells) != len(base.Cells) {
		t.Errorf("%d findings and %d values, want the %d and %d of the sheet without the long labels",
			vals.FindingsTotal, len(vals.Cells), base.FindingsTotal, len(base.Cells))
	}
}

func TestOnlyAValuesParseSkipsALongLabelThatNormalizesToATemplateLabel(t *testing.T) {
	tpl, in := sampleTemplate(), sampleBase(t)
	readsNorthEpics := func(wb *xlsx.Workbook) bool {
		for _, c := range ParseValues(wb, tpl, in).Cells {
			if c.Origin == "Scorecard!F3" {
				return true
			}
		}
		return false
	}
	sheets := sampleSheets()
	if !readsNorthEpics(openSheets(t, sheets)) {
		t.Fatal("a values parse does not read Scorecard!F3 even with its label as the template has it")
	}
	padded := "North" + strings.Repeat(" ", 2*maxValueCellBytes) + "Segment"
	sheets[0].Rows[2][0] = padded
	wb := openSheets(t, sheets)

	wantValue(t, ParseWorkbook(wb, tpl, in), "epics_done", "north", mon(1), 48)
	if readsNorthEpics(wb) {
		t.Errorf("a values parse read Scorecard!F3 under a %d-byte label", len(padded))
	}
}
