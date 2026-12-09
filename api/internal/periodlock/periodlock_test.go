package periodlock

import (
	"errors"
	"slices"
	"testing"

	"opsvision/internal/domain"
	"opsvision/internal/period"
	"opsvision/internal/store"
)

func m(fy, i int) period.Period { return period.Period{Grain: period.Month, FY: fy, Index: i} }
func q(fy, i int) period.Period { return period.Period{Grain: period.Quarter, FY: fy, Index: i} }
func h(fy, i int) period.Period { return period.Period{Grain: period.Half, FY: fy, Index: i} }
func y(fy int) period.Period    { return period.Period{Grain: period.Year, FY: fy} }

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

func TestUnion(t *testing.T) {
	a := New([]domain.PeriodLock{{ScorecardID: "sc", Period: m(2026, 3), Reason: "a"}, {ScorecardID: "sc", Period: m(2026, 10), Reason: "a"}})
	b := New([]domain.PeriodLock{{ScorecardID: "sc", Period: m(2026, 10), Reason: "b"}, {ScorecardID: "sc", Period: m(2026, 12), Reason: "b"}})
	u := a.Union(b)
	if got, want := u.Months(m(2026, 3), m(2026, 10), m(2026, 11), m(2026, 12)), []period.Period{m(2026, 3), m(2026, 10), m(2026, 12)}; !slices.Equal(got, want) {
		t.Errorf("union months = %v, want %v", got, want)
	}
	if l, _ := u.Covering(m(2026, 10)); l.Reason != "b" {
		t.Errorf("union lock of 2026-M10 has reason %q, want the argument's", l.Reason)
	}
	if _, ok := a.Covering(m(2026, 12)); ok {
		t.Error("Union changed its receiver")
	}
	if got := (Set{}).Union(b).Months(m(2026, 10), m(2026, 12)); len(got) != 2 {
		t.Errorf("zero Set union months = %v, want both of the argument's", got)
	}
	if got := a.Union(Set{}).Months(m(2026, 3), m(2026, 10)); len(got) != 2 {
		t.Errorf("union with the zero Set months = %v, want both of the receiver's", got)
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
	var r *store.PeriodLockedError
	if err := s.Refuse(false, q(2026, 4), m(2026, 11), m(2026, 10)); !errors.As(err, &r) {
		t.Fatalf("contributor into locked months: err = %v, want *store.PeriodLockedError", err)
	}
	if want := []period.Period{m(2026, 10), m(2026, 12)}; !slices.Equal(r.Months, want) {
		t.Errorf("refused months = %v, want %v", r.Months, want)
	}
}
