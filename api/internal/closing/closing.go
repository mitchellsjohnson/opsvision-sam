// Package closing resolves who owns each expected monthly data point and
// when it is due. Everything here is pure.
package closing

import (
	"slices"
	"strings"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

// Directory maps the tenant's active members to display names.
type Directory struct {
	names map[string]string
}

// UnnamedMember is the display name of a member with no Name for a reader
// who may not see member emails.
const UnnamedMember = "Unnamed member"

// NewDirectory builds a Directory from memberships, skipping pending invitees.
// A member's name is their Name. Without one it is their Email, else their
// UserID, when withEmails is set (for readers who may see member emails),
// and UnnamedMember otherwise.
func NewDirectory(ms []domain.Membership, withEmails bool) Directory {
	names := make(map[string]string, len(ms))
	for _, m := range ms {
		if strings.HasPrefix(m.UserID, store.PendingUserPrefix) {
			continue
		}
		name := m.Name
		switch {
		case name != "":
		case !withEmails:
			name = UnnamedMember
		case m.Email != "":
			name = m.Email
		default:
			name = m.UserID
		}
		names[m.UserID] = name
	}
	return Directory{names: names}
}

// Name returns an active member's display name; false when userID is not one.
func (d Directory) Name(userID string) (string, bool) {
	n, ok := d.names[userID]
	return n, ok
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
// it is due. It is false when month is not a month, the metric's frequency is
// unknown, or month is not the last month of the metric's period. A subject
// override beats the metric default owner; an owner who is not in dir is
// OwnerFormer, with no fall back to the default.
func Resolve(cfg domain.CloseConfig, dir Directory, cal period.Calendar, m domain.Metric, subjectID string, month period.Period) (Assignment, bool) {
	if month.Grain != period.Month {
		return Assignment{}, false
	}
	g, ok := m.Frequency.Grain()
	if !ok {
		return Assignment{}, false
	}
	data := cal.Parent(month, g)
	if ms := cal.Months(data); len(ms) == 0 || ms[len(ms)-1] != month {
		return Assignment{}, false
	}
	mc := cfg.Metrics[m.Key]
	a := Assignment{MetricKey: m.Key, SubjectID: subjectID, Period: data}
	switch {
	case mc.BySubject[subjectID] != "":
		a.Owner = Owner{UserID: mc.BySubject[subjectID], Source: FromSubject}
	case mc.Owner != "":
		a.Owner = Owner{UserID: mc.Owner, Source: FromMetric}
	}
	if a.Owner.Source != FromNone {
		if name, ok := dir.Name(a.Owner.UserID); ok {
			a.Owner.Name, a.Owner.State = name, OwnerActive
		} else {
			a.Owner.State = OwnerFormer
		}
	}
	rule, src := mc.Due, DueFromMetric
	if rule.IsZero() {
		rule, src = cfg.Due, DueFromScorecard
	}
	if d, ok := DueDate(rule, data, cal); ok {
		a.Due = Due{Date: d, Rule: rule, Source: src}
	}
	return a, true
}

// BusinessDaysAfter returns the n-th Monday to Friday strictly after lastDay
// (n >= 1). There is no holiday calendar.
func BusinessDaysAfter(lastDay domain.Date, n int) domain.Date {
	d := lastDay
	for n > 0 {
		d = d.AddDays(1)
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			n--
		}
	}
	return d
}

// DueDate returns when data for p is due under r, counting from the last
// calendar day of p. It is false for a zero or invalid rule.
func DueDate(r domain.DueRule, p period.Period, cal period.Calendar) (domain.Date, bool) {
	if r.IsZero() || r.Validate() != nil {
		return domain.Date{}, false
	}
	last := domain.Date{Time: cal.End(p).AddDate(0, 0, -1)}
	return BusinessDaysAfter(last, r.Days), true
}

// Bulk is one bulk owner assignment.
type Bulk struct {
	// Owner is the user to assign; "" unassigns.
	Owner string
	// Metrics are the metric keys to change.
	Metrics []string
	// Subjects nil sets the metrics' default owners. Otherwise it maps each
	// metric key to the subjects to set, already limited to where the metric
	// is reported.
	Subjects map[string][]string
}

// Apply returns c with b applied and normalized, and the number of owner
// slots whose stored value changed. Applying the same Bulk twice changes
// nothing the second time.
func Apply(c domain.CloseConfig, b Bulk) (domain.CloseConfig, int) {
	out := c.Normalize()
	if out.Metrics == nil {
		out.Metrics = map[string]domain.MetricClose{}
	}
	changed := 0
	seen := map[string]bool{}
	for _, k := range b.Metrics {
		if seen[k] {
			continue
		}
		seen[k] = true
		mc := out.Metrics[k]
		if b.Subjects == nil {
			if mc.Owner != b.Owner {
				mc.Owner = b.Owner
				changed++
			}
			out.Metrics[k] = mc
			continue
		}
		subjects := slices.Clone(b.Subjects[k])
		slices.Sort(subjects)
		for _, s := range slices.Compact(subjects) {
			if mc.BySubject[s] == b.Owner {
				continue
			}
			changed++
			if b.Owner == "" {
				delete(mc.BySubject, s)
				continue
			}
			if mc.BySubject == nil {
				mc.BySubject = map[string]string{}
			}
			mc.BySubject[s] = b.Owner
		}
		out.Metrics[k] = mc
	}
	return out.Normalize(), changed
}
