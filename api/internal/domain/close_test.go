package domain

import (
	"reflect"
	"testing"
)

func TestCloseConfigNormalize(t *testing.T) {
	eight := DueRule{Kind: DueBusinessDaysAfterMonthEnd, Days: 8}
	in := CloseConfig{
		ScorecardID: "sc",
		Due:         eight,
		Metrics: map[string]MetricClose{
			"same_due":  {Due: eight},
			"own_due":   {Due: DueRule{Kind: DueBusinessDaysAfterMonthEnd, Days: 3}},
			"redundant": {Owner: "u1", BySubject: map[string]string{"s1": "u1", "s2": "u2", "s3": ""}},
			"empty":     {BySubject: map[string]string{}},
		},
	}
	want := map[string]MetricClose{
		"same_due":  {Due: eight},
		"own_due":   {Due: DueRule{Kind: DueBusinessDaysAfterMonthEnd, Days: 3}},
		"redundant": {Owner: "u1", BySubject: map[string]string{"s1": "u1", "s2": "u2"}},
	}
	got := in.Normalize()
	if !reflect.DeepEqual(got.Metrics, want) {
		t.Errorf("Normalize metrics = %+v, want %+v", got.Metrics, want)
	}
	if len(in.Metrics["redundant"].BySubject) != 3 {
		t.Error("Normalize changed its input")
	}
	if n := got.OverrideCount(); n != 2 {
		t.Errorf("OverrideCount = %d, want 2", n)
	}
}

func TestCloseConfigValidate(t *testing.T) {
	ok := DueRule{Kind: DueBusinessDaysAfterMonthEnd, Days: 25}
	cases := []struct {
		name  string
		cfg   CloseConfig
		valid bool
	}{
		{"empty", CloseConfig{}, true},
		{"rules in range", CloseConfig{Due: DueRule{Kind: DueBusinessDaysAfterMonthEnd, Days: 1}, Metrics: map[string]MetricClose{"m": {Due: ok}}}, true},
		{"days 0", CloseConfig{Due: DueRule{Kind: DueBusinessDaysAfterMonthEnd}}, false},
		{"days 26", CloseConfig{Metrics: map[string]MetricClose{"m": {Due: DueRule{Kind: DueBusinessDaysAfterMonthEnd, Days: 26}}}}, false},
		{"unknown kind", CloseConfig{Due: DueRule{Kind: "calendar_days", Days: 3}}, false},
		{"empty subject owner", CloseConfig{Metrics: map[string]MetricClose{"m": {BySubject: map[string]string{"s": ""}}}}, false},
	}
	for _, c := range cases {
		if err := c.cfg.Validate(); (err == nil) != c.valid {
			t.Errorf("%s: Validate() = %v, want valid %v", c.name, err, c.valid)
		}
	}
}
