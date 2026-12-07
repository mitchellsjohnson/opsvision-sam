package entryimport

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"opsvision/internal/period"
	"opsvision/internal/xlsx"
)

// workbookOf is what the reader would return for the sheets, without the zip.
func workbookOf(sheets []xlsx.OutSheet) *xlsx.Workbook {
	wb := &xlsx.Workbook{}
	for _, s := range sheets {
		sh := xlsx.Sheet{Name: s.Name, Hidden: s.Hidden, Cells: map[string]xlsx.Cell{}}
		for r, row := range s.Rows {
			for c, v := range row {
				ref := xlsx.ColumnName(c+1) + strconv.Itoa(r+1)
				switch x := v.(type) {
				case string:
					sh.Cells[ref] = xlsx.Cell{Ref: ref, Text: x}
				case float64:
					sh.Cells[ref] = xlsx.Cell{Ref: ref, Text: strconv.FormatFloat(x, 'f', -1, 64), Number: &x}
				}
			}
		}
		wb.Sheets = append(wb.Sheets, sh)
	}
	return wb
}

func text(ref, s string) xlsx.Cell { return xlsx.Cell{Ref: ref, Text: s} }

func openBoard() Board {
	k := key("on_time", "prod-1", month(1))
	return Board{
		Month:    month(1),
		Periods:  map[period.Period]bool{month(1): true},
		Slots:    map[Key]Slot{k: {Key: k}},
		Readable: func(Key) bool { return true },
		Denial:   func(Key) Denial { return Allowed },
		Subjects: map[string]string{"prod-1": "Product One"},
		Measures: map[string]string{"on_time": "On time", "committed": "Committed"},
	}
}

func jsonSize(t *testing.T, v any) int {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return len(raw)
}

