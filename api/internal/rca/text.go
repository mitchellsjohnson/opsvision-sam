package rca

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"opsvision/internal/domain"
)

// Duration formats whole minutes: 45m, 3h 36m, 1d 2h 05m (minutes
// zero-padded after hours). Negative minutes read as 0m.
func Duration(minutes float64) string {
	m := int64(math.Round(math.Max(minutes, 0)))
	days, hours, mins := m/(24*60), m/60%24, m%60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %02dm", days, hours, mins)
	case hours > 0:
		return fmt.Sprintf("%dh %02dm", hours, mins)
	}
	return fmt.Sprintf("%dm", mins)
}

// fixed formats v with exactly decimals places.
func fixed(v float64, decimals int) string {
	return strconv.FormatFloat(v, 'f', max(decimals, 0), 64)
}

// unitsText formats whole units of 10^-decimals as a decimal: 94 at 2 is 0.94.
func unitsText(units int64, decimals int) string {
	return fixed(float64(units)/math.Pow10(decimals), decimals)
}

// trimmed formats v with at most decimals places, dropping trailing zeros:
// 9.0909 at 1 is 9.1, 25.0 is 25.
func trimmed(v float64, decimals int) string {
	s := fixed(v, decimals)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}

// signedTrimmed is trimmed with a + for values above zero.
func signedTrimmed(v float64, decimals int) string {
	s := trimmed(v, decimals)
	if s != "0" && !strings.HasPrefix(s, "-") {
		return "+" + s
	}
	return s
}

// shortDate formats a calendar date as Oct 15.
func shortDate(d domain.Date) string { return d.UTC().Format("Jan 2") }

// days is the whole number of calendar days from a to b.
func days(a, b domain.Date) int {
	return int(math.Round(b.UTC().Sub(a.UTC()).Hours() / 24))
}

// dayCount is "1 day" or "3 days".
func dayCount(n int) string {
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}

// listKeys joins keys as "A", "A and B", or "A, B and C", each cut to
// KeyRunes, naming five at most: "A, B, C, D, E and 7 more".
func listKeys(keys []string) string {
	named, more := namedKeys(keys)
	if more > 0 {
		named = append(named, fmt.Sprintf("%d more", more))
	}
	switch len(named) {
	case 0:
		return ""
	case 1:
		return named[0]
	}
	return strings.Join(named[:len(named)-1], ", ") + " and " + named[len(named)-1]
}

// Imported keys are named at most keysNamed at a time, each cut to
// KeyRunes and KeyBytes, so a list of them stays short however many there
// are.
const (
	KeyRunes  = 128
	KeyBytes  = 384
	keysNamed = 5
)

// namedKeys is the first five keys, each cut to KeyRunes and KeyBytes, and
// how many are left out.
func namedKeys(keys []string) (named []string, more int) {
	n := min(len(keys), keysNamed)
	named = make([]string, 0, n)
	for _, k := range keys[:n] {
		named = append(named, Clip(k, KeyRunes, KeyBytes))
	}
	return named, len(keys) - n
}

// JSONBytes is the length of s inside a JSON string as encoding/json writes
// it, which escapes <, > and & for HTML: those, control characters other
// than \b \f \n \r \t, U+2028 and U+2029 take 6 bytes, and each invalid
// byte at most 3, as U+FFFD.
func JSONBytes(s string) int {
	n := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		n += runeJSONBytes(r, size)
		i += size
	}
	return n
}

func runeJSONBytes(r rune, size int) int {
	switch {
	case r == utf8.RuneError && size == 1:
		return len("\ufffd")
	case r == '"' || r == '\\' || r == '\b' || r == '\f' || r == '\n' || r == '\r' || r == '\t':
		return 2
	case r < 0x20 || r == '<' || r == '>' || r == '&' || r == '\u2028' || r == '\u2029':
		return 6
	}
	return size
}

// Clip is s cut, when it is longer, to at most runes runes and bytes bytes
// as JSON (JSONBytes), its last rune an ellipsis.
func Clip(s string, runes, bytes int) string {
	if utf8.RuneCountInString(s) <= runes && JSONBytes(s) <= bytes {
		return s
	}
	const ellipsis = len("…")
	n, b := 0, 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		w := runeJSONBytes(r, size)
		if n+1 > runes-1 || b+w > bytes-ellipsis {
			return s[:i] + "…"
		}
		n, b, i = n+1, b+w, i+size
	}
	return s
}

// ClipID cuts an identifier like Clip, but ends a cut one with 8 hex digits
// of its hash, so two long IDs that share a prefix still differ. runes must
// be more than 9.
func ClipID(s string, runes, bytes int) string {
	if utf8.RuneCountInString(s) <= runes && JSONBytes(s) <= bytes {
		return s
	}
	sum := sha256.Sum256([]byte(s))
	return Clip(s, runes-8, bytes-8) + hex.EncodeToString(sum[:4])
}
