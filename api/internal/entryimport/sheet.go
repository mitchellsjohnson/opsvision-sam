package entryimport

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"opsvision/internal/period"
	"opsvision/internal/xlsx"
)

// MetaSheet is the hidden worksheet that marks a one-metric sheet and says
// where its values are.
const MetaSheet = "_opsvision_meta"

// metaFormat is the version of the meta sheet's layout.
const metaFormat = "1"

const (
	subjectIDColumn  = "B"
	firstValueColumn = 3 // C
	firstDataRow     = 4
)

// Layout is a one-metric sheet: one row per subject, one column per measure
// and period, prefilled with the stored values. BuildSheet writes it and
// ParseSheet reads the values back through the meta sheet, so the two
// cannot drift.
type Layout struct {
	ScorecardID string
	MetricKey   string
	MetricName  string
	VersionID   string
	FiscalYear  int
	Columns     []Column
	Rows        []RowSubject
	// Values prefills cells; a key with no value is left blank.
	Values map[Key]Reading
}

// Column is one value column of a layout.
type Column struct {
	Measure     string
	MeasureName string
	Period      period.Period
	// Label heads the column, such as "Jan 2026".
	Label string
}

// RowSubject is one row of a layout.
type RowSubject struct{ ID, Name string }

// BuildSheet renders a layout as the visible data sheet and the hidden meta
// sheet, ready for xlsx.Write. Columns of one measure should be adjacent; the
// measure's name heads the first of them.
//
//	row 1  title and how to fill the sheet in
//	row 2  measure names over their columns
//	row 3  "Subject", "ID (do not edit)", period labels
//	row 4+ subject name, subject ID, values
func BuildSheet(l Layout) []xlsx.OutSheet {
	name := dataSheetName(l.MetricName)
	width := firstValueColumn - 1 + len(l.Columns)

	title := make([]any, width)
	title[0] = fmt.Sprintf("%s, FY%d. Type a number or NA in each cell to change. A blank cell keeps the saved value. Do not edit the ID column.", l.MetricName, l.FiscalYear)
	groups := make([]any, width)
	headers := make([]any, width)
	headers[0], headers[1] = "Subject", "ID (do not edit)"
	meta := [][]any{
		{"format", metaFormat},
		{"scorecardId", l.ScorecardID},
		{"metricKey", l.MetricKey},
		{"versionId", l.VersionID},
		{"fiscalYear", strconv.Itoa(l.FiscalYear)},
		{"dataSheet", name},
		{"subjectIdColumn", subjectIDColumn},
		{"firstDataRow", strconv.Itoa(firstDataRow)},
	}
	for i, c := range l.Columns {
		ci := firstValueColumn - 1 + i
		if i == 0 || l.Columns[i-1].Measure != c.Measure {
			groups[ci] = c.MeasureName
		}
		headers[ci] = c.Label
		meta = append(meta, []any{"column", columnName(ci + 1), c.Measure, c.Period.String()})
	}

	rows := [][]any{title, groups, headers}
	for _, s := range l.Rows {
		row := make([]any, width)
		row[0], row[1] = s.Name, s.ID
		for i, c := range l.Columns {
			r, ok := l.Values[Key{Measure: c.Measure, Subject: s.ID, Period: c.Period}]
			if !ok {
				continue
			}
			if v, num := r.Value(); num {
				row[firstValueColumn-1+i] = v
			} else {
				row[firstValueColumn-1+i] = naText(r.Reason())
			}
		}
		rows = append(rows, row)
	}
	return []xlsx.OutSheet{
		{Name: name, Rows: rows},
		{Name: MetaSheet, Hidden: true, Rows: meta},
	}
}

func naText(reason string) string {
	if reason == "" {
		return "NA"
	}
	return "NA: " + reason
}

