// Package userdict reads a user dictionary of SKK (goda-skk's
// ~/.skk/user-jisyo.utf8): only reads, never writes, as the client learns in
// it. It is read again when its time of modification changes; a file that
// does not parse (being written) leaves the last contents.
//
// M3 adds the watcher and the differences (the confirmations) for the
// context memo.
package userdict

import (
	"bytes"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gw31415/neoskkd/internal/jisyo"
	"golang.org/x/text/encoding/japanese"
)

// Dict is a user dictionary.
type Dict struct {
	Path     string
	Encoding string // "utf-8" (default) or "euc-jp"

	mu      sync.Mutex
	mtime   time.Time
	size    int64
	entries map[string]jisyo.Entry
	checked time.Time
}

// New returns the dictionary of path.
func New(path, encoding string) *Dict {
	return &Dict{Path: jisyo.ExpandHome(path), Encoding: encoding}
}

// checkEvery bounds how often the file is looked at.
const checkEvery = time.Second

func (d *Dict) reload() {
	if time.Since(d.checked) < checkEvery && d.entries != nil {
		return
	}
	d.checked = time.Now()
	st, err := os.Stat(d.Path)
	if err != nil {
		return
	}
	if d.entries != nil && st.ModTime().Equal(d.mtime) && st.Size() == d.size {
		return
	}
	b, err := os.ReadFile(d.Path)
	if err != nil {
		return
	}
	if enc := strings.ToLower(d.Encoding); enc == "euc-jp" || enc == "euc_jp" {
		if b, err = japanese.EUCJP.NewDecoder().Bytes(b); err != nil {
			return
		}
	}
	entries := map[string]jisyo.Entry{}
	for _, l := range bytes.Split(b, []byte("\n")) {
		e, ok := jisyo.ParseLine(strings.TrimSuffix(string(l), "\r"))
		if ok {
			k := e.Midashi()
			entries[k] = jisyo.Merge(entries[k], e)
		}
	}
	d.entries, d.mtime, d.size = entries, st.ModTime(), st.Size()
}

// Complete gives the keys without okurigana that start with prefix and are
// longer.
func (d *Dict) Complete(prefix string) []string {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reload()
	var out []string
	for k, e := range d.entries {
		if e.Okuri == "" && len(k) > len(prefix) && strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out
}

// Lookup gives the entry of midashi ("おおi").
func (d *Dict) Lookup(midashi string) (jisyo.Entry, bool) {
	if d == nil {
		return jisyo.Entry{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reload()
	e, ok := d.entries[midashi]
	return e, ok
}
