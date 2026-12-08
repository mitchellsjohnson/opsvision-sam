//go:build !unix

package httpapi

import (
	"testing"
	"time"
)

func cpuTime(t *testing.T) time.Duration {
	t.Helper()
	t.Skip("process CPU time needs getrusage")
	return 0
}
