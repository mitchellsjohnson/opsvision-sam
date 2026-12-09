package closing

import (
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
)

// DataPeriod is the period metric m stores data at when month closes it: the
// month itself, or the quarter, half or fiscal year ending in it. It is false
// when month is not a month, m's frequency is unknown, or month does not
// close m's period.
func DataPeriod(cal period.Calendar, m domain.Metric, month period.Period) (period.Period, bool) {
	if month.Grain != period.Month {
		return period.Period{}, false
	}
	g, ok := m.Frequency.Grain()
	if !ok {
		return period.Period{}, false
	}
	data := cal.Parent(month, g)
	if ms := cal.Months(data); len(ms) == 0 || ms[len(ms)-1] != month {
		return period.Period{}, false
	}
	return data, true
}

// Outcome is what the stored data says about one expected data point, over
// its metric's input measures, with the engine's precedence: any input not
// stored makes the cell blank, else any input not applicable makes it not
// applicable. The zero value is not an outcome.
type Outcome uint8

const (
	// OutcomeAbsent: at least one input has no stored point.
	OutcomeAbsent Outcome = iota + 1
	// OutcomeNotApplicable: every input is stored, at least one as not
	// applicable.
	OutcomeNotApplicable
	// OutcomeReceived: every input has a stored value.
	OutcomeReceived
)

// OutcomeOf folds the stored points of measures. point looks up a measure's
// stored point at the data point's subject and data period.
func OutcomeOf(measures []string, point func(measure string) (domain.DataPoint, bool)) Outcome {
	o := OutcomeReceived
	for _, k := range measures {
		dp, ok := point(k)
		switch {
		case !ok:
			return OutcomeAbsent
		case dp.Value == nil:
			o = OutcomeNotApplicable
		}
	}
	return o
}

// State is an expected data point's close state. The zero value is not a
// state.
type State uint8

// Close states, in the order the board lists them.
const (
	Missing State = iota + 1
	Late
	Received
	Overridden
	NotApplicable
)

// States is every State in display order.
var States = [...]State{Missing, Late, Received, Overridden, NotApplicable}

// Valid reports whether s is one of States.
func (s State) Valid() bool { return s >= Missing && s <= NotApplicable }

// Today is the UTC calendar date of now, the date due dates are compared
// with.
func Today(now time.Time) domain.Date {
	u := now.UTC()
	return domain.Date{Time: time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)}
}

// StateOf is the close state of one expected data point, the first that
// applies:
//
//  1. NotApplicable: the outcome is not applicable, overridden or not.
//  2. Overridden: an admin override is recorded for the cell.
//  3. Received: every input has a value.
//  4. Late: an input is blank, there is a due date, and today is after it.
//  5. Missing: an input is blank and it is not late.
func StateOf(o Outcome, overridden bool, due Due, today domain.Date) State {
	switch {
	case o == OutcomeNotApplicable:
		return NotApplicable
	case overridden:
		return Overridden
	case o == OutcomeReceived:
		return Received
	case due.Source != DueNone && due.Date.Before(today):
		return Late
	default:
		return Missing
	}
}

// StateSet is a set of States. The zero set holds every state.
type StateSet uint8

func Of(states ...State) StateSet {
	var ss StateSet
	for _, s := range states {
		ss |= 1 << s
	}
	return ss
}

func (ss StateSet) Has(s State) bool { return ss == 0 || ss&(1<<s) != 0 }

type Counts [NotApplicable + 1]int

func (c *Counts) Add(s State) { c[s]++ }

func (c Counts) Total() int {
	n := 0
	for _, s := range States {
		n += c[s]
	}
	return n
}
