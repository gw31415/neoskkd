package userdict

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
)

// history is what three devices did, apart, as operations: confirmations
// (with okurigana blocks too), the same word on several devices, and
// deletions racing confirmations.
func history() []Op {
	var ops []Op
	t := int64(1_000_000)
	devs := []string{"mac", "oci", "pi"}
	words := []struct {
		ari                  bool
		midashi, block, word string
	}{
		{false, "こうえん", "", "講演"}, {false, "こうえん", "", "公演"}, {false, "かんじ", "", "漢字"},
		{true, "きk", "く", "効"}, {true, "きk", "く", "聞"}, {false, "きしゃ", "", "記者"}, {false, "きしゃ", "", "汽車"},
	}
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 600 {
		t += int64(r.IntN(1000)) // several devices at nearly the same time
		w := words[r.IntN(len(words))]
		dev := devs[r.IntN(len(devs))]
		if i%37 == 0 {
			ops = append(ops, Op{Kind: Delete, Ari: w.ari, Midashi: w.midashi, Word: w.word, Stamp: Stamp{t, dev}})
			if w.block != "" {
				ops = append(ops, Op{Kind: Delete, Ari: w.ari, Midashi: w.midashi, Block: w.block, Word: w.word, Stamp: Stamp{t + 1, dev}})
			}
			continue
		}
		if w.block != "" {
			ops = append(ops, Op{Kind: Confirm, Ari: true, Midashi: w.midashi, Block: w.block, Word: w.word, Raw: w.word, Stamp: Stamp{t, dev}})
			t++
		}
		ops = append(ops, Op{Kind: Confirm, Ari: w.ari, Midashi: w.midashi, Word: w.word, Raw: w.word, Stamp: Stamp{t, dev}})
	}
	return ops
}

func build(ops []Op) map[string]*Entry {
	s := newState()
	for _, op := range ops {
		s.apply(op)
	}
	return s.entries()
}

// The dictionary, and so the scores (counts, the age in use), is the same
// whatever the order the operations come in, in batches, late, or again:
// a device long offline that catches up gets what it would have had
// online.
func TestScoresConverge(t *testing.T) {
	ops := history()
	want := build(ops) // as if every device had been online
	if len(want) == 0 {
		t.Fatal("nothing")
	}
	r := rand.New(rand.NewPCG(3, 4))
	for round := range 50 {
		got := slices.Clone(ops)
		r.Shuffle(len(got), func(i, j int) { got[i], got[j] = got[j], got[i] })
		// Some come twice (a batch sent again after a disconnection).
		got = append(got, got[:r.IntN(len(got))]...)
		if e := build(got); !reflect.DeepEqual(e, want) {
			t.Fatalf("round %d differs:\n%s\nwant\n%s", round, dump(e), dump(want))
		}
	}

	// One device offline: its operations come last, all at once, after
	// the others have been merged; the same as online.
	var mac, others []Op
	for _, op := range ops {
		if op.Dev == "mac" {
			mac = append(mac, op)
		} else {
			others = append(others, op)
		}
	}
	s := newState()
	for _, op := range others {
		s.apply(op)
	}
	_ = s.entries() // scored while apart
	for _, op := range mac {
		s.apply(op)
	}
	if e := s.entries(); !reflect.DeepEqual(e, want) {
		t.Fatalf("after catching up:\n%s\nwant\n%s", dump(e), dump(want))
	}
}

// A confirmation with okurigana counts once in the age in use, though it
// is recorded twice (the entry and its block).
func TestOkuriCountsOnce(t *testing.T) {
	ops := []Op{
		{Kind: Confirm, Ari: true, Midashi: "きk", Block: "く", Word: "効", Raw: "効", Stamp: Stamp{1, "a"}},
		{Kind: Confirm, Ari: true, Midashi: "きk", Word: "効", Raw: "効", Stamp: Stamp{2, "a"}},
		{Kind: Confirm, Ari: true, Midashi: "きk", Block: "く", Word: "聞", Raw: "聞", Stamp: Stamp{3, "a"}},
		{Kind: Confirm, Ari: true, Midashi: "きk", Word: "聞", Raw: "聞", Stamp: Stamp{4, "a"}},
	}
	e := build(ops)["きk"]
	for _, l := range e.Candidates {
		if want := map[string]int{"効": 1, "聞": 0}[l.Word]; l.Since != want || l.Count != 1 {
			t.Errorf("%s: count %d since %d, want 1 and %d", l.Word, l.Count, l.Since, want)
		}
	}
}

func dump(m map[string]*Entry) string {
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	})
	out := ""
	for _, k := range keys {
		out += k + ":"
		for _, l := range m[k].Candidates {
			out += fmt.Sprintf(" %s(n%d s%d)", l.Word, l.Count, l.Since)
		}
		out += "\n"
	}
	return out
}
