package legacy

import (
	"strings"

	"opsvision/internal/changeset"
	"opsvision/internal/engine"
	"opsvision/internal/store"
	"opsvision/internal/xlsx"
)

// ValueCell is one data write a workbook cell produced, with the cell it
// came from.
type ValueCell struct {
	Sheet, Ref string
	Write      store.DataWrite
}

// Values is the values-only reading of a legacy workbook.
type Values struct {
	Cells []ValueCell
	// Findings are those of the data sheets: an error or a warning is a cell
	// or row that produced no value.
	Findings []changeset.Finding
}

// ParseValues reads only the mapped data cells of a workbook, with the same
// rules as ParseWorkbook: no methodology text, no "as reported" overrides,
// no comparison with what the methodology computes, and no notes. base
// needs the calendar, org tree, tracked items and methodology versions; its
// data is not read. A finding quotes at most xlsx.EchoRunes runes of any text
// read from the workbook, so a workbook cannot make a finding larger than
// its cells are many.
func ParseValues(wb *xlsx.Workbook, t Template, base *engine.Input) Values {
	t.Methodology = nil
	out := Values{Cells: []ValueCell{}, Findings: []changeset.Finding{}}
	if fs := t.Validate(); len(fs) > 0 {
		out.Findings = fs
		return out
	}
	cs := changeset.ChangeSet{Findings: []changeset.Finding{}}
	p := newParser(wb, t, base, &cs)
	p.echo = true
	for _, sm := range t.Sheets {
		p.dataSheet(sm)
	}
	out.Findings = cs.Findings
	for _, w := range cs.Data {
		loc := p.seen[writeKey{w.Point.MeasureKey, w.Point.SubjectID, w.Point.Period}]
		i := strings.LastIndex(loc, "!")
		out.Cells = append(out.Cells, ValueCell{Sheet: loc[:i], Ref: loc[i+1:], Write: w})
	}
	return out
}

// Covers reports whether every data sheet the template maps is in the
// workbook.
func (t Template) Covers(wb *xlsx.Workbook) bool {
	have := map[string]bool{}
	for _, sh := range wb.Sheets {
		have[norm(sh.Name)] = true
	}
	for _, sm := range t.Sheets {
		if !have[norm(sm.Sheet)] {
			return false
		}
	}
	return len(t.Sheets) > 0
}
