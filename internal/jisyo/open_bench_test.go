package jisyo

import (
	"os"
	"testing"
	"time"
)

// NEOSKKD_HUGE: a large dictionary (myhugejisyo, 118 MB) to time Open.
func TestOpenHuge(t *testing.T) {
	path := os.Getenv("NEOSKKD_HUGE")
	if path == "" {
		t.Skip("NEOSKKD_HUGE is not set")
	}
	t0 := time.Now()
	d, err := Open(path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	t.Logf("%d entries in %v", d.Len(), time.Since(t0))
}
