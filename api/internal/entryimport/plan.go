package entryimport

import (
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
	"opsvision/internal/xlsx"
)

// Denial is why the caller may not write a slot.
type Denial int

// Denials. Allowed is the zero value.
const (
	Allowed Denial = iota
	// DeniedScope: the slot is outside the caller's write scope.
	DeniedScope
	// DeniedDerived: the measure is derived from records and the caller is
	// not an admin.
	DeniedDerived
	// DeniedLocked: the slot's month is locked and the caller is not an
	// admin. It is last so that the values stored in saved plans keep their
	// meaning.
	DeniedLocked
)

// Denials lists every denial.
func Denials() []Denial { return []Denial{DeniedScope, DeniedDerived, DeniedLocked} }

// Slot is one row Enter data shows the caller in the board's month.
type Slot struct {
	Key    Key
	Denial Denial
	// Current is the stored point, nil when nothing is stored.
	Current *domain.DataPoint
}

// Board is what an offer is classified against: what Enter data shows the
// caller in one month, plus the stored data of the fiscal years the offer
// touches.
type Board struct {
	Month period.Period
	// Periods are the periods that end in Month: the month itself and each
	// quarter, half, or year whose last month it is. Only a cell for one of
	// them can change.
	Periods map[period.Period]bool
	Slots   map[Key]Slot
	// Stored holds the current points of the loaded fiscal years.
	Stored map[Key]domain.DataPoint
	// Readable reports whether the caller may read a key's stored value.
	Readable func(Key) bool
	// Denial is whether the caller may write a key, in any period.
	Denial func(Key) Denial
	// Subjects maps every org unit and tracked item ID to its name.
	Subjects map[string]string
	// Measures maps every measure key of the scorecard to its name.
	Measures map[string]string
}

// Stored is the value and revision a change replaces. Revision 0 means no
// point is stored, which the write requires to stay true.
type Stored struct {
	Reading  *Reading `json:"reading,omitempty"`
	Revision int      `json:"revision"`
}

// Change is a write the apply makes: an allowed slot of the board's month
// whose stored value differs from the file's.
type Change struct {
	Key    Key     `json:"key"`
	Origin string  `json:"origin,omitempty"`
	From   Stored  `json:"from"`
	To     Reading `json:"to"`
}

// Skip is an offered value the caller may not write. It never carries the
// stored value.
type Skip struct {
	Key    Key     `json:"key"`
	Origin string  `json:"origin,omitempty"`
	To     Reading `json:"to"`
	Reason Denial  `json:"reason"`
}

// OtherMonth is a difference in a period that does not end in the board's
// month. It is a separate type from Change so it cannot reach Plan.Writes.
type OtherMonth struct {
	Key    Key      `json:"key"`
	Origin string   `json:"origin,omitempty"`
	From   *Reading `json:"from,omitempty"`
	To     Reading  `json:"to"`
}

// Plan is the frozen result of a preview and the only input of an apply,
// which writes its Changes and nothing else.
type Plan struct {
	ID           string        `json:"id"`
	ImportID     string        `json:"importId"`
	ScorecardID  string        `json:"scorecardId"`
	Month        period.Period `json:"month"`
	Format       Format        `json:"format"`
	TemplateID   string        `json:"templateId,omitempty"`
	TemplateName string        `json:"templateName,omitempty"`

	// Changes are all kept, since the apply writes them.
	Changes     []Change         `json:"changes"`
	Unchanged   int              `json:"unchanged"`
	Skipped     List[Skip]       `json:"skipped"`
	OtherMonths List[OtherMonth] `json:"otherMonths"`
	Problems    List[Problem]    `json:"problems"`
}

