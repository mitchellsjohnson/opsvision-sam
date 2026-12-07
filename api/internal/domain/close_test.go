package domain

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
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

	owner := func(n int) CloseConfig {
		return CloseConfig{Metrics: map[string]MetricClose{"m": {Owner: strings.Repeat("u", n)}}}
	}
	const wrap = len(`{"metrics":{"m":{"owner":""}}}`)
	if c := owner(MaxCloseConfigSize - wrap); c.Size() != MaxCloseConfigSize || c.Validate() != nil {
		t.Errorf("config of exactly %d bytes: size %d, Validate() = %v", MaxCloseConfigSize, c.Size(), c.Validate())
	}
	if err := owner(MaxCloseConfigSize - wrap + 1).Validate(); !errors.Is(err, ErrCloseConfigTooLarge) {
		t.Errorf("one byte over: Validate() = %v, want ErrCloseConfigTooLarge", err)
	}
	many := CloseConfig{Metrics: map[string]MetricClose{"m": {BySubject: map[string]string{}}}}
	for i := range MaxOwnerOverrides {
		many.Metrics["m"].BySubject[fmt.Sprint(i)] = "u"
	}
	if err := many.Validate(); err != nil {
		t.Errorf("%d overrides: %v", MaxOwnerOverrides, err)
	}
	many.Metrics["m"].BySubject["one-more"] = "u"
	if err := many.Validate(); !errors.Is(err, ErrCloseConfigTooLarge) {
		t.Errorf("%d overrides: Validate() = %v, want ErrCloseConfigTooLarge", MaxOwnerOverrides+1, err)
	}
}

func TestDueRuleProblems(t *testing.T) {
	cases := []struct {
		rule DueRule
		want []FieldProblem
	}{
		{DueRule{Kind: DueBusinessDaysAfterMonthEnd, Days: 1}, nil},
		{DueRule{Kind: DueBusinessDaysAfterMonthEnd, Days: 25}, nil},
		{DueRule{Kind: DueBusinessDaysAfterMonthEnd, Days: 26}, []FieldProblem{{"days", "must be between 1 and 25"}}},
		{DueRule{Kind: "calendar_days", Days: 0}, []FieldProblem{
			{"kind", `must be "business_days_after_month_end"`}, {"days", "must be between 1 and 25"},
		}},
	}
	for _, c := range cases {
		if got := c.rule.Problems(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: Problems() = %+v, want %+v", c.rule, got, c.want)
		}
		if err := c.rule.Validate(); (err == nil) != (c.want == nil) {
			t.Errorf("%+v: Validate() = %v", c.rule, err)
		}
	}
}
