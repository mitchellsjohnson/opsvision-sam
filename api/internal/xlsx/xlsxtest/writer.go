// Package xlsxtest builds .xlsx packages for tests with xlsx.Write.
package xlsxtest

import (
	"bytes"
	"testing"

	"opsvision/internal/xlsx"
)

// Sheet describes one worksheet to write.
type Sheet = xlsx.OutSheet

// Comment is a comment anchored to a cell.
type Comment = xlsx.OutComment

// Build returns the bytes of a minimal valid .xlsx containing sheets.
func Build(t *testing.T, sheets []Sheet) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := xlsx.Write(&buf, sheets); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
