package legacy

import (
	"opsvision/internal/changeset"
	"opsvision/internal/engine"
	"opsvision/internal/store"
	"opsvision/internal/xlsx"
)

// ValueCell is one data write a workbook cell produced, with the cell it
// came from, such as "Scorecard!F3", its sheet name cut as a finding quotes it.
type ValueCell struct {
	Origin string
	Write  store.DataWrite
}

// MaxValueFindings is the most findings ParseValues keeps, the number an
// Enter data preview lists.
const MaxValueFindings = 200

// Values is the values-only reading of a legacy workbook.
type Values struct {
	Cells []ValueCell
	// Findings are the first MaxValueFindings errors and warnings of the data
	// sheets, each a cell or row that produced no value. FindingsTotal counts
	// them all.
	Findings      []changeset.Finding
	FindingsTotal int
}

// ParseValues reads only the mapped data cells of a workbook, with the same
// rules as ParseWorkbook: no methodology text, no "as reported" overrides,
// no comparison with what the methodology computes, and no notes. base
// needs the calendar, org tree, tracked items and methodology versions; its
// data is not read. A finding quotes at most xlsx.EchoRunes runes of any text
// read from the workbook, so a workbook cannot make a finding larger than
// its cells are many. A mapped cell of more than 1 KiB is a finding, unread.
func ParseValues(wb *xlsx.Workbook, t Template, base *engine.Input) Values {
	t.Methodology = nil
	out := Values{Cells: []ValueCell{}, Findings: []changeset.Finding{}}
	if fs := t.Validate(); len(fs) > 0 {
		for _, f := range fs {
			if f.Severity == changeset.SeverityInfo {
				continue
			}
			if out.FindingsTotal++; len(out.Findings) < MaxValueFindings {
				out.Findings = append(out.Findings, f)
			}
		}
		return out
	}
	cs := changeset.ChangeSet{Findings: []changeset.Finding{}}
	p := newParser(wb, t, base, &cs)
	p.values = true
	for _, sm := range t.Sheets {
		p.dataSheet(sm)
	}
	out.Findings, out.FindingsTotal = cs.Findings, p.found
	for _, w := range cs.Data {
		out.Cells = append(out.Cells, ValueCell{Origin: p.seen[writeKey{w.Point.MeasureKey, w.Point.SubjectID, w.Point.Period}], Write: w})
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
