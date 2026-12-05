// Package userdict keeps a user dictionary of SKK as a record of
// operations: a candidate confirmed or deleted, by which device and when.
// The state is a CRDT (last writer wins for each candidate), so records of
// several devices merged in any order give the same dictionary.
//
// The client keeps writing its own file (goda-skk's ~/.skk/user-jisyo.utf8):
// each time it rewrites it, the difference becomes operations (diff.go),
// and the file the state makes is written back when it differs (operations
// of another device, or a write of the client that lost one of ours).
package userdict

import (
	"cmp"
	"slices"
	"strings"
)

// Kinds of an operation.
const (
	Confirm = "confirm"
	Delete  = "delete"
)

// Op is an operation on a candidate.
type Op struct {
	Kind string `json:"kind"`
	// Ari: a reading with okurigana ("おおi").
	Ari     bool   `json:"ari,omitempty"`
	Midashi string `json:"midashi"`
	// Block is the okurigana of an okuri block ("い" of [い/多/]); "" for
	// the candidates of the entry.
	Block string `json:"block,omitempty"`
	// Word is the candidate without its annotation; Raw the candidate as
	// SKK-JISYO writes it ("講演;lecture"), for Confirm.
	Word string `json:"word"`
	Raw  string `json:"raw,omitempty"`
	Stamp
}

// Stamp orders the operations: the time (a hybrid logical clock, in
// nanoseconds), then the device.
type Stamp struct {
	T   int64  `json:"t"`
	Dev string `json:"dev"`
}

func (s Stamp) cmp(o Stamp) int { return cmp.Or(cmp.Compare(s.T, o.T), strings.Compare(s.Dev, o.Dev)) }

type cellKey struct {
	ari            bool
	midashi, block string
	word           string
}

type cell struct {
	raw              string
	confirm, deleted Stamp
}

func (c *cell) live() bool { return c.confirm.cmp(c.deleted) > 0 }

// state is the dictionary the operations make.
type state struct {
	cells map[cellKey]*cell
}

func newState() *state { return &state{cells: map[cellKey]*cell{}} }

// apply merges op: the later confirmation and the later deletion of each
// candidate are kept. It reports whether the state changed.
func (s *state) apply(op Op) bool {
	k := cellKey{op.Ari, op.Midashi, op.Block, op.Word}
	c := s.cells[k]
	if c == nil {
		c = &cell{}
		s.cells[k] = c
	}
	switch op.Kind {
	case Confirm:
		if op.Stamp.cmp(c.confirm) > 0 {
			c.confirm, c.raw = op.Stamp, op.Raw
			return true
		}
	case Delete:
		if op.Stamp.cmp(c.deleted) > 0 {
			c.deleted = op.Stamp
			return true
		}
	}
	return false
}

// view is a user dictionary as a file has it.
type view struct {
	ari, nasi []entry // the latest learned first
}

// entry is a line: a reading, its candidates and its okuri blocks.
type entry struct {
	midashi string
	items   []string            // raw candidates
	blocks  map[string][]string // okurigana → raw candidates
	order   []string            // the okurigana of the blocks in order
}

func (v *view) section(ari bool) []entry {
	if ari {
		return v.ari
	}
	return v.nasi
}

// view makes the file of the state: in each section the readings by their
// latest confirmation, in each the candidates by theirs.
func (s *state) view() *view {
	type acc struct {
		latest Stamp
		items  []*cellRef
		blocks map[string][]*cellRef
	}
	byReading := map[[2]any]*acc{}
	for k, c := range s.cells {
		if !c.live() {
			continue
		}
		rk := [2]any{k.ari, k.midashi}
		a := byReading[rk]
		if a == nil {
			a = &acc{blocks: map[string][]*cellRef{}}
			byReading[rk] = a
		}
		r := &cellRef{k.word, c}
		if k.block == "" {
			a.items = append(a.items, r)
			if c.confirm.cmp(a.latest) > 0 {
				a.latest = c.confirm
			}
		} else {
			a.blocks[k.block] = append(a.blocks[k.block], r)
		}
	}
	type line struct {
		ari    bool
		e      entry
		latest Stamp
	}
	var lines []line
	for rk, a := range byReading {
		if len(a.items) == 0 {
			continue // a block without its candidates is not a line
		}
		e := entry{midashi: rk[1].(string), blocks: map[string][]string{}}
		e.items = raws(a.items)
		for b, rs := range a.blocks {
			e.blocks[b] = raws(rs)
			e.order = append(e.order, b)
		}
		slices.Sort(e.order)
		lines = append(lines, line{rk[0].(bool), e, a.latest})
	}
	slices.SortFunc(lines, func(a, b line) int {
		return cmp.Or(b.latest.cmp(a.latest), strings.Compare(a.e.midashi, b.e.midashi))
	})
	v := &view{}
	for _, l := range lines {
		if l.ari {
			v.ari = append(v.ari, l.e)
		} else {
			v.nasi = append(v.nasi, l.e)
		}
	}
	return v
}

type cellRef struct {
	word string
	c    *cell
}

