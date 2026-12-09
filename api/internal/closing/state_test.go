package closing

import (
	"testing"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
)

func TestStateOf(t *testing.T) {
	due := Due{Date: date(t, "2026-11-11"), Source: DueFromScorecard}
	cases := []struct {
		name       string
		o          Outcome
		overridden bool
		due        Due
		today      string
		want       State
	}{
		{"received", OutcomeReceived, false, due, "2026-11-20", Received},
		{"not applicable", OutcomeNotApplicable, false, due, "2026-11-20", NotApplicable},
		{"overridden", OutcomeReceived, true, due, "2026-11-20", Overridden},
		{"missing before the due date", OutcomeAbsent, false, due, "2026-11-01", Missing},
		{"late after the due date", OutcomeAbsent, false, due, "2026-11-20", Late},
		{"not applicable beats an override", OutcomeNotApplicable, true, due, "2026-11-20", NotApplicable},
		{"an override on an absent input is overridden", OutcomeAbsent, true, due, "2026-11-20", Overridden},
		{"on the due date is missing", OutcomeAbsent, false, due, "2026-11-11", Missing},
		{"the day after the due date is late", OutcomeAbsent, false, due, "2026-11-12", Late},
		{"no due rule is never late", OutcomeAbsent, false, Due{}, "2030-01-01", Missing},
	}
	for _, c := range cases {
		if got := StateOf(c.o, c.overridden, c.due, date(t, c.today)); got != c.want {
			t.Errorf("%s: StateOf = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestToday(t *testing.T) {
	plus5 := time.FixedZone("UTC+5", 5*3600)
	cases := []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, time.November, 11, 23, 59, 59, 0, time.UTC), "2026-11-11"},
		{time.Date(2026, time.November, 12, 0, 0, 0, 0, time.UTC), "2026-11-12"},
		{time.Date(2026, time.November, 12, 3, 0, 0, 0, plus5), "2026-11-11"},
	}
	for _, c := range cases {
		got := Today(c.now)
		if got.String() != c.want || got.Location() != time.UTC || got.Hour() != 0 {
			t.Errorf("Today(%s) = %s, want %s at UTC midnight", c.now, got.Time, c.want)
		}
		if !got.Equal(date(t, c.want).Time) {
			t.Errorf("Today(%s) = %s, not equal to the date %s", c.now, got.Time, c.want)
		}
	}
}

func TestOutcomeOf(t *testing.T) {
	v := 1.0
	stored := map[string]domain.DataPoint{
		"a":  {MeasureKey: "a", Value: &v},
		"b":  {MeasureKey: "b", Value: &v},
		"na": {MeasureKey: "na", NAReason: "no deployments"},
	}
	point := func(k string) (domain.DataPoint, bool) {
		dp, ok := stored[k]
		return dp, ok
	}
	cases := []struct {
		measures []string
		want     Outcome
	}{
		{[]string{"a", "b"}, OutcomeReceived},
		{[]string{"a", "na"}, OutcomeNotApplicable},
		{[]string{"a", "blank"}, OutcomeAbsent},
		{[]string{"na", "blank"}, OutcomeAbsent},
		{[]string{"blank", "na"}, OutcomeAbsent},
	}
	for _, c := range cases {
		if got := OutcomeOf(c.measures, point); got != c.want {
			t.Errorf("OutcomeOf(%v) = %d, want %d", c.measures, got, c.want)
		}
	}
}

func TestDataPeriod(t *testing.T) {
	cal := period.Calendar{FiscalYearStartMonth: time.January}
	monthly := domain.Metric{Key: "m", Frequency: domain.FrequencyMonthly}
	quarterly := domain.Metric{Key: "q", Frequency: domain.FrequencyQuarterly}
	q4 := period.Period{Grain: period.Quarter, FY: 2026, Index: 4}
	cases := []struct {
		name  string
		m     domain.Metric
		month period.Period
		want  period.Period
		ok    bool
	}{
		{"monthly", monthly, month(2026, 10), month(2026, 10), true},
		{"quarterly before the quarter's last month", quarterly, month(2026, 11), period.Period{}, false},
		{"quarterly in the quarter's last month", quarterly, month(2026, 12), q4, true},
		{"not a month", monthly, q4, period.Period{}, false},
		{"unknown frequency", domain.Metric{Key: "x", Frequency: "hourly"}, month(2026, 10), period.Period{}, false},
	}
	for _, c := range cases {
		got, ok := DataPeriod(cal, c.m, c.month)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: DataPeriod = %v, %v; want %v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestStateSet(t *testing.T) {
	var all StateSet
	for _, s := range States {
		if !all.Has(s) {
			t.Errorf("the zero set lacks %d", s)
		}
		if !s.Valid() {
			t.Errorf("state %d is not valid", s)
		}
	}
	if State(0).Valid() {
		t.Error("the zero State is valid")
	}
	some := Of(Missing, Late)
	for _, s := range States {
		if want := s == Missing || s == Late; some.Has(s) != want {
			t.Errorf("Of(Missing, Late).Has(%d) = %v", s, !want)
		}
	}
}

func TestCounts(t *testing.T) {
	var c Counts
	for _, s := range []State{Missing, Late, Late, NotApplicable} {
		c.Add(s)
	}
	if c[Missing] != 1 || c[Late] != 2 || c[Received] != 0 || c[NotApplicable] != 1 || c.Total() != 4 {
		t.Errorf("counts = %v, total %d", c, c.Total())
	}
}
