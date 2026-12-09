package closing

import (
	"reflect"
	"testing"
	"time"

	"opsvision/internal/domain"
	"opsvision/internal/period"
)

func date(t *testing.T, s string) domain.Date {
	t.Helper()
	d, err := domain.ParseDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestBusinessDaysAfter(t *testing.T) {
	cases := []struct {
		last   string
		endsOn time.Weekday
		n      int
		want   string
	}{
		{"2026-07-31", time.Friday, 8, "2026-08-12"},
		{"2026-10-31", time.Saturday, 8, "2026-11-11"},
		{"2026-05-31", time.Sunday, 8, "2026-06-10"},
		{"2025-01-31", time.Friday, 1, "2025-02-03"},
		{"2026-02-28", time.Saturday, 1, "2026-03-02"},
		{"2028-02-29", time.Tuesday, 1, "2028-03-01"},
		{"2028-02-29", time.Tuesday, 8, "2028-03-10"},
		{"2027-02-28", time.Sunday, 1, "2027-03-01"},
		{"2026-12-31", time.Thursday, 8, "2027-01-12"},
		{"2026-07-31", time.Friday, 25, "2026-09-04"},
		{"2026-10-31", time.Saturday, 25, "2026-12-04"},
	}
	for _, c := range cases {
		if wd := date(t, c.last).Weekday(); wd != c.endsOn {
			t.Fatalf("fixture %s falls on %s, not %s", c.last, wd, c.endsOn)
		}
		got := BusinessDaysAfter(date(t, c.last), c.n)
		if got.String() != c.want {
			t.Errorf("BusinessDaysAfter(%s, %d) = %s, want %s", c.last, c.n, got, c.want)
		}
	}
}

func TestDueDate(t *testing.T) {
	eight := domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 8}
	cases := []struct {
		name string
		rule domain.DueRule
		p    period.Period
		cal  period.Calendar
		want string
		ok   bool
	}{
		{"december month", eight, period.Period{Grain: period.Month, FY: 2026, Index: 12}, period.Calendar{}, "2027-01-12", true},
		{"february leap month", domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 1}, period.Period{Grain: period.Month, FY: 2028, Index: 2}, period.Calendar{}, "2028-03-01", true},
		{"april fiscal quarter", eight, period.Period{Grain: period.Quarter, FY: 2027, Index: 1}, period.Calendar{FiscalYearStartMonth: time.April}, "2026-07-10", true},
		{"zero rule", domain.DueRule{}, period.Period{Grain: period.Month, FY: 2026, Index: 7}, period.Calendar{}, "", false},
		{"days out of range", domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 26}, period.Period{Grain: period.Month, FY: 2026, Index: 7}, period.Calendar{}, "", false},
	}
	for _, c := range cases {
		got, ok := DueDate(c.rule, c.p, c.cal)
		if ok != c.ok || got.String() != c.want {
			t.Errorf("%s: DueDate = %s, %v; want %s, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func month(fy, i int) period.Period { return period.Period{Grain: period.Month, FY: fy, Index: i} }

func TestResolve(t *testing.T) {
	dir := NewDirectory([]domain.Membership{
		{UserID: "u-ann", Name: "Ann"},
		{UserID: "u-bob", Email: "bob@example.com"},
		{UserID: "u-cy"},
		{UserID: "pending:dee@example.com", Email: "dee@example.com"},
	}, true)
	eight := domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 8}
	ten := domain.DueRule{Kind: domain.DueBusinessDaysAfterMonthEnd, Days: 10}
	cfg := domain.CloseConfig{
		Due: eight,
		Metrics: map[string]domain.MetricClose{
			"uptime":  {Owner: "u-ann", BySubject: map[string]string{"pay": "u-bob", "old": "u-gone"}},
			"quality": {Due: ten, Owner: "u-gone"},
			"pend":    {Owner: "pending:dee@example.com"},
			"cy":      {Owner: "u-cy"},
			"qtr":     {Owner: "u-ann"},
		},
	}
	cal := period.Calendar{}
	monthly := func(k string) domain.Metric { return domain.Metric{Key: k, Frequency: domain.FrequencyMonthly} }
	jul := month(2026, 7)

	cases := []struct {
		name    string
		m       domain.Metric
		subject string
		month   period.Period
		ok      bool
		owner   Owner
		due     Due
		period  period.Period
	}{
		{"subject override beats default", monthly("uptime"), "pay", jul, true,
			Owner{UserID: "u-bob", Name: "bob@example.com", State: OwnerActive, Source: FromSubject},
			Due{Date: date(t, "2026-08-12"), Rule: eight, Source: DueFromScorecard}, jul},
		{"metric default", monthly("uptime"), "data", jul, true,
			Owner{UserID: "u-ann", Name: "Ann", State: OwnerActive, Source: FromMetric},
			Due{Date: date(t, "2026-08-12"), Rule: eight, Source: DueFromScorecard}, jul},
		{"former subject owner keeps the user", monthly("uptime"), "old", jul, true,
			Owner{UserID: "u-gone", State: OwnerFormer, Source: FromSubject},
			Due{Date: date(t, "2026-08-12"), Rule: eight, Source: DueFromScorecard}, jul},
		{"metric due override, former default owner", monthly("quality"), "data", jul, true,
			Owner{UserID: "u-gone", State: OwnerFormer, Source: FromMetric},
			Due{Date: date(t, "2026-08-14"), Rule: ten, Source: DueFromMetric}, jul},
		{"pending invitee is not a member", monthly("pend"), "data", jul, true,
			Owner{UserID: "pending:dee@example.com", State: OwnerFormer, Source: FromMetric},
			Due{Date: date(t, "2026-08-12"), Rule: eight, Source: DueFromScorecard}, jul},
		{"no name and no email is unnamed, never the user ID", monthly("cy"), "data", jul, true,
			Owner{UserID: "u-cy", Name: UnnamedMember, State: OwnerActive, Source: FromMetric},
			Due{Date: date(t, "2026-08-12"), Rule: eight, Source: DueFromScorecard}, jul},
		{"unknown metric gets the defaults", monthly("nobody"), "data", jul, true,
			Owner{},
			Due{Date: date(t, "2026-08-12"), Rule: eight, Source: DueFromScorecard}, jul},
		{"quarterly in its last month", domain.Metric{Key: "qtr", Frequency: domain.FrequencyQuarterly}, "data", month(2026, 9), true,
			Owner{UserID: "u-ann", Name: "Ann", State: OwnerActive, Source: FromMetric},
			Due{Date: date(t, "2026-10-12"), Rule: eight, Source: DueFromScorecard}, period.Period{Grain: period.Quarter, FY: 2026, Index: 3}},
		{"quarterly outside its last month", domain.Metric{Key: "qtr", Frequency: domain.FrequencyQuarterly}, "data", month(2026, 8), false, Owner{}, Due{}, period.Period{}},
		{"annual outside its last month", domain.Metric{Key: "qtr", Frequency: domain.FrequencyAnnual}, "data", jul, false, Owner{}, Due{}, period.Period{}},
		{"not a month", monthly("uptime"), "data", period.Period{Grain: period.Quarter, FY: 2026, Index: 3}, false, Owner{}, Due{}, period.Period{}},
		{"unknown frequency", domain.Metric{Key: "uptime", Frequency: "weekly"}, "data", jul, false, Owner{}, Due{}, period.Period{}},
	}
	for _, c := range cases {
		a, ok := Resolve(cfg, dir, cal, c.m, c.subject, c.month)
		if ok != c.ok {
			t.Errorf("%s: ok = %v, want %v", c.name, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		want := Assignment{MetricKey: c.m.Key, SubjectID: c.subject, Period: c.period, Owner: c.owner, Due: c.due}
		if !reflect.DeepEqual(a, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, a, want)
		}
		if o := OwnerOf(cfg, dir, c.m.Key, c.subject); o != c.owner {
			t.Errorf("%s: OwnerOf = %+v, want %+v", c.name, o, c.owner)
		}
		if d := DueOf(cfg, cal, c.m.Key, c.period); d != c.due {
			t.Errorf("%s: DueOf = %+v, want %+v", c.name, d, c.due)
		}
	}

	noDue, _ := Resolve(domain.CloseConfig{}, dir, cal, monthly("uptime"), "data", jul)
	if noDue.Due != (Due{}) {
		t.Errorf("no rules: due = %+v, want none", noDue.Due)
	}
}

func TestApply(t *testing.T) {
	base := domain.CloseConfig{
		ScorecardID: "sc",
		Revision:    4,
		Metrics: map[string]domain.MetricClose{
			"a": {Owner: "u1", BySubject: map[string]string{"s1": "u2"}},
		},
	}
	cases := []struct {
		name    string
		bulk    Bulk
		want    map[string]domain.MetricClose
		changed int
	}{
		{"set default owners",
			Bulk{Owner: "u3", Metrics: []string{"a", "b", "a"}},
			map[string]domain.MetricClose{"a": {Owner: "u3", BySubject: map[string]string{"s1": "u2"}}, "b": {Owner: "u3"}}, 2},
		{"clear default owners",
			Bulk{Metrics: []string{"a", "b"}},
			map[string]domain.MetricClose{"a": {BySubject: map[string]string{"s1": "u2"}}}, 1},
		{"set subject owners",
			Bulk{Owner: "u2", Metrics: []string{"a", "b"}, Subjects: map[string][]string{"a": {"s1", "s2", "s2"}, "b": {"s3"}}},
			map[string]domain.MetricClose{"a": {Owner: "u1", BySubject: map[string]string{"s1": "u2", "s2": "u2"}}, "b": {BySubject: map[string]string{"s3": "u2"}}}, 2},
		{"subject owner equal to the default is kept",
			Bulk{Owner: "u1", Metrics: []string{"a"}, Subjects: map[string][]string{"a": {"s1", "s2"}}},
			map[string]domain.MetricClose{"a": {Owner: "u1", BySubject: map[string]string{"s1": "u1", "s2": "u1"}}}, 2},
		{"unassign subjects falls back to the default",
			Bulk{Metrics: []string{"a"}, Subjects: map[string][]string{"a": {"s1", "s9"}}},
			map[string]domain.MetricClose{"a": {Owner: "u1"}}, 1},
		{"metric without subjects",
			Bulk{Owner: "u5", Metrics: []string{"a"}, Subjects: map[string][]string{}},
			map[string]domain.MetricClose{"a": {Owner: "u1", BySubject: map[string]string{"s1": "u2"}}}, 0},
	}
	for _, c := range cases {
		before := base.Clone()
		got, changed := Apply(base, c.bulk)
		if !reflect.DeepEqual(base, before) {
			t.Fatalf("%s: Apply changed its input", c.name)
		}
		if changed != c.changed {
			t.Errorf("%s: changed = %d, want %d", c.name, changed, c.changed)
		}
		if got.ScorecardID != "sc" || got.Revision != 4 {
			t.Errorf("%s: header = %q rev %d, want kept", c.name, got.ScorecardID, got.Revision)
		}
		if len(c.want) == 0 {
			c.want = nil
		}
		if !reflect.DeepEqual(got.Metrics, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got.Metrics, c.want)
		}
		again, changed2 := Apply(got, c.bulk)
		if changed2 != 0 || !reflect.DeepEqual(again, got) {
			t.Errorf("%s: second Apply changed %d, config %+v", c.name, changed2, again.Metrics)
		}
	}
}

func TestNewDirectoryNames(t *testing.T) {
	ms := []domain.Membership{
		{UserID: "u-ann", Name: "Ann", Email: "ann@example.com"},
		{UserID: "u-bob", Email: "bob@example.com"},
		{UserID: "u-cy"},
	}
	for _, c := range []struct {
		showEmails bool
		want       map[string]string
	}{
		{true, map[string]string{"u-ann": "Ann", "u-bob": "bob@example.com", "u-cy": UnnamedMember}},
		{false, map[string]string{"u-ann": "Ann", "u-bob": UnnamedMember, "u-cy": UnnamedMember}},
	} {
		dir := NewDirectory(ms, c.showEmails)
		for id, want := range c.want {
			if got, ok := dir.Name(id); !ok || got != want {
				t.Errorf("showEmails %v: Name(%s) = %q, %v; want %q", c.showEmails, id, got, ok, want)
			}
		}
		if _, ok := dir.Name("u-gone"); ok {
			t.Errorf("showEmails %v: a non-member has a name", c.showEmails)
		}
	}
}