func raws(rs []*cellRef) []string {
	slices.SortFunc(rs, func(a, b *cellRef) int {
		return cmp.Or(b.c.confirm.cmp(a.c.confirm), strings.Compare(a.word, b.word))
	})
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.c.raw
	}
	return out
}

// Markers of the sections, as goda-skk writes them.
const (
	okuriAriMarker  = ";; okuri-ari entries."
	okuriNasiMarker = ";; okuri-nasi entries."
)

// format writes v as goda-skk does.
func (v *view) format() string {
	var b strings.Builder
	write := func(es []entry) {
		for _, e := range es {
			b.WriteString(e.midashi)
			b.WriteString(" /")
			for _, it := range e.items {
				b.WriteString(it)
				b.WriteString("/")
			}
			for _, o := range e.order {
				b.WriteString("[" + o + "/" + strings.Join(e.blocks[o], "/") + "/]/")
			}
			b.WriteString("\n")
		}
	}
	b.WriteString(okuriAriMarker + "\n")
	write(v.ari)
	b.WriteString(okuriNasiMarker + "\n")
	write(v.nasi)
	return b.String()
}

// parseView reads a user dictionary. A line before the markers is in the
// okuri-nasi section, unless its reading has okurigana.
func parseView(text string) *view {
	v := &view{}
	seen := map[[2]any]int{}
	ari, marked := false, false
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch line {
		case okuriAriMarker:
			ari, marked = true, true
			continue
		case okuriNasiMarker:
			ari, marked = false, true
			continue
		}
		if line == "" || line[0] == ';' {
			continue
		}
		midashi, rest, ok := strings.Cut(line, " ")
		if !ok || !strings.HasPrefix(rest, "/") {
			continue
		}
		a := ari
		if !marked {
			a = isAri(midashi)
		}
		e := parseItems(midashi, rest)
		k := [2]any{a, midashi}
		if i, ok := seen[k]; ok {
			sec := v.section(a)
			sec[i] = mergeEntry(sec[i], e)
			continue
		}
		if a {
			seen[k] = len(v.ari)
			v.ari = append(v.ari, e)
		} else {
			seen[k] = len(v.nasi)
			v.nasi = append(v.nasi, e)
		}
	}
	return v
}

func isAri(m string) bool {
	if len(m) < 2 {
		return false
	}
	last := m[len(m)-1]
	return last >= 'a' && last <= 'z' && strings.ContainsFunc(m, func(r rune) bool { return r >= 0x80 })
}

// parseItems reads "/a/b;x/[い/多/]/".
func parseItems(midashi, rest string) entry {
	e := entry{midashi: midashi, blocks: map[string][]string{}}
	rest = strings.TrimPrefix(rest, "/")
	rest = strings.TrimSuffix(rest, "/")
	block, in := "", false
	for _, p := range strings.Split(rest, "/") {
		switch {
		case !in && strings.HasPrefix(p, "[") && len(p) > 1:
			block, in = p[1:], true
			if _, ok := e.blocks[block]; !ok {
				e.order = append(e.order, block)
			}
			e.blocks[block] = e.blocks[block][:len(e.blocks[block]):len(e.blocks[block])]
			continue
		case in && p == "]":
			in = false
			continue
		case p == "":
			continue
		}
		if in {
			if !slices.ContainsFunc(e.blocks[block], func(c string) bool { return Word(c) == Word(p) }) {
				e.blocks[block] = append(e.blocks[block], p)
			}
		} else if !slices.ContainsFunc(e.items, func(c string) bool { return Word(c) == Word(p) }) {
			e.items = append(e.items, p)
		}
	}
	return e
}

func mergeEntry(a, b entry) entry {
	for _, it := range b.items {
		if !slices.ContainsFunc(a.items, func(c string) bool { return Word(c) == Word(it) }) {
			a.items = append(a.items, it)
		}
	}
	for _, o := range b.order {
		if _, ok := a.blocks[o]; !ok {
			a.order = append(a.order, o)
		}
		for _, it := range b.blocks[o] {
			if !slices.ContainsFunc(a.blocks[o], func(c string) bool { return Word(c) == Word(it) }) {
				a.blocks[o] = append(a.blocks[o], it)
			}
		}
	}
	return a
}

// Word is the word of a raw candidate: without its annotation.
func Word(raw string) string {
	w, _, _ := strings.Cut(raw, ";")
	return w
}

// same reports whether a and b are the same dictionary: the same readings
// in the same order, the same candidates in the same order, the same
// blocks (in any order).
func (v *view) same(o *view) bool {
	return sameSection(v.ari, o.ari) && sameSection(v.nasi, o.nasi)
}

func sameSection(a, b []entry) bool {
	return slices.EqualFunc(a, b, func(x, y entry) bool {
		if x.midashi != y.midashi || !slices.Equal(x.items, y.items) || len(x.blocks) != len(y.blocks) {
			return false
		}
		for k, v := range x.blocks {
			if !slices.Equal(v, y.blocks[k]) {
				return false
			}
		}
		return true
	})
}