// dataSheetName is a metric name made into a sheet name Excel accepts.
func dataSheetName(metric string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\`, r) {
			return '-'
		}
		return r
	}, strings.TrimSpace(metric))
	if utf8.RuneCountInString(name) > xlsx.MaxSheetNameRunes {
		name = string([]rune(name)[:xlsx.MaxSheetNameRunes])
	}
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, MetaSheet) {
		return "Data"
	}
	return name
}

// IsMetricSheet reports whether a workbook carries the meta sheet.
func IsMetricSheet(wb *xlsx.Workbook) bool { return metaSheet(wb) != nil }

func metaSheet(wb *xlsx.Workbook) *xlsx.Sheet {
	for i := range wb.Sheets {
		if strings.EqualFold(wb.Sheets[i].Name, MetaSheet) {
			return &wb.Sheets[i]
		}
	}
	return nil
}

// ErrOtherScorecard is returned by ParseSheet for a sheet downloaded for
// another scorecard.
var ErrOtherScorecard = errors.New("this sheet is for another scorecard")

// metaColumn is one value column the meta sheet names.
type metaColumn struct {
	col     string
	measure string
	period  period.Period
}

// ParseSheet reads a one-metric sheet into an offer. The meta sheet is
// untrusted like every other cell: it only says where to look, and Classify
// still checks every key it yields, so an edited meta sheet can offer no
// more than the caller could type into the grid. An unusable meta sheet is
// an error; a cell that cannot be read is a problem in the offer.
//
// A numeric cell is a number. Text is read as: blank, no value; "NA" or
// "N/A" in any case, not available; "NA: reason" or "NA - reason", not
// available with that reason; a plain number, with thousands separators if
// they are well formed, that number. Any other text is a problem.
func ParseSheet(wb *xlsx.Workbook, scorecardID string) (Offer, error) {
	ms := metaSheet(wb)
	if ms == nil {
		return Offer{}, fmt.Errorf("the workbook has no %s sheet", MetaSheet)
	}
	kv := map[string][]string{}
	var cols []metaColumn
	seenCol := map[string]bool{}
	for _, r := range rowNumbers(ms) {
		key := cellText(ms, "A", r)
		vals := []string{cellText(ms, "B", r), cellText(ms, "C", r), cellText(ms, "D", r)}
		if key != "column" {
			kv[key] = vals
			continue
		}
		col := strings.ToUpper(vals[0])
		per, err := period.Parse(vals[2])
		if !validColumn(col) || vals[1] == "" || err != nil {
			return Offer{}, fmt.Errorf("%s!A%d does not describe a column", MetaSheet, r)
		}
		if seenCol[col] {
			return Offer{}, fmt.Errorf("%s names column %s twice", MetaSheet, col)
		}
		seenCol[col] = true
		cols = append(cols, metaColumn{col: col, measure: vals[1], period: per})
	}
	meta := func(k string) string {
		if v, ok := kv[k]; ok {
			return v[0]
		}
		return ""
	}
	if meta("format") != metaFormat {
		return Offer{}, errors.New("this sheet's format is not supported; download a new sheet from Enter data")
	}
	if meta("scorecardId") != scorecardID {
		return Offer{}, ErrOtherScorecard
	}
	idCol := strings.ToUpper(meta("subjectIdColumn"))
	firstRow, err := strconv.Atoi(meta("firstDataRow"))
	if !validColumn(idCol) || err != nil || firstRow < 1 {
		return Offer{}, fmt.Errorf("%s does not say where the data starts", MetaSheet)
	}
	var data *xlsx.Sheet
	for i := range wb.Sheets {
		if wb.Sheets[i].Name == meta("dataSheet") {
			data = &wb.Sheets[i]
		}
	}
	if data == nil {
		return Offer{}, fmt.Errorf("the sheet %q is missing; download a new sheet from Enter data", meta("dataSheet"))
	}

	o := Offer{Format: FormatMetricSheet, Cells: []Cell{}, Problems: []Problem{}}
	for _, r := range rowNumbers(data) {
		if r < firstRow {
			continue
		}
		subject := cellText(data, idCol, r)
		var cells []Cell
		for _, mc := range cols {
			ref := mc.col + strconv.Itoa(r)
			origin := data.Name + "!" + ref
			c, ok := data.Cells[ref]
			if !ok {
				continue
			}
			reading, ok, msg := readCell(c)
			switch {
			case msg != "":
				o.Problems = append(o.Problems, Problem{Origin: origin, Message: msg})
			case ok:
				cells = append(cells, Cell{Key: Key{Measure: mc.measure, Subject: subject, Period: mc.period}, Reading: reading, Origin: origin})
			}
		}
		if len(cells) > 0 && subject == "" {
			o.Problems = append(o.Problems, Problem{Origin: data.Name + "!" + idCol + strconv.Itoa(r), Message: fmt.Sprintf("row %d has values but no subject ID", r)})
			continue
		}
		o.Cells = append(o.Cells, cells...)
	}
	return o, nil
}

var (
	colRe    = regexp.MustCompile(`^[A-Z]{1,3}$`)
	numberRe = regexp.MustCompile(`^-?(?:(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?|\.\d+)$`)
	naRe     = regexp.MustCompile(`(?i)^(?:n/?a)(?:\s*[:\-]\s*(.*))?$`)
)

func validColumn(s string) bool { return colRe.MatchString(s) }

// readCell reads one value cell. ok is false for a blank cell; msg is set
// for a cell that cannot be read.
func readCell(c xlsx.Cell) (r Reading, ok bool, msg string) {
	if c.Number != nil {
		return Number(*c.Number), true, ""
	}
	text := strings.TrimSpace(c.Text)
	if text == "" {
		return Reading{}, false, ""
	}
	if m := naRe.FindStringSubmatch(text); m != nil {
		return NA(m[1]), true, ""
	}
	if numberRe.MatchString(text) {
		v, err := strconv.ParseFloat(strings.ReplaceAll(text, ",", ""), 64)
		if err == nil && !math.IsInf(v, 0) {
			return Number(v), true, ""
		}
	}
	return Reading{}, false, fmt.Sprintf("cannot read %q as a number or NA", text)
}

func cellText(sh *xlsx.Sheet, col string, row int) string {
	return strings.TrimSpace(sh.Cells[col+strconv.Itoa(row)].Text)
}

// rowNumbers lists the rows of a sheet that have a cell, in order.
func rowNumbers(sh *xlsx.Sheet) []int {
	seen := map[int]bool{}
	for ref := range sh.Cells {
		i := strings.IndexFunc(ref, func(r rune) bool { return r >= '0' && r <= '9' })
		if i <= 0 {
			continue
		}
		if n, err := strconv.Atoi(ref[i:]); err == nil {
			seen[n] = true
		}
	}
	out := make([]int, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// columnName converts a 1-based column number to letters (1 -> A, 27 -> AA).
func columnName(n int) string {
	var b []byte
	for ; n > 0; n = (n - 1) / 26 {
		b = append([]byte{byte('A' + (n-1)%26)}, b...)
	}
	return string(b)
}