// Classify sorts every offered cell into exactly one of the plan's buckets.
// The first rule that matches wins:
//
//  1. Problem: a key the offer already gave, an unknown subject or measure,
//     or a reason longer than MaxNAReasonRunes.
//  2. A period that does not end in b.Month: a Skip when the caller cannot
//     read the key or may not write it, else an OtherMonth when it differs
//     from what is stored. An equal value is dropped.
//  3. Problem: a period that ends in b.Month but has no slot.
//  4. Skip: a slot the caller may not write.
//  5. Unchanged: the slot already holds the value.
//  6. Change.
//
// Each list keeps the offer's order. The offer's own problems come first.
// Skipped, OtherMonths and Problems keep only their first MaxKept entries
// while counting them all.
func Classify(o Offer, b Board, planID string) Plan {
	pl := Plan{
		ID:           planID,
		Month:        b.Month,
		Format:       o.Format,
		TemplateID:   o.TemplateID,
		TemplateName: o.TemplateName,
		Changes:      []Change{},
		Problems:     List[Problem]{Kept: slices.Clone(o.Problems.Kept), Total: o.Problems.Total},
	}
	first := map[Key]string{}
	for _, c := range o.Cells {
		if msg := b.cellProblem(c, first); msg != "" {
			pl.Problems.Add(Problem{Origin: c.Origin, Message: msg})
			continue
		}
		first[c.Key] = c.Origin

		if !b.Periods[c.Key.Period] {
			d := b.Denial(c.Key)
			if !b.Readable(c.Key) {
				d = DeniedScope
			}
			if d != Allowed {
				pl.Skipped.Add(Skip{Key: c.Key, Origin: c.Origin, To: c.Reading, Reason: d})
				continue
			}
			cur, ok := b.Stored[c.Key]
			if ok && c.Reading.Same(cur) {
				continue
			}
			om := OtherMonth{Key: c.Key, Origin: c.Origin, To: c.Reading}
			if ok {
				r := ReadingOf(cur)
				om.From = &r
			}
			pl.OtherMonths.Add(om)
			continue
		}

		slot, ok := b.Slots[c.Key]
		switch {
		case !ok:
			pl.Problems.Add(Problem{Origin: c.Origin, Message: fmt.Sprintf("%s is not on Enter data for %s", b.describe(c.Key), b.Month)})
		case slot.Denial != Allowed:
			pl.Skipped.Add(Skip{Key: c.Key, Origin: c.Origin, To: c.Reading, Reason: slot.Denial})
		case slot.Current != nil && c.Reading.Same(*slot.Current):
			pl.Unchanged++
		default:
			ch := Change{Key: c.Key, Origin: c.Origin, To: c.Reading}
			if slot.Current != nil {
				r := ReadingOf(*slot.Current)
				ch.From = Stored{Reading: &r, Revision: slot.Current.Revision}
			}
			pl.Changes = append(pl.Changes, ch)
		}
	}
	return pl
}

func (b Board) cellProblem(c Cell, first map[Key]string) string {
	if _, ok := b.Subjects[c.Key.Subject]; !ok {
		return fmt.Sprintf("%q is not an org unit or tracked item", xlsx.Echo(c.Key.Subject))
	}
	if _, ok := b.Measures[c.Key.Measure]; !ok {
		return fmt.Sprintf("%q is not a measure of this scorecard", xlsx.Echo(c.Key.Measure))
	}
	if at, dup := first[c.Key]; dup {
		if at == "" {
			return fmt.Sprintf("%s is given more than once", b.describe(c.Key))
		}
		return fmt.Sprintf("%s repeats %s", b.describe(c.Key), at)
	}
	if utf8.RuneCountInString(c.Reading.Reason()) > MaxNAReasonRunes {
		return fmt.Sprintf("the reason is longer than %d characters", MaxNAReasonRunes)
	}
	return ""
}

func (b Board) describe(k Key) string {
	return fmt.Sprintf("%s for %s in %s", b.Measures[k.Measure], b.Subjects[k.Subject], k.Period)
}

// Writes is the store batch for the plan's changes: source import, entered
// by actor at at, each expecting the revision the preview saw. A point
// changed since the preview makes the whole batch fail with
// *store.ConflictError, which is also what stops a second apply of the same
// plan from writing.
func (p Plan) Writes(actor string, at time.Time) []store.DataWrite {
	out := make([]store.DataWrite, 0, len(p.Changes))
	for _, c := range p.Changes {
		dp := domain.DataPoint{
			MeasureKey: c.Key.Measure,
			SubjectID:  c.Key.Subject,
			Period:     c.Key.Period,
			Source:     domain.SourceImport,
			EnteredBy:  actor,
			EnteredAt:  at,
		}
		c.To.point(&dp)
		out = append(out, store.DataWrite{Point: dp, ExpectedRevision: c.From.Revision})
	}
	return out
}
