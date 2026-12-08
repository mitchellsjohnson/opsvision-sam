package xlsx

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEcho(t *testing.T) {
	exact := strings.Repeat("é", EchoRunes)
	for _, tc := range []struct{ name, in, want string }{
		{"empty", "", ""},
		{"short", "about 12", "about 12"},
		{"exactly the limit", exact, exact},
		{"one over", exact + "x", exact + "…"},
		{"huge", strings.Repeat("x", 1<<20), strings.Repeat("x", EchoRunes) + "…"},
	} {
		if got := Echo(tc.in); got != tc.want {
			t.Errorf("%s: Echo = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := Echo(strings.Repeat("日", 100)); utf8.RuneCountInString(got) != EchoRunes+1 || !utf8.ValidString(got) {
		t.Errorf("Echo of wide runes = %q", got)
	}
}

func TestEchoDoesNotReadPastTheLimit(t *testing.T) {
	s := strings.Repeat("x", 1<<20)
	if allocs := testing.AllocsPerRun(10, func() { _ = Echo(s) }); allocs > 1 {
		t.Errorf("Echo allocated %.0f times", allocs)
	}
}
