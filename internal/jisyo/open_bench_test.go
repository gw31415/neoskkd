package jisyo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// BenchmarkDictionaryStartup measures each one-time phase on a fresh dictionary.
// Set NEOSKKD_HUGE to repeat the measurement with a production-sized dictionary.
func BenchmarkDictionaryStartup(b *testing.B) {
	path := os.Getenv("NEOSKKD_HUGE")
	if path == "" {
		path = filepath.Join(b.TempDir(), "dict")
		var data strings.Builder
		for i := range 10000 {
			fmt.Fprintf(&data, "よみ%05d /候補/\n", i)
		}
		if err := os.WriteFile(path, []byte(data.String()), 0600); err != nil {
			b.Fatal(err)
		}
	}
	for _, phase := range []string{"Open", "PrepareComplete"} {
		b.Run(phase, func(b *testing.B) {
			b.ReportAllocs()
			b.StopTimer()
			for range b.N {
				if phase == "Open" {
					b.StartTimer()
				}
				d, err := Open(path, "")
				if err != nil {
					b.Fatal(err)
				}
				if phase == "PrepareComplete" {
					b.StartTimer()
					d.PrepareComplete()
				}
				b.StopTimer()
				if d.Len() == 0 {
					b.Fatal("empty dictionary")
				}
				d.Close()
			}
		})
	}
}
