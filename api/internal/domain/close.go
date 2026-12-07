package domain

import (
	"fmt"
	"maps"
	"time"

	"opsvision/internal/period"
)

// DueRuleKind names how a due date is computed from the close of a period.
type DueRuleKind string

// DueBusinessDaysAfterMonthEnd counts Mon-Fri days after the last calendar
// day of the period's final month.
const DueBusinessDaysAfterMonthEnd DueRuleKind = "business_days_after_month_end"

// Bounds for DueRule.Days.
const (
	MinDueDays = 1
	MaxDueDays = 25
)

// MaxOwnerOverrides caps the per-subject owner overrides one scorecard close
// config may hold, so the stored config stays inside one store item.
const MaxOwnerOverrides = 3000

// DueRule says when a period's data is due. The zero value means no rule.
type DueRule struct {
	Kind DueRuleKind `json:"kind"`
	Days int         `json:"days"`
}

// IsZero reports whether r is the absent rule.
func (r DueRule) IsZero() bool { return r == DueRule{} }

// Validate checks a non-zero rule: a known kind and Days in MinDueDays..MaxDueDays.
func (r DueRule) Validate() error {
	if r.Kind != DueBusinessDaysAfterMonthEnd {
		return fmt.Errorf("unknown due rule kind %q", r.Kind)
	}
	if r.Days < MinDueDays || r.Days > MaxDueDays {
		return fmt.Errorf("days must be between %d and %d", MinDueDays, MaxDueDays)
	}
	return nil
}

// MetricClose is one metric's close settings. Precedence is the nesting:
// BySubject[s] beats Owner, which beats unassigned; Due beats the scorecard Due.
type MetricClose struct {
	Due       DueRule           `json:"due,omitzero"`
	Owner     string            `json:"owner,omitempty"`
	BySubject map[string]string `json:"bySubject,omitempty"`
}

func (m MetricClose) isZero() bool {
	return m.Due.IsZero() && m.Owner == "" && len(m.BySubject) == 0
}

// CloseConfig is a scorecard's owners and due rules, keyed by metric key.
type CloseConfig struct {
	ScorecardID string                 `json:"scorecardId"`
	Due         DueRule                `json:"due,omitzero"`
	Metrics     map[string]MetricClose `json:"metrics,omitempty"`
	Revision    int                    `json:"revision"`
	UpdatedBy   string                 `json:"updatedBy,omitempty"`
	UpdatedAt   time.Time              `json:"updatedAt,omitzero"`
}

// Validate checks every due rule and that no subject override is empty.
func (c CloseConfig) Validate() error {
	if !c.Due.IsZero() {
		if err := c.Due.Validate(); err != nil {
			return fmt.Errorf("due: %w", err)
		}
	}
	for k, m := range c.Metrics {
		if !m.Due.IsZero() {
			if err := m.Due.Validate(); err != nil {
				return fmt.Errorf("metrics[%s].due: %w", k, err)
			}
		}
		for s, o := range m.BySubject {
			if o == "" {
				return fmt.Errorf("metrics[%s].bySubject[%s]: owner is required", k, s)
			}
		}
	}
	return nil
}

// Normalize returns a deep copy of c with redundant entries removed: subject
// overrides that are empty or equal the metric owner, metric due rules equal
// to the scorecard rule, and metrics left with nothing set.
func (c CloseConfig) Normalize() CloseConfig {
	out := c
	out.Metrics = nil
	for k, m := range c.Metrics {
		if m.Due == c.Due {
			m.Due = DueRule{}
		}
		var by map[string]string
		for s, o := range m.BySubject {
			if o == "" || o == m.Owner {
				continue
			}
			if by == nil {
				by = make(map[string]string, len(m.BySubject))
			}
			by[s] = o
		}
		m.BySubject = by
		if m.isZero() {
			continue
		}
		if out.Metrics == nil {
			out.Metrics = make(map[string]MetricClose, len(c.Metrics))
		}
		out.Metrics[k] = m
	}
	return out
}

// Clone returns a deep copy of c.
func (c CloseConfig) Clone() CloseConfig {
	out := c
	if c.Metrics != nil {
		out.Metrics = make(map[string]MetricClose, len(c.Metrics))
		for k, m := range c.Metrics {
			m.BySubject = maps.Clone(m.BySubject)
			out.Metrics[k] = m
		}
	}
	return out
}

// OverrideCount returns the number of per-subject owner overrides.
func (c CloseConfig) OverrideCount() int {
	n := 0
	for _, m := range c.Metrics {
		n += len(m.BySubject)
	}
	return n
}

// Grain returns the period grain a metric of frequency f is reported at.
func (f Frequency) Grain() (period.Grain, bool) {
	switch f {
	case FrequencyMonthly:
		return period.Month, true
	case FrequencyQuarterly:
		return period.Quarter, true
	case FrequencyBiannual:
		return period.Half, true
	case FrequencyAnnual:
		return period.Year, true
	}
	return 0, false
}
