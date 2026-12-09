// Package closing resolves who owns each expected monthly data point and
// when it is due. Everything here is pure.
package closing

import (
	"slices"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
)

// Directory holds the tenant's active members for naming owners to one
// reader. It keeps each member's Name and Email apart; whether the email
// may stand in for a missing name depends on the reader.
type Directory struct {
	members    map[string]directoryEntry
	showEmails bool
}

type directoryEntry struct{ name, email string }

// UnnamedMember is the display name of a member with no Name, for a reader
// who may not see member emails or when the member has no email either.
const UnnamedMember = "Unnamed member"

// NewDirectory builds a Directory from memberships, skipping pending
// invitees, for a reader who may see member emails when showEmails is set
// (tenant admins).
func NewDirectory(ms []domain.Membership, showEmails bool) Directory {
	members := make(map[string]directoryEntry, len(ms))
	for _, m := range ms {
		if !m.Pending() {
			members[m.UserID] = directoryEntry{name: m.Name, email: m.Email}
		}
	}
	return Directory{members: members, showEmails: showEmails}
}

// Name returns an active member's display name: their Name; without one,
// their Email when the reader may see emails; else UnnamedMember. It is
// false when userID is not an active member. A user ID is never a name.
func (d Directory) Name(userID string) (string, bool) {
	e, ok := d.members[userID]
	switch {
	case !ok:
		return "", false
	case e.name != "":
		return e.name, true
	case d.showEmails && e.email != "":
		return e.email, true
	}
	return UnnamedMember, true
}

// Owner returns userID as an owner with no Source: OwnerActive with its
// Name when userID is an active member, else OwnerFormer.
func (d Directory) Owner(userID string) Owner {
	if name, ok := d.Name(userID); ok {
		return Owner{UserID: userID, Name: name, State: OwnerActive}
	}
	return Owner{UserID: userID, State: OwnerFormer}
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
	return Assignment{
		MetricKey: m.Key,
		SubjectID: subjectID,
		Period:    data,
		Owner:     OwnerOf(cfg, dir, m.Key, subjectID),
		Due:       DueOf(cfg, cal, m.Key, data),
	}, true
}

// OwnerOf returns who owns metricKey at subjectID, as Resolve does, without
// the period gate: the owner does not depend on the period.
func OwnerOf(cfg domain.CloseConfig, dir Directory, metricKey, subjectID string) Owner {
	mc := cfg.Metrics[metricKey]
	var userID string
	var src OwnerSource
	switch {
	case mc.BySubject[subjectID] != "":
		userID, src = mc.BySubject[subjectID], FromSubject
	case mc.Owner != "":
		userID, src = mc.Owner, FromMetric
	default:
		return Owner{}
	}
	o := dir.Owner(userID)
	o.Source = src
	return o
}

// DueOf returns when metricKey's data for the data period is due, as Resolve
// does, without the period gate: the due date does not depend on the subject.
func DueOf(cfg domain.CloseConfig, cal period.Calendar, metricKey string, data period.Period) Due {
	rule, src := cfg.Metrics[metricKey].Due, DueFromMetric
	if rule.IsZero() {
		rule, src = cfg.Due, DueFromScorecard
	}
	d, ok := DueDate(rule, data, cal)
	if !ok {
		return Due{}
	}
	return Due{Date: d, Rule: rule, Source: src}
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
