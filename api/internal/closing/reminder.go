package closing

import (
	"time"

	"opsvision/internal/domain"
)

// Stage is how far a reminder is along a due date.
type Stage string

// Reminder stages. A data point that is still blank gets at most one
// reminder per stage.
const (
	// StageUpcoming is the business day before the due date.
	StageUpcoming Stage = "upcoming"
	// StageDue is the due date itself, and any weekend day right after it.
	StageDue Stage = "due"
	// StageOverdue is from the business day after the due date, for
	// OverdueReminderDays business days.
	StageOverdue Stage = "overdue"
)

// OverdueReminderDays is how many business days after the due date the
// overdue stage lasts. Later than that the board still shows the data point
// as late, but nothing is sent.
const OverdueReminderDays = 5

// PreviousBusinessDay returns the Monday to Friday before d.
func PreviousBusinessDay(d domain.Date) domain.Date {
	for {
		d = d.AddDays(-1)
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			return d
		}
	}
}

// ReminderStage returns the stage today falls in for a data point due on due,
// the schedule the due rule sets. It is false before the upcoming stage and
// after the overdue one.
func ReminderStage(due, today domain.Date) (Stage, bool) {
	overdueFrom := BusinessDaysAfter(due, 1)
	overdueTo := BusinessDaysAfter(due, OverdueReminderDays)
	switch {
	case today.Before(PreviousBusinessDay(due)):
		return "", false
	case today.Before(due):
		return StageUpcoming, true
	case today.Before(overdueFrom):
		return StageDue, true
	case !overdueTo.Before(today):
		return StageOverdue, true
	}
	return "", false
}
