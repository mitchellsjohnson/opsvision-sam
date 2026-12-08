package rca_test

import (
	"encoding/json"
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
		in           string
		runes, bytes int
		want         string
	}{
		{"abc", 3, 99, "abc"},
		{"abcd", 3, 99, "ab…"},
		{"𝐓𝐓𝐓", 3, 99, "𝐓𝐓𝐓"},
		{"𝐓𝐓𝐓𝐓", 3, 99, "𝐓𝐓…"},
		{"ééééé", 4, 99, "ééé…"},
		{"", 3, 99, ""},
		{"<<<", 9, 18, "<<<"},
		{"<<<<", 9, 18, "<<…"},
		{"a<b>c&d", 99, 10, "a<…"},
		{"ab\x00cd", 99, 7, "ab…"},
		{"ab\xffcdef", 99, 8, "ab\xff…"},
	}
	for _, c := range cases {
		got := rca.Clip(c.in, c.runes, c.bytes)
		if got != c.want {
			t.Errorf("Clip(%q, %d, %d) = %q, want %q", c.in, c.runes, c.bytes, got, c.want)
		}
		if n := encodedLen(t, got); n > c.bytes {
			t.Errorf("Clip(%q, %d, %d) is %d bytes as JSON", c.in, c.runes, c.bytes, n)
		}
	}
}

// encodedLen is s's length inside a JSON string from encoding/json.
func encodedLen(t *testing.T, s string) int {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return len(b) - 2
}

// TestJSONBytes: JSONBytes matches encoding/json for every ASCII byte, the
// characters it escapes beyond ASCII and multibyte runes, and is not under
// it for invalid bytes.
func TestJSONBytes(t *testing.T) {
	ins := []string{"\u2028", "\u2029", "é", "…", "𝐓", "\xff", "\xe2\x80", "a\u00a0b", "\u007f"}
	for b := range 0x80 {
		ins = append(ins, string(rune(b)))
	}
	for _, in := range ins {
		if got, want := rca.JSONBytes(in), encodedLen(t, in); got != want && (utf8.ValidString(in) || got < want) {
			t.Errorf("JSONBytes(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestClipID(t *testing.T) {
	long := strings.Repeat("x", 20)
	a, b := rca.ClipID(long+"a", 12, 99), rca.ClipID(long+"b", 12, 99)
	if a == b || utf8.RuneCountInString(a) != 12 || !strings.HasPrefix(a, "xxx…") {
		t.Errorf("ClipID = %q and %q, want two different 12-rune IDs", a, b)
	}
	if got := rca.ClipID(long, 20, 99); got != long {
		t.Errorf("ClipID(%q, 20, 99) = %q, want it unchanged", long, got)
	}
	amp := strings.Repeat("&", 20)
	if got := rca.ClipID(amp, 20, 30); encodedLen(t, got) > 30 || got == rca.ClipID(amp+"&", 20, 30) {
		t.Errorf("ClipID(%q, 20, 30) = %q, %d bytes as JSON", amp, got, encodedLen(t, got))
	}
}
