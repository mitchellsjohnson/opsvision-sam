// Package closing resolves who owns each expected monthly data point and
// when it is due. Everything here is pure.
package closing

import (
	"opsvision/internal/domain"
	"opsvision/internal/period"
)

// Directory maps the tenant's active members to display names.
type Directory struct {
	names map[string]string
}

// NewDirectory builds a Directory from memberships, skipping pending invitees.
func NewDirectory(ms []domain.Membership) Directory {
	return Directory{}
}

// OwnerState is whether an assigned owner is still a member.
type OwnerState uint8

// Owner states.
const (
	OwnerNone OwnerState = iota
	OwnerActive
	OwnerFormer
)

// OwnerSource is where an owner assignment came from.
type OwnerSource uint8

// Owner sources.
const (
	FromNone OwnerSource = iota
	FromSubject
	FromMetric
)

// Owner is the resolved owner of one (metric, subject). Name is set only
// when State is OwnerActive.
type Owner struct {
	UserID, Name string
	State        OwnerState
	Source       OwnerSource
}

// DueSource is where a due rule came from.
type DueSource uint8

// Due sources.
const (
	DueNone DueSource = iota
	DueFromScorecard
	DueFromMetric
)

// Due is a resolved due date. Date is zero when Source is DueNone.
type Due struct {
	Date   domain.Date
	Rule   domain.DueRule
	Source DueSource
}

// Assignment is who owns one expected data point and when it is due.
// Period is the data period: the month, or the quarter, half, or year
// ending in it.
type Assignment struct {
	MetricKey, SubjectID string
	Period               period.Period
	Owner                Owner
	Due                  Due
}

// Resolve returns who owns (metric, subject) for the close of month and when
// it is due.
func Resolve(cfg domain.CloseConfig, dir Directory, cal period.Calendar, m domain.Metric, subjectID string, month period.Period) (Assignment, bool) {
	return Assignment{}, false
}

// BusinessDaysAfter returns the n-th Monday to Friday strictly after lastDay.
func BusinessDaysAfter(lastDay domain.Date, n int) domain.Date {
	return domain.Date{}
}

// DueDate returns when data for p is due under r.
func DueDate(r domain.DueRule, p period.Period, cal period.Calendar) (domain.Date, bool) {
	return domain.Date{}, false
}

// Bulk is one bulk owner assignment.
type Bulk struct {
	Owner    string
	Metrics  []string
	Subjects map[string][]string
}

// Apply returns c with b applied, normalized, and the number of slots changed.
func Apply(c domain.CloseConfig, b Bulk) (domain.CloseConfig, int) {
	return c, 0
}