// A file can repeat one huge string in any number of cells, so nothing read
// from it may be echoed whole into a message, origin, or error.
func TestFileTextIsBoundedWhereItEntersAMessage(t *testing.T) {
	huge := strings.Repeat("x", 1<<20)
	const room = 2048

	parse := func(t *testing.T, edit func(data, meta *xlsx.Sheet)) (Offer, error) {
		t.Helper()
		wb := workbookOf(BuildSheet(layout()))
		edit(&wb.Sheets[0], &wb.Sheets[1])
		return ParseSheet(wb, "ops")
	}

	t.Run("a cell that is not a number", func(t *testing.T) {
		o, err := parse(t, func(data, _ *xlsx.Sheet) { data.Cells["C4"] = text("C4", huge) })
		if err != nil {
			t.Fatal(err)
		}
		if n := jsonSize(t, Classify(o, openBoard(), "p")); n > room {
			t.Errorf("the plan of one unreadable cell is %d bytes, want at most %d", n, room)
		}
	})
	t.Run("a subject ID", func(t *testing.T) {
		o, err := parse(t, func(data, _ *xlsx.Sheet) {
			data.Cells["B4"] = text("B4", huge)
			n := 1.0
			data.Cells["C4"] = xlsx.Cell{Ref: "C4", Text: "1", Number: &n}
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := jsonSize(t, Classify(o, openBoard(), "p")); n > room {
			t.Errorf("the plan of one unknown subject is %d bytes, want at most %d", n, room)
		}
	})
	t.Run("a measure named by the meta sheet", func(t *testing.T) {
		o, err := parse(t, func(data, meta *xlsx.Sheet) {
			meta.Cells["C9"] = text("C9", huge)
			n := 1.0
			data.Cells["C4"] = xlsx.Cell{Ref: "C4", Text: "1", Number: &n}
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := jsonSize(t, Classify(o, openBoard(), "p")); n > room {
			t.Errorf("the plan of one unknown measure is %d bytes, want at most %d", n, room)
		}
	})
	t.Run("a data sheet name", func(t *testing.T) {
		o, err := parse(t, func(data, meta *xlsx.Sheet) {
			data.Name = huge
			meta.Cells["B6"] = text("B6", huge)
			n := 1.0
			data.Cells["C4"] = xlsx.Cell{Ref: "C4", Text: "1", Number: &n}
			data.Cells["D4"] = text("D4", "not a number")
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := jsonSize(t, Classify(o, openBoard(), "p")); n > room {
			t.Errorf("the plan of a sheet with a huge name is %d bytes, want at most %d", n, room)
		}
	})
	t.Run("a missing data sheet", func(t *testing.T) {
		_, err := parse(t, func(data, meta *xlsx.Sheet) { meta.Cells["B6"] = text("B6", huge) })
		if err == nil {
			t.Fatal("a meta sheet naming a missing data sheet parsed")
		}
		if len(err.Error()) > room {
			t.Errorf("the error is %d bytes, want at most %d", len(err.Error()), room)
		}
	})
}

// manyColumns is a workbook of rows data rows, one value in each, and a meta
// sheet naming cols columns.
func manyColumns(rows, cols int) *xlsx.Workbook {
	wb := workbookOf(BuildSheet(Layout{ScorecardID: "ops", MetricKey: "on_time_pct", MetricName: "On time", VersionID: "v1", FiscalYear: 2026}))
	data, meta := &wb.Sheets[0], &wb.Sheets[1]
	for i := 0; i < cols; i++ {
		r := strconv.Itoa(9 + i)
		meta.Cells["A"+r] = text("A"+r, "column")
		meta.Cells["B"+r] = text("B"+r, xlsx.ColumnName(3+i))
		meta.Cells["C"+r] = text("C"+r, "on_time")
		meta.Cells["D"+r] = text("D"+r, "2026-M01")
	}
	one := 1.0
	for i := 0; i < rows; i++ {
		r := strconv.Itoa(4 + i)
		data.Cells["B"+r] = text("B"+r, "prod-1")
		data.Cells["C"+r] = xlsx.Cell{Ref: "C" + r, Text: "1", Number: &one}
	}
	return wb
}

func TestParseSheetWorkGrowsWithTheCellsPresent(t *testing.T) {
	const rows, cols, cells = 1500, 200, 1500 * 2
	wb := manyColumns(rows, cols)
	allocs := testing.AllocsPerRun(3, func() {
		if _, err := ParseSheet(wb, "ops"); err != nil {
			t.Fatal(err)
		}
	})
	if limit := float64(40 * cells); allocs > limit {
		t.Errorf("ParseSheet made %.0f allocations for %d present cells and %d meta columns, want at most %.0f", allocs, cells, cols, limit)
	}
}

func TestParseSheetRefusesAMetaSheetWiderThanAnyTemplate(t *testing.T) {
	_, err := ParseSheet(manyColumns(10, 18276), "ops")
	if err == nil {
		t.Fatal("a meta sheet naming every column from C to ZZZ parsed")
	}
	if len(err.Error()) > 512 {
		t.Errorf("the error is %d bytes", len(err.Error()))
	}
}

func TestParseSheetTakesAsManyColumnsAsATemplateCanHave(t *testing.T) {
	if _, err := ParseSheet(manyColumns(2, MaxColumns), "ops"); err != nil {
		t.Errorf("%d columns: %v", MaxColumns, err)
	}
	if _, err := ParseSheet(manyColumns(2, MaxColumns+1), "ops"); err == nil {
		t.Errorf("%d columns parsed", MaxColumns+1)
	}
}

func TestParseSheetQuotesLongTextWithAnEllipsis(t *testing.T) {
	wb := workbookOf(BuildSheet(layout()))
	wb.Sheets[0].Cells["C4"] = text("C4", strings.Repeat("x", 2000))
	wb.Sheets[0].Cells["D4"] = text("D4", "ten")
	o, err := ParseSheet(wb, "ops")
	if err != nil {
		t.Fatal(err)
	}
	want := `cannot read "` + strings.Repeat("x", xlsx.EchoRunes) + `…" as a number or NA`
	if len(o.Problems.Kept) != 2 || o.Problems.Kept[0].Message != want || o.Problems.Kept[1].Message != `cannot read "ten" as a number or NA` {
		t.Errorf("problems = %+v, want the long text cut with an ellipsis and the short one whole", o.Problems.Kept)
	}
}

func TestParseSheetCountsEveryProblemButKeepsFew(t *testing.T) {
	wb := manyColumns(0, 3)
	const bad = 3 * MaxKept
	for i := 0; i < bad; i++ {
		r := strconv.Itoa(4 + i)
		wb.Sheets[0].Cells["B"+r] = text("B"+r, "prod-1")
		wb.Sheets[0].Cells["C"+r] = text("C"+r, "oops")
	}
	o, err := ParseSheet(wb, "ops")
	if err != nil {
		t.Fatal(err)
	}
	if o.Problems.Total != bad || len(o.Problems.Kept) != MaxKept {
		t.Errorf("%d problems counted and %d kept, want %d and %d", o.Problems.Total, len(o.Problems.Kept), bad, MaxKept)
	}
	if o.Problems.Kept[MaxKept-1].Origin != "On time!C"+strconv.Itoa(3+MaxKept) {
		t.Errorf("the last problem kept is %+v, want the %dth in row order", o.Problems.Kept[MaxKept-1], MaxKept)
	}
}

func TestParseSheetRefusesASubjectNoOrgUnitCanHave(t *testing.T) {
	wb := manyColumns(2, 3)
	wb.Sheets[0].Cells["B4"] = text("B4", strings.Repeat("p", 65))
	o, err := ParseSheet(wb, "ops")
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Cells) != 1 || o.Cells[0].Key.Subject != "prod-1" || o.Problems.Total != 1 {
		t.Errorf("offer = %+v, want the second row's cell and one problem for the first", o)
	}
}

func TestParseSheetRefusesAValueCellLongerThanAnyValueBeforeReadingIt(t *testing.T) {
	wb := manyColumns(2, 1)
	long := "NA: " + strings.Repeat("x", maxValueBytes-3)
	longest := long[:maxValueBytes]
	wb.Sheets[0].Cells["C4"] = text("C4", long)
	wb.Sheets[0].Cells["C5"] = text("C5", longest)
	o, err := ParseSheet(wb, "ops")
	if err != nil {
		t.Fatal(err)
	}
	want := `cannot read "` + xlsx.Echo(long) + `" as a number or NA`
	if o.Problems.Total != 1 || o.Problems.Kept[0].Origin != "On time!C4" || o.Problems.Kept[0].Message != want {
		t.Errorf("problems = %+v, want one for the %d-byte cell C4", o.Problems.Kept, len(long))
	}
	if len(o.Cells) != 1 || o.Cells[0].Origin != "On time!C5" || !o.Cells[0].Reading.IsNA() {
		var at []string
		for _, c := range o.Cells {
			at = append(at, c.Origin)
		}
		t.Errorf("cells at %v, want only the %d-byte cell C5, read as NA", at, len(longest))
	}
}
