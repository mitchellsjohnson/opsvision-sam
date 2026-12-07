package xlsx

// EchoRunes is the most runes of text read from a workbook that a message
// may quote. A file can hold megabytes of text and repeat it in any number
// of cells, so a message that quotes a cell whole can be megabytes long.
const EchoRunes = 40

// Echo is s cut to EchoRunes runes, ending in an ellipsis when it was cut.
// It reads at most EchoRunes+1 runes of s, so it costs the same for a short
// string and a huge one.
func Echo(s string) string {
	n := 0
	for i := range s {
		if n == EchoRunes {
			return s[:i] + "…"
		}
		n++
	}
	return s
}
