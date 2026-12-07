// Package entryimport decides what an Excel import started from Enter data
// would change. Both file formats, the one-metric sheet this package writes
// and a scorecard's legacy workbook, parse into one Offer. Classify compares
// an offer with what Enter data shows the caller for one month and returns
// the Plan that the preview shows and the apply writes. Nothing here reads
// or writes the store.
package entryimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"opsvision/internal/domain"
	"opsvision/internal/period"
)

// Key names one data point: a measure for a subject in a period.
type Key struct {
	Measure string        `json:"measure"`
	Subject string        `json:"subject"`
	Period  period.Period `json:"period"`
}

// DefaultNAReason is the reason written for "not available" when the file
// gives none.
const DefaultNAReason = "Not available"

// MaxNAReasonRunes is the longest reason an import accepts, the same limit
// as typing in the grid.
const MaxNAReasonRunes = 200

// sameDigits is the number of significant digits two numbers must share to
// be the same value. Excel keeps 15, so a file re-saved by Excel reads back
// as unchanged.
const sameDigits = 15

type readingKind uint8

const (
	kindNumber readingKind = iota + 1
	kindNA
)

// Reading is a value a file offers: a finite number, or "not available" with
// an optional reason. There is no reading that clears a value: a blank cell
// produces no Cell at all, so an import never clears. The zero Reading is not
// valid; build one with Number or NA.
type Reading struct {
	kind   readingKind
	num    float64
	reason string
}

// Number is a numeric reading. v must be finite.
func Number(v float64) Reading { return Reading{kind: kindNumber, num: v} }

// NA is a not-available reading. reason is trimmed; "" means the file gave
// none.
func NA(reason string) Reading { return Reading{kind: kindNA, reason: strings.TrimSpace(reason)} }

// Value returns the number of a numeric reading.
func (r Reading) Value() (float64, bool) { return r.num, r.kind == kindNumber }

// IsNA reports whether r is a not-available reading.
func (r Reading) IsNA() bool { return r.kind == kindNA }

// Reason is the reason the file gave for a not-available reading, "" when
// it gave none or r is a number.
func (r Reading) Reason() string { return r.reason }

// ReadingOf is the reading a stored point holds.
func ReadingOf(dp domain.DataPoint) Reading {
	if dp.Value != nil {
		return Number(*dp.Value)
	}
	return NA(dp.NAReason)
}

// Same reports whether a stored point already holds this reading. Numbers
// are the same when they agree to 15 significant digits. A not-available
// reading is the same as a stored one when the file gives no reason or both
// reasons are equal once trimmed.
func (r Reading) Same(dp domain.DataPoint) bool {
	switch r.kind {
	case kindNumber:
		return dp.Value != nil && sameNumber(r.num, *dp.Value)
	case kindNA:
		return dp.Value == nil && (r.reason == "" || r.reason == strings.TrimSpace(dp.NAReason))
	}
	return false
}

func sameNumber(a, b float64) bool {
	return a == b || strconv.FormatFloat(a, 'e', sameDigits-1, 64) == strconv.FormatFloat(b, 'e', sameDigits-1, 64)
}

func (r Reading) point(dp *domain.DataPoint) {
	switch r.kind {
	case kindNumber:
		v := r.num
		dp.Value, dp.NAReason = &v, ""
	case kindNA:
		dp.Value, dp.NAReason = nil, r.reason
		if dp.NAReason == "" {
			dp.NAReason = DefaultNAReason
		}
	}
}

type readingJSON struct {
	Value    *float64 `json:"value,omitempty"`
	NAReason *string  `json:"naReason,omitempty"`
}

// MarshalJSON writes {"value":n} or {"naReason":"..."}.
func (r Reading) MarshalJSON() ([]byte, error) {
	switch r.kind {
	case kindNumber:
		v := r.num
		return json.Marshal(readingJSON{Value: &v})
	case kindNA:
		reason := r.reason
		return json.Marshal(readingJSON{NAReason: &reason})
	}
	return nil, errors.New("entryimport: the zero Reading cannot be encoded")
}

// UnmarshalJSON reads what MarshalJSON writes and refuses anything else.
func (r *Reading) UnmarshalJSON(b []byte) error {
	var j readingJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	switch {
	case j.Value != nil && j.NAReason == nil:
		if math.IsNaN(*j.Value) || math.IsInf(*j.Value, 0) {
			return fmt.Errorf("entryimport: reading value %v is not finite", *j.Value)
		}
		*r = Number(*j.Value)
	case j.Value == nil && j.NAReason != nil:
		*r = NA(*j.NAReason)
	default:
		return errors.New("entryimport: a reading needs exactly one of value and naReason")
	}
	return nil
}

// Cell is one value an uploaded file offers. Origin locates it in the file,
// such as "Sheet!C7", and is "" when unknown; it is only shown to people.
type Cell struct {
	Key     Key     `json:"key"`
	Reading Reading `json:"reading"`
	Origin  string  `json:"origin,omitempty"`
}

// Problem is a cell, or the file, that could not be used. It blocks only
// itself.
type Problem struct {
	Origin  string `json:"origin,omitempty"`
	Message string `json:"message"`
}

// MaxKeptProblems is the most problems an offer or a plan keeps, the same
// number a preview lists.
const MaxKeptProblems = 200

// ProblemList counts every problem but keeps only the first MaxKeptProblems,
// so a file of a million unreadable cells costs no more to hold and store
// than one of two hundred. The preview shows Total, and a person fixes the
// kept ones and previews again to see the rest.
type ProblemList struct {
	Kept  []Problem `json:"kept"`
	Total int       `json:"total"`
}

// Add counts p and keeps it if there is room.
func (l *ProblemList) Add(p Problem) {
	l.Total++
	if len(l.Kept) < MaxKeptProblems {
		l.Kept = append(l.Kept, p)
	}
}

// Format is how an upload was recognized.
type Format string

// Formats.
const (
	FormatMetricSheet    Format = "metric_sheet"
	FormatLegacyWorkbook Format = "legacy_workbook"
)

// Offer is everything an upload proposes, before any look at stored data or
// permissions.
type Offer struct {
	Format Format
	// TemplateID and TemplateName name the legacy workbook template the file
	// matched; both are "" for a metric sheet.
	TemplateID   string
	TemplateName string
	Cells        []Cell
	Problems     ProblemList
}
