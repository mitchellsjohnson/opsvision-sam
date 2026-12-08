package rca_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"opsvision/internal/domain"
	"opsvision/internal/rca"
)

func ip(n int) *int { return &n }

func TestStaleReasons(t *testing.T) {
	stored := domain.RCABasis{Display: "99.12%", Status: "Y", Evidence: []string{"incident-tracker:INC-2033", "incident-tracker:INC-2041"}, ReportedMinutes: ip(400)}
	current := domain.RCABasis{Display: "99.06%", Status: "R", Evidence: []string{"incident-tracker:INC-2041", "incident-tracker:INC-2049"}, ReportedMinutes: ip(420)}
	got := rca.StaleReasons(stored, current, label)
	want := []string{
		"The value changed from 99.12% to 99.06%.",
		"The status changed from Yellow to Red.",
		"1 new incident since it was written: INC-2049.",
		"INC-2033 no longer counts.",
		"The reported downtime changed from 6h 40m to 7h 00m.",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reasons =\n%q\nwant\n%q", got, want)
	}

	if r := rca.StaleReasons(stored, stored, label); len(r) != 0 {
		t.Fatalf("equal bases: %q", r)
	}
	// Evidence order does not matter.
	shuffled := stored
	shuffled.Evidence = []string{"incident-tracker:INC-2041", "incident-tracker:INC-2033"}
	if r := rca.StaleReasons(stored, shuffled, label); len(r) != 0 {
		t.Fatalf("reordered evidence: %q", r)
	}

	plural := stored
	plural.Evidence = []string{"incident-tracker:INC-2041", "incident-tracker:INC-2049", "oncall:88412"}
	got = rca.StaleReasons(domain.RCABasis{Display: "99.12%", Status: "Y", Evidence: []string{"a:X-1", "a:X-2"}}, plural, label)
	want = []string{
		"3 new incidents since it was written: INC-2041, INC-2049, 88412.",
		"X-1 and X-2 no longer count.",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("plural reasons = %q, want %q", got, want)
	}

	// Fan-out records read by their group key, as the card shows them.
	fan := rca.StaleReasons(domain.RCABasis{Evidence: []string{"incident-tracker:INC-2041@Webhooks"}},
		domain.RCABasis{Evidence: []string{"incident-tracker:INC-2049@Webhooks", "status-page:sp-7h1q@Webhooks"}}, label)
	if want := []string{"2 new incidents since it was written: INC-2049, sp-7h1q.", "INC-2041 no longer counts."}; !reflect.DeepEqual(fan, want) {
		t.Fatalf("fan-out reasons = %q, want %q", fan, want)
	}
	// One incident is named once, however many services it hit; one that only
	// moved between services is neither new nor gone.
	both := rca.StaleReasons(domain.RCABasis{}, domain.RCABasis{Evidence: []string{"t:INC-2049@Search", "t:INC-2049@Webhooks"}}, label)
	if want := []string{"1 new incident since it was written: INC-2049."}; !reflect.DeepEqual(both, want) {
		t.Fatalf("two services, one incident = %q, want %q", both, want)
	}
	moved := rca.StaleReasons(domain.RCABasis{Evidence: []string{"t:INC-2049@Search"}}, domain.RCABasis{Evidence: []string{"t:INC-2049@Webhooks"}}, label)
	if want := []string{"The attribution changed since it was written."}; !reflect.DeepEqual(moved, want) {
		t.Fatalf("moved between services = %q, want %q", moved, want)
	}

	// Reported minutes appearing or disappearing is not a reason by itself.
	noMinutes := stored
	noMinutes.ReportedMinutes = nil
	if r := rca.StaleReasons(stored, noMinutes, label); len(r) != 0 {
		t.Fatalf("minutes gone: %q", r)
	}
	// Without labels the status keys are used.
	if r := rca.StaleReasons(domain.RCABasis{Status: "Y"}, domain.RCABasis{Status: "R"}, nil); !reflect.DeepEqual(r, []string{"The status changed from Y to R."}) {
		t.Fatalf("no labels: %q", r)
	}
}

// TestStaleReasonsBounded: the reasons name at most five incidents each way,
// each key cut to 128 runes, however many changed or however long their keys.
func TestStaleReasonsBounded(t *testing.T) {
	keys := func(prefix string, n int) []string {
		out := make([]string, 0, n)
		for i := range n {
			out = append(out, fmt.Sprintf("t:%s-%d", prefix, i+1))
		}
		return out
	}
	got := rca.StaleReasons(domain.RCABasis{Evidence: keys("OLD", 7)}, domain.RCABasis{Evidence: keys("NEW", 12)}, nil)
	want := []string{
		"12 new incidents since it was written: NEW-1, NEW-2, NEW-3, NEW-4, NEW-5 and 7 more.",
		"OLD-1, OLD-2, OLD-3, OLD-4, OLD-5 and 2 more no longer count.",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reasons = %q, want %q", got, want)
	}
	long := strings.Repeat("x", 100<<10)
	got = rca.StaleReasons(domain.RCABasis{}, domain.RCABasis{Evidence: []string{"t:" + long}}, nil)
	if want := "1 new incident since it was written: " + strings.Repeat("x", 127) + "…."; len(got) != 1 || got[0] != want {
		t.Errorf("reasons = %.80q (%d bytes), want the key cut to 128 runes", got, len(got[0]))
	}
}

// TestStaleReasonsLongKeys: every key the reasons name is cut to 128 runes,
// added or removed, alone or in a list.
func TestStaleReasonsLongKeys(t *testing.T) {
	long := func(p string) string { return "t:" + p + strings.Repeat("x", 100<<10) }
	cut := func(p string) string { return p + strings.Repeat("x", 127-len(p)) + "…" }
	cases := []struct {
		name            string
		stored, current []string
		want            []string
	}{
		{"one removed", []string{long("A-")}, nil, []string{cut("A-") + " no longer counts."}},
		{"two removed", []string{long("A-"), long("B-")}, nil, []string{cut("A-") + " and " + cut("B-") + " no longer count."}},
		{"two added", nil, []string{long("A-"), long("B-")}, []string{"2 new incidents since it was written: " + cut("A-") + ", " + cut("B-") + "."}},
	}
	for _, c := range cases {
		if got := rca.StaleReasons(domain.RCABasis{Evidence: c.stored}, domain.RCABasis{Evidence: c.current}, nil); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: reasons = %.200q, want %.200q", c.name, got, c.want)
		}
	}
}
