package entryimport

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

var (
	oct  = period.Period{Grain: period.Month, FY: 2026, Index: 10}
	sep  = period.Period{Grain: period.Month, FY: 2026, Index: 9}
	q4   = period.Period{Grain: period.Quarter, FY: 2026, Index: 4}
	oct5 = period.Period{Grain: period.Month, FY: 2025, Index: 10}
)

func key(measure, subject string, p period.Period) Key {
	return Key{Measure: measure, Subject: subject, Period: p}
}

func stored(v float64, rev int) *domain.DataPoint {
	return &domain.DataPoint{Value: &v, Revision: rev}
}

func board() Board {
	return Board{
		Month:   oct,
		Periods: map[period.Period]bool{oct: true},
		Slots: map[Key]Slot{
			key("done", "prod-1", oct):   {Key: key("done", "prod-1", oct), Current: stored(5, 3)},
			key("total", "prod-1", oct):  {Key: key("total", "prod-1", oct)},
			key("done", "prod-2", oct):   {Key: key("done", "prod-2", oct), Denial: DeniedScope, Current: stored(7, 1)},
			key("points", "prod-1", oct): {Key: key("points", "prod-1", oct), Denial: DeniedDerived},
		},
		Stored: map[Key]domain.DataPoint{
			key("done", "prod-1", oct): *stored(5, 3),
			key("done", "prod-1", sep): *stored(4, 2),
			key("done", "prod-9", sep): *stored(1, 1),
		},
		Readable: func(k Key) bool { return k.Subject != "prod-9" },
		Denial: func(k Key) Denial {
			switch {
			case k.Subject == "prod-2":
				return DeniedScope
			case k.Measure == "points":
				return DeniedDerived
			}
			return Allowed
		},
		Subjects: map[string]string{"prod-1": "Product One", "prod-2": "Product Two", "prod-9": "Product Nine"},
		Measures: map[string]string{"done": "Done", "total": "Total", "points": "Points"},
	}
}

func TestClassifyChangesEveryPeriodThatEndsInTheMonth(t *testing.T) {
	dec := period.Period{Grain: period.Month, FY: 2026, Index: 12}
	q3 := period.Period{Grain: period.Quarter, FY: 2026, Index: 3}
	b := board()
	b.Month = dec
	b.Periods = map[period.Period]bool{dec: true, q4: true}
	b.Slots = map[Key]Slot{key("done", "prod-1", q4): {Key: key("done", "prod-1", q4)}}
	pl := Classify(Offer{Format: FormatMetricSheet, Cells: []Cell{
		cell(key("done", "prod-1", q4), Number(3), "S!F4"),
		cell(key("done", "prod-1", q3), Number(2), "S!E4"),
	}}, b, "plan-1")
	if len(pl.Changes) != 1 || pl.Changes[0].Key.Period != q4 {
		t.Errorf("changes = %+v, want the Q4 cell", pl.Changes)
	}
	if pl.OtherMonths.Total != 1 || pl.OtherMonths.Kept[0].Key.Period != q3 {
		t.Errorf("other months = %+v, want the Q3 cell", pl.OtherMonths)
	}
}

func cell(k Key, r Reading, origin string) Cell { return Cell{Key: k, Reading: r, Origin: origin} }

