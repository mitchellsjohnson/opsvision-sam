package periodlock

import (
	"errors"
	"slices"
	"testing"

	"opsvision/internal/domain"
	"opsvision/internal/period"
)

func m(fy, i int) period.Period { return period.Period{Grain: period.Month, FY: fy, Index: i} }
func q(fy, i int) period.Period { return period.Period{Grain: period.Quarter, FY: fy, Index: i} }
func h(fy, i int) period.Period { return period.Period{Grain: period.Half, FY: fy, Index: i} }
func y(fy int) period.Period    { return period.Period{Grain: period.Year, FY: fy} }

// Locks: 2026-M03 (end of Q1), 2026-M10 (start of Q4), 2026-M12 (end of
// Q4, H2 and the year).
func testSet() Set {
	return New([]domain.PeriodLock{
		{ScorecardID: "sc", Period: m(2026, 12), Reason: "year end"},
		{ScorecardID: "sc", Period: m(2026, 3)},
		{ScorecardID: "sc", Period: m(2026, 10)},
	})
}

func TestCovering(t *testing.T) {
	s := testSet()
	cases := []struct {
		p    period.Period
		want period.Period
		ok   bool
	}{
		{m(2026, 10), m(2026, 10), true},
		{m(2026, 11), period.Period{}, false},
		{q(2026, 1), m(2026, 3), true},
		{q(2026, 4), m(2026, 12), true},
		{q(2026, 2), period.Period{}, false},
		{h(2026, 2), m(2026, 12), true},
		{h(2026, 1), period.Period{}, false},
		{y(2026), m(2026, 12), true},
		{y(2025), period.Period{}, false},
		{m(2027, 10), period.Period{}, false},
	}
	for _, c := range cases {
		l, ok := s.Covering(c.p)
		if ok != c.ok || l.Period != c.want {
			t.Errorf("Covering(%s) = %s, %v; want %s, %v", c.p, l.Period, ok, c.want, c.ok)
		}
	}
	if l, _ := s.Covering(y(2026)); l.Reason != "year end" {
		t.Errorf("Covering(2026-FY) reason = %q, want the M12 lock's", l.Reason)
	}
	if _, ok := (Set{}).Covering(m(2026, 10)); ok {
		t.Error("the zero Set locks a month")
	}
}

func TestMonths(t *testing.T) {
	got := testSet().Months(y(2026), m(2026, 11), m(2026, 10), q(2026, 4), m(2026, 3), q(2026, 1))
	want := []period.Period{m(2026, 3), m(2026, 10), m(2026, 12)}
	if !slices.Equal(got, want) {
		t.Errorf("Months = %v, want %v", got, want)
	}
	if got := testSet().Months(m(2026, 11), q(2026, 2)); len(got) != 0 {
		t.Errorf("Months of open periods = %v, want none", got)
	}
}

func TestRefuse(t *testing.T) {
	s := testSet()
	if err := s.Refuse(true, m(2026, 10), y(2026)); err != nil {
		t.Errorf("admin refused: %v", err)
	}
	if err := s.Refuse(false, m(2026, 11), q(2026, 2)); err != nil {
		t.Errorf("open months refused: %v", err)
	}
	var r *Refusal
	if err := s.Refuse(false, q(2026, 4), m(2026, 11), m(2026, 10)); !errors.As(err, &r) {
		t.Fatalf("contributor into locked months: err = %v, want *Refusal", err)
	}
	if want := []period.Period{m(2026, 10), m(2026, 12)}; !slices.Equal(r.Months, want) {
		t.Errorf("refused months = %v, want %v", r.Months, want)
	}
}

func TestFrozen(t *testing.T) {
	s := testSet()
	cases := []struct {
		name  string
		wrote []period.Period
		p     period.Period
		want  bool
	}{
		{"locked month", nil, m(2026, 10), true},
		{"open month", nil, m(2026, 11), false},
		{"quarter ending in a locked month", nil, q(2026, 4), true},
		{"quarter ending in an open month", nil, q(2026, 2), false},
		{"month the admin wrote", []period.Period{m(2026, 10)}, m(2026, 10), false},
		{"other locked month than the one written", []period.Period{m(2026, 10)}, m(2026, 12), true},
		{"year ending in the month written", []period.Period{m(2026, 12)}, y(2026), false},
		{"month whose quarter was written", []period.Period{q(2026, 4)}, m(2026, 12), false},
	}
	for _, c := range cases {
		if got := s.Frozen(c.wrote...)(c.p); got != c.want {
			t.Errorf("%s: Frozen(%v)(%s) = %v, want %v", c.name, c.wrote, c.p, got, c.want)
		}
	}
}
