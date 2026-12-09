package domain

import (
	"encoding/json"
	"errors"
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

// MaxCloseConfigSize caps the JSON encoding of a close config's due rules
// and metrics in bytes, so it fits one store item with its keys.
const MaxCloseConfigSize = 380_000

// ErrCloseConfigTooLarge is a close config over MaxOwnerOverrides or
// MaxCloseConfigSize.
var ErrCloseConfigTooLarge = errors.New("close config is too large")

// FieldProblem is one invalid field of a value.
type FieldProblem struct {
	Field, Message string
}

// DueRule says when a period's data is due. The zero value means no rule.
type DueRule struct {
	Kind DueRuleKind `json:"kind"`
	Days int         `json:"days"`
}

// IsZero reports whether r is the absent rule.
func (r DueRule) IsZero() bool { return r == DueRule{} }

// Problems lists what makes a non-zero rule invalid: an unknown kind, or
// Days outside MinDueDays..MaxDueDays. Field is the rule's JSON key.
func (r DueRule) Problems() []FieldProblem {
	var out []FieldProblem
	if r.Kind != DueBusinessDaysAfterMonthEnd {
		out = append(out, FieldProblem{"kind", fmt.Sprintf("must be %q", DueBusinessDaysAfterMonthEnd)})
	}
	if r.Days < MinDueDays || r.Days > MaxDueDays {
		out = append(out, FieldProblem{"days", fmt.Sprintf("must be between %d and %d", MinDueDays, MaxDueDays)})
	}
	return out
}

// Validate checks a non-zero rule; see Problems.
func (r DueRule) Validate() error {
	var errs []error
	for _, p := range r.Problems() {
		errs = append(errs, fmt.Errorf("%s: %s", p.Field, p.Message))
	}
	return errors.Join(errs...)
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

// Validate checks every due rule, that no subject override is empty, and
// that c is within MaxOwnerOverrides and MaxCloseConfigSize
// (ErrCloseConfigTooLarge).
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
	if n := c.OverrideCount(); n > MaxOwnerOverrides {
		return fmt.Errorf("%w: %d subject owners, over the limit of %d", ErrCloseConfigTooLarge, n, MaxOwnerOverrides)
	}
	if n := c.Size(); n > MaxCloseConfigSize {
		return fmt.Errorf("%w: %d bytes, over the limit of %d", ErrCloseConfigTooLarge, n, MaxCloseConfigSize)
	}
	return nil
}

type closeBody struct {
	Due     DueRule                `json:"due,omitzero"`
	Metrics map[string]MetricClose `json:"metrics,omitempty"`
}

// Body is the JSON encoding of c's due rules and metrics, the part of c
// that MaxCloseConfigSize bounds and a store keeps as one value.
func (c CloseConfig) Body() []byte {
	b, err := json.Marshal(closeBody{c.Due, c.Metrics})
	if err != nil {
		panic("domain: encode a close config: " + err.Error())
	}
	return b
}

// SetBody sets c's due rules and metrics from b, an encoding from Body.
func (c *CloseConfig) SetBody(b []byte) error {
	var cb closeBody
	if err := json.Unmarshal(b, &cb); err != nil {
		return err
	}
	c.Due, c.Metrics = cb.Due, cb.Metrics
	return nil
}

// Size is the length of Body.
func (c CloseConfig) Size() int { return len(c.Body()) }

// Normalize returns a deep copy of c without empty entries: subject
// overrides with no owner and metrics left with nothing set. A value equal
// to the default it overrides is kept, so it stays put when the default
// changes.
func (c CloseConfig) Normalize() CloseConfig {
	out := c
	out.Metrics = nil
	for k, m := range c.Metrics {
		var by map[string]string
		for s, o := range m.BySubject {
			if o == "" {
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
