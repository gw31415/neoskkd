package userdict

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func small(t *testing.T) {
	k, f, m, c := keep, forget, minFold, checkGap
	keep, forget, minFold, checkGap = 60, 100000, 10, 1 << 30
	t.Cleanup(func() { keep, forget, minFold, checkGap = k, f, m, c })
}

func storeAt(t *testing.T, log, dev string) *Store {
	t.Helper()
	s, err := Open(Options{Log: log, Device: dev})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func lines(t *testing.T, path string) int {
	b, _ := os.ReadFile(path)
	n := 0
	for _, c := range b {
		if c == '\n' {
			n++
		}
	}
	return n
}

// Compacting changes nothing of the dictionary (counts, ages in use),
// more than once, and with the operations that come after.
func TestCompactKeepsScores(t *testing.T) {
	small(t)
	ops := history()
	half := len(ops) * 2 / 3
	dir := t.TempDir()
	log := filepath.Join(dir, "a.jsonl")
	s := storeAt(t, log, "mac")
	if err := s.Apply(ops[:half]); err != nil {
		t.Fatal(err)
	}
	want := build(ops[:half])
	before := lines(t, log)
	if ok, err := s.Compact(false); !ok || err != nil {
		t.Fatal("not compacted", err)
	}
	if !reflect.DeepEqual(s.entries, want) {
		t.Fatalf("compacted:\n%s\nwant\n%s", dump(s.entries), dump(want))
	}
	t.Logf("%d lines → %d", before, lines(t, log))
	if lines(t, log) >= before {
		t.Fatal("not smaller")
	}
	// No more lines than the folds of the candidates confirmed or
	// deleted before the horizon, and the operations after it.
	folded, after := 0, 0
	for _, c := range s.st.cells {
		if c.fold != (Fold{}) {
			folded++
		}
		after += len(c.confirms)
	}
	if n := lines(t, log); n > 1+folded+after+len(s.st.cells) {
		t.Fatalf("%d lines for %d folds and %d after", n, folded, after)
	}
	// The rest, then again: as if never compacted.
	if err := s.Apply(ops[half:]); err != nil {
		t.Fatal(err)
	}
	want = build(ops)
	if !reflect.DeepEqual(s.entries, want) {
		t.Fatalf("after:\n%s\nwant\n%s", dump(s.entries), dump(want))
	}
	if ok, err := s.Compact(false); !ok || err != nil {
		t.Fatal("not compacted again", err)
	}
	if !reflect.DeepEqual(s.entries, want) {
		t.Fatalf("compacted twice:\n%s\nwant\n%s", dump(s.entries), dump(want))
	}
	// Read again from the record.
	s.Close()
	s2 := storeAt(t, log, "mac")
	if !reflect.DeepEqual(s2.entries, want) {
		t.Fatalf("read again:\n%s\nwant\n%s", dump(s2.entries), dump(want))
	}
	// Operations already folded, sent again by a peer: nothing changes.
	if err := s2.Apply(ops); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s2.entries, want) {
		t.Fatal("changed by operations already folded")
	}
}

// A peer that takes a compacted record (from its start, as after a new
// epoch) gets the same dictionary, whatever it had.
func TestCompactedRecordMerges(t *testing.T) {
	small(t)
	ops := history()
	dir := t.TempDir()
	hub := storeAt(t, filepath.Join(dir, "hub.jsonl"), "oci")
	hub.Apply(ops)
	if ok, _ := hub.Compact(false); !ok {
		t.Fatal("not compacted")
	}
	want := build(ops)
	rec, err := hub.Ops(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, had := range [][]Op{nil, ops[:len(ops)/3], ops, ops[len(ops)/2:]} {
		p := storeAt(t, filepath.Join(t.TempDir(), "p.jsonl"), "mac")
		p.Apply(had)
		if err := p.Apply(rec); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(p.entries, want) {
			t.Fatalf("had %d:\n%s\nwant\n%s", len(had), dump(p.entries), dump(want))
		}
		// And it compacts its own the same.
		p.Compact(true)
		if !reflect.DeepEqual(p.entries, want) {
			t.Fatalf("had %d, compacted:\n%s\nwant\n%s", len(had), dump(p.entries), dump(want))
		}
	}
}

// A device that is still around holds the horizon back: its operations
// to come (made offline) are not dropped.
func TestHorizonWaitsForDevices(t *testing.T) {
	small(t)
	s := storeAt(t, filepath.Join(t.TempDir(), "a.jsonl"), "oci")
	var ops []Op
	ops = append(ops, Op{Kind: Confirm, Midashi: "まっく", Word: "Mac", Raw: "Mac", Stamp: Stamp{10, "mac"}})
	for i := range 200 {
		ops = append(ops, Op{Kind: Confirm, Midashi: "おーしーあい", Word: "OCI", Raw: "OCI", Stamp: Stamp{int64(100 + i), "oci"}})
	}
	s.Apply(ops)
	if h := s.st.horizonNow(); h.cmp(Stamp{10, "mac"}) > 0 {
		t.Fatalf("horizon %v after the mac's latest", h)
	}
	// Then the mac's offline confirmations come: counted.
	late := Op{Kind: Confirm, Midashi: "まっく", Word: "Mac", Raw: "Mac", Stamp: Stamp{50, "mac"}}
	s.Compact(true)
	s.Apply([]Op{late})
	if e := s.entries["まっく"]; e.Candidates[0].Count != 2 {
		t.Fatalf("%+v", e.Candidates)
	}
	// Gone after forget confirmations: no longer holds it back.
	forget = 100
	if h := s.st.horizonNow(); h.cmp(Stamp{50, "mac"}) <= 0 {
		t.Fatalf("horizon %v held back by a device gone", h)
	}
}

// A record with many lines no longer needed (the folds of a peer taken
// after its own operations) is written again, though the horizon stays.
func TestCompactWaste(t *testing.T) {
	small(t)
	ops := history()
	hub := storeAt(t, filepath.Join(t.TempDir(), "hub.jsonl"), "oci")
	hub.Apply(ops)
	hub.Compact(false)
	rec, _ := hub.Ops(0)
	log := filepath.Join(t.TempDir(), "p.jsonl")
	p := storeAt(t, log, "mac")
	p.Apply(ops)
	p.Apply(rec)
	before := lines(t, log)
	minFold = 50
	if ok, err := p.Compact(false); !ok || err != nil {
		t.Fatal("not written again", err)
	}
	if n := lines(t, log); n >= before || !reflect.DeepEqual(p.entries, build(ops)) {
		t.Fatalf("%d lines → %d", before, n)
	}
}
