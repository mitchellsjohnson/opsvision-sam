package rca_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"opsvision/internal/rca"
)

func TestDuration(t *testing.T) {
	for m, want := range map[float64]string{
		0: "0m", 45: "45m", 59.6: "1h 00m", 216: "3h 36m", 420: "7h 00m", 1440: "1d 0h 00m", 1565: "1d 2h 05m", 2*1440 + 65: "2d 1h 05m",
	} {
		if got := rca.Duration(m); got != want {
			t.Errorf("Duration(%v) = %q, want %q", m, got, want)
		}
	}
}

func TestClip(t *testing.T) {
	cases := []struct {
		in   string
		n    int
		want string
	}{
		{"abc", 3, "abc"},
		{"abcd", 3, "ab…"},
		{"𝐓𝐓𝐓", 3, "𝐓𝐓𝐓"},
		{"𝐓𝐓𝐓𝐓", 3, "𝐓𝐓…"},
		{"ééééé", 4, "ééé…"},
		{"", 3, ""},
	}
	for _, c := range cases {
		if got := rca.Clip(c.in, c.n); got != c.want {
			t.Errorf("Clip(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestClipID(t *testing.T) {
	long := strings.Repeat("x", 20)
	a, b := rca.ClipID(long+"a", 12), rca.ClipID(long+"b", 12)
	if a == b || utf8.RuneCountInString(a) != 12 || !strings.HasPrefix(a, "xxx…") {
		t.Errorf("ClipID = %q and %q, want two different 12-rune IDs", a, b)
	}
	if got := rca.ClipID(long, 20); got != long {
		t.Errorf("ClipID(%q, 20) = %q, want it unchanged", long, got)
	}
}
