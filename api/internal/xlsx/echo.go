package xlsx

// EchoRunes is the most runes of text read from a workbook that a message
// may quote. A file can hold megabytes of text and repeat it in any number
// of cells, so a message that quotes a cell whole can be megabytes long.
const EchoRunes = 40

// Echo is s cut to EchoRunes runes, ending in an ellipsis when it was cut.
func Echo(s string) string { return Cut(s, EchoRunes) }

// Cut is s cut to n runes, ending in an ellipsis when it was cut. It reads at
// most n+1 runes of s, so it costs the same for a short string and a huge one.
func Cut(s string, n int) string {
	seen := 0
	for i := range s {
		if seen == n {
			return s[:i] + "…"
		}
		seen++
	}
	return s
}