func TestClassifyPrecedence(t *testing.T) {
	type want struct {
		changes, unchanged, skipped, other, problems int
		reason                                       Denial
		message                                      string
	}
	for _, tc := range []struct {
		name  string
		cells []Cell
		want  want
	}{
		{"changed value", []Cell{cell(key("done", "prod-1", oct), Number(6), "S!C4")}, want{changes: 1}},
		{"no stored value", []Cell{cell(key("total", "prod-1", oct), Number(9), "S!D4")}, want{changes: 1}},
		{"same value", []Cell{cell(key("done", "prod-1", oct), Number(5), "S!C4")}, want{unchanged: 1}},
		{"outside scope, even when equal", []Cell{cell(key("done", "prod-2", oct), Number(7), "S!C5")}, want{skipped: 1, reason: DeniedScope}},
		{"derived", []Cell{cell(key("points", "prod-1", oct), Number(1), "S!E4")}, want{skipped: 1, reason: DeniedDerived}},
		{"other month that differs", []Cell{cell(key("done", "prod-1", sep), Number(8), "S!B4")}, want{other: 1}},
		{"other month with nothing stored", []Cell{cell(key("done", "prod-1", oct5), Number(8), "")}, want{other: 1}},
		{"other month outside the write scope", []Cell{cell(key("done", "prod-2", sep), Number(8), "S!B5")}, want{skipped: 1, reason: DeniedScope}},
		{"other month of a derived measure", []Cell{cell(key("points", "prod-1", sep), Number(2), "S!E4")}, want{skipped: 1, reason: DeniedDerived}},
		{"other month that is equal", []Cell{cell(key("done", "prod-1", sep), Number(4), "S!B4")}, want{}},
		{"coarser period not ending in the month", []Cell{cell(key("done", "prod-1", q4), Number(4), "")}, want{other: 1}},
		{"other month the caller cannot read", []Cell{cell(key("done", "prod-9", sep), Number(1), "S!B9")}, want{skipped: 1, reason: DeniedScope}},
		{"month period without a slot", []Cell{cell(key("total", "prod-2", oct), Number(1), "S!D5")}, want{problems: 1, message: "Total for Product Two in 2026-M10 is not on Enter data for 2026-M10"}},
		{"unknown subject before anything else", []Cell{cell(key("done", "ghost", oct), Number(1), "S!C8")}, want{problems: 1, message: `"ghost" is not an org unit or tracked item`}},
		{"unknown measure", []Cell{cell(key("nope", "prod-1", sep), Number(1), "")}, want{problems: 1, message: `"nope" is not a measure of this scorecard`}},
		{"repeated key", []Cell{
			cell(key("done", "prod-1", oct), Number(6), "S!C4"),
			cell(key("done", "prod-1", oct), Number(7), "T!C4"),
		}, want{changes: 1, problems: 1, message: "Done for Product One in 2026-M10 repeats S!C4"}},
		{"reason too long", []Cell{cell(key("done", "prod-1", oct), NA(strings.Repeat("x", MaxNAReasonRunes+1)), "S!C4")}, want{problems: 1, message: "the reason is longer than 200 characters"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pl := Classify(Offer{Format: FormatMetricSheet, Cells: tc.cells}, board(), "plan-1")
			got := want{len(pl.Changes), pl.Unchanged, pl.Skipped.Total, pl.OtherMonths.Total, pl.Problems.Total, 0, ""}
			if pl.Skipped.Total == 1 {
				got.reason = pl.Skipped.Kept[0].Reason
			}
			if len(pl.Problems.Kept) == 1 {
				got.message = pl.Problems.Kept[0].Message
			}
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestClassifyCarriesWhatTheWriteNeeds(t *testing.T) {
	o := Offer{
		Format: FormatLegacyWorkbook, TemplateID: "tpl", TemplateName: "Workbook",
		Cells: []Cell{
			cell(key("done", "prod-1", oct), NA(""), "S!C4"),
			cell(key("total", "prod-1", oct), Number(12), "S!D4"),
			cell(key("done", "prod-1", sep), Number(8), "S!B4"),
		},
		Problems: List[Problem]{Kept: []Problem{{Origin: "S!Z1", Message: "cannot read"}}, Total: 1},
	}
	pl := Classify(o, board(), "plan-1")
	if pl.ID != "plan-1" || pl.Month != oct || pl.Format != FormatLegacyWorkbook || pl.TemplateID != "tpl" || pl.TemplateName != "Workbook" {
		t.Errorf("plan header = %+v", pl)
	}
	if pl.Problems.Total != 1 || len(pl.Problems.Kept) != 1 || pl.Problems.Kept[0].Origin != "S!Z1" {
		t.Errorf("problems = %+v, want the offer's", pl.Problems)
	}
	if len(pl.Changes) != 2 {
		t.Fatalf("changes = %+v", pl.Changes)
	}
	first := pl.Changes[0]
	if first.Origin != "S!C4" || first.From.Revision != 3 || first.From.Reading == nil || *first.From.Reading != Number(5) {
		t.Errorf("first change = %+v, want from 5 at revision 3", first)
	}
	if second := pl.Changes[1]; second.From.Revision != 0 || second.From.Reading != nil {
		t.Errorf("second change = %+v, want nothing stored", second)
	}
	om := pl.OtherMonths.Kept[0]
	if om.From == nil || *om.From != Number(4) || om.To != Number(8) || om.Origin != "S!B4" {
		t.Errorf("other month = %+v, want 4 to 8", om)
	}

	at := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	ws := pl.Writes("u-1", at)
	if len(ws) != 2 {
		t.Fatalf("writes = %+v, want the two changes only", ws)
	}
	na := ws[0]
	if na.ExpectedRevision != 3 || na.Point.Value != nil || na.Point.NAReason != DefaultNAReason {
		t.Errorf("NA write = %+v, want reason %q at revision 3", na, DefaultNAReason)
	}
	v := ws[1]
	if v.ExpectedRevision != store.MustNotExist || v.Point.Value == nil || *v.Point.Value != 12 {
		t.Errorf("value write = %+v", v)
	}
	for _, w := range ws {
		if w.Point.Source != domain.SourceImport || w.Point.EnteredBy != "u-1" || !w.Point.EnteredAt.Equal(at) || w.Point.Period != oct {
			t.Errorf("write = %+v, want source import by u-1 in October", w.Point)
		}
	}
}

func TestClassifyKeepsAFixedNumberOfProblemsAndCountsAll(t *testing.T) {
	o := Offer{Format: FormatMetricSheet, Problems: List[Problem]{Kept: []Problem{{Message: "from the offer"}}, Total: 1}}
	const bad = 5 * MaxKept
	for i := 0; i < bad; i++ {
		o.Cells = append(o.Cells, cell(key("done", "ghost", oct), Number(1), "S!C"+strconv.Itoa(i+4)))
	}
	pl := Classify(o, board(), "plan-1")
	if pl.Problems.Total != bad+1 {
		t.Errorf("problems counted = %d, want %d", pl.Problems.Total, bad+1)
	}
	if len(pl.Problems.Kept) != MaxKept || pl.Problems.Kept[0].Message != "from the offer" {
		t.Errorf("%d problems kept, the first %q; want %d, the offer's first", len(pl.Problems.Kept), pl.Problems.Kept[0].Message, MaxKept)
	}
	if len(o.Problems.Kept) != 1 {
		t.Errorf("Classify changed the offer's problems: %+v", o.Problems)
	}
}

func TestClassifyKeepsAFixedNumberOfSkipsAndOtherMonthsAndCountsAll(t *testing.T) {
	b := board()
	const many = 3 * MaxKept
	var o Offer
	for i := 0; i < many; i++ {
		s := "x-" + strconv.Itoa(i)
		b.Subjects[s] = s
		o.Cells = append(o.Cells,
			cell(key("points", s, sep), Number(1), "S!C"+strconv.Itoa(i+4)),
			cell(key("done", s, sep), Number(1), "S!D"+strconv.Itoa(i+4)))
	}
	pl := Classify(o, b, "plan-1")
	if pl.Skipped.Total != many || len(pl.Skipped.Kept) != MaxKept || pl.Skipped.Kept[0].Origin != "S!C4" {
		t.Errorf("skipped: %d counted, %d kept, first %+v; want %d, %d, S!C4", pl.Skipped.Total, len(pl.Skipped.Kept), pl.Skipped.Kept[0], many, MaxKept)
	}
	if pl.OtherMonths.Total != many || len(pl.OtherMonths.Kept) != MaxKept || pl.OtherMonths.Kept[0].Origin != "S!D4" {
		t.Errorf("other months: %d counted, %d kept, first %+v; want %d, %d, S!D4", pl.OtherMonths.Total, len(pl.OtherMonths.Kept), pl.OtherMonths.Kept[0], many, MaxKept)
	}
}
