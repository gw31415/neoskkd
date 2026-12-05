// Package userdict keeps a user dictionary of SKK as a record of
// operations: a candidate confirmed or deleted, by which device and when.
// The state is a CRDT (last writer wins for each candidate), so records of
// several devices merged in any order give the same dictionary.
//
// The client (goda-skk) keeps writing its own file (~/.skk/user-jisyo.utf8)
// as it learns: each time it rewrites it, the difference becomes operations
// (diff.go), and the file is replaced at once with an empty dictionary.
// The client so has no candidates of its own to put first: the candidates
// learned are scored with the others (package rank).
package userdict

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/gw31415/neoskkd/internal/jisyo"
)

// Kinds of an operation.
const (
	Confirm = "confirm"
	Delete  = "delete"
	// Horizon and Folded are written by a compaction (compact.go): the
	// operations up to the horizon, summed up by candidate.
	Horizon = "horizon"
	Folded  = "folded"
)

// Op is an operation on a candidate, or a line of a compaction.
type Op struct {
	Kind string `json:"kind"`
	// Ari: a reading with okurigana ("おおi").
	Ari     bool   `json:"ari,omitempty"`
	Midashi string `json:"midashi,omitempty"`
	// Block is the okurigana of an okuri block ("い" of [い/多/]); "" for
	// the candidates of the entry.
	Block string `json:"block,omitempty"`
	// Word is the candidate without its annotation; Raw the candidate as
	// SKK-JISYO writes it ("講演;lecture"), for Confirm.
	Word string `json:"word,omitempty"`
	Raw  string `json:"raw,omitempty"`
	Stamp
	// H is the horizon of Horizon and Folded: the operations at or before
	// it are summed up.
	H *Stamp `json:"h,omitempty"`
	// Frontier of Horizon: the latest time of each device then; Silent:
	// the confirmations after it up to the horizon, of those before it.
	Frontier map[string]int64 `json:"frontier,omitempty"`
	Silent   map[string]int   `json:"silent,omitempty"`
	// Fold of Folded: the candidate's operations up to the horizon.
	Fold *Fold `json:"fold,omitempty"`
}

// Fold sums up the operations of a candidate up to a horizon.
type Fold struct {
	Last    Stamp `json:"last"`    // the latest confirmation
	Deleted Stamp `json:"deleted"` // the latest deletion
	// N: the confirmations after Deleted. After: the confirmations (of
	// the entries' candidates, of any word) after Last.
	N     int `json:"n"`
	After int `json:"after"`
}

// Stamp orders the operations: the time (a hybrid logical clock, in
// nanoseconds), then the device.
type Stamp struct {
	T   int64  `json:"t"`
	Dev string `json:"dev"`
}

func (s Stamp) cmp(o Stamp) int { return cmp.Or(cmp.Compare(s.T, o.T), strings.Compare(s.Dev, o.Dev)) }

func maxStamp(a, b Stamp) Stamp {
	if a.cmp(b) >= 0 {
		return a
	}
	return b
}

type cellKey struct {
	ari            bool
	midashi, block string
	word           string
}

type cell struct {
	raw      string
	confirms map[Stamp]bool // those after the horizon: the count is theirs
	last     Stamp          // the latest confirmation
	deleted  Stamp
	fold     Fold // those up to the horizon
}

func (c *cell) live() bool { return c.last.cmp(c.deleted) > 0 }

// count is the confirmations after the latest deletion.
func (c *cell) count() int {
	n := 0
	if c.deleted == c.fold.Deleted {
		n = c.fold.N // a later deletion is after all those folded
	}
	for s := range c.confirms {
		if s.cmp(c.deleted) > 0 {
			n++
		}
	}
	return n
}

// state is the dictionary the operations make.
type state struct {
	cells map[cellKey]*cell
	// horizon: the operations at or before it are in the folds.
	horizon  Stamp
	frontier map[string]int64
	silent   map[string]int // see Op.Silent
}

func newState() *state {
	return &state{cells: map[cellKey]*cell{}, frontier: map[string]int64{}, silent: map[string]int{}}
}

func (s *state) cell(k cellKey) *cell {
	c := s.cells[k]
	if c == nil {
		c = &cell{confirms: map[Stamp]bool{}}
		s.cells[k] = c
	}
	return c
}

// apply merges op: a confirmation once (by its stamp), the later deletion
// of each candidate, a compaction later than the state's. It reports
// whether the state changed.
func (s *state) apply(op Op) bool {
	if op.Dev != "" {
		s.frontier[op.Dev] = max(s.frontier[op.Dev], op.T)
	}
	switch op.Kind {
	case Confirm, Delete:
		if op.Stamp.cmp(s.horizon) <= 0 {
			return false // in the folds already
		}
	case Horizon:
		if op.H == nil || op.H.cmp(s.horizon) <= 0 {
			return false
		}
		s.fold(*op.H)
		for d, t := range op.Frontier {
			s.frontier[d] = max(s.frontier[d], t)
		}
		s.silent = map[string]int{}
		for d, n := range op.Silent {
			s.silent[d] = n
		}
		return true
	case Folded:
		if op.H == nil || *op.H != s.horizon || op.Fold == nil {
			return false
		}
		k := cellKey{op.Ari, op.Midashi, op.Block, op.Word}
		c := s.cell(k)
		if c.fold == *op.Fold {
			return false
		}
		c.fold = *op.Fold
		if c.fold.Last.cmp(c.last) > 0 {
			c.last, c.raw = c.fold.Last, op.Raw
		}
		c.deleted = maxStamp(c.deleted, c.fold.Deleted)
		return true
	default:
		return false
	}
	k := cellKey{op.Ari, op.Midashi, op.Block, op.Word}
	c := s.cell(k)
	switch op.Kind {
	case Confirm:
		if c.confirms[op.Stamp] {
			return false
		}
		c.confirms[op.Stamp] = true
		if op.Stamp.cmp(c.last) > 0 {
			c.last, c.raw = op.Stamp, op.Raw
		}
		return true
	case Delete:
		if op.Stamp.cmp(c.deleted) > 0 {
			c.deleted = op.Stamp
			return true
		}
	}
	return false
}

// fold moves the horizon to h, whose folds come next (Folded): what is at
// or before it is dropped, as they hold it.
func (s *state) fold(h Stamp) {
	s.horizon = h
	for _, c := range s.cells {
		c.fold = Fold{}
		c.last = Stamp{}
		for st := range c.confirms {
			if st.cmp(h) <= 0 {
				delete(c.confirms, st)
			} else if st.cmp(c.last) > 0 {
				c.last = st
			}
		}
		if c.deleted.cmp(h) <= 0 {
			c.deleted = Stamp{}
		}
	}
}

// Learned is a candidate of the user dictionary: how many times it was
// confirmed (on every device, after its latest deletion), when last, and
// how many confirmations (of any candidate) came after that: its age in
// use, which does not grow while the dictionary is not used.
type Learned struct {
	jisyo.Candidate
	Count int
	Last  time.Time
	Since int
}

// Entry is a reading of the user dictionary.
type Entry struct {
	Candidates []Learned // the latest confirmed first
	// Blocks are the candidates confirmed with an okurigana ("い" → 多).
	Blocks map[string][]Learned
}

// after are the confirmations after the horizon that count in the ages in
// use: those of the entries' candidates (one a confirmation: that of a
// block is the same one again, with the okurigana), in order.
func (s *state) after() []Stamp {
	var all []Stamp
	for k, c := range s.cells {
		if k.block != "" {
			continue
		}
		for st := range c.confirms {
			all = append(all, st)
		}
	}
	slices.SortFunc(all, Stamp.cmp)
	return all
}

// since is how many confirmations are after c's latest.
func (s *state) since(c *cell, all []Stamp) int {
	if c.last == c.fold.Last {
		// Folded: those folded after it, and all those after the horizon.
		return c.fold.After + len(all)
	}
	i, found := slices.BinarySearchFunc(all, c.last, Stamp.cmp)
	if found {
		i++
	}
	return len(all) - i
}

// entries are the readings of the state, by midashi ("おおi").
func (s *state) entries() map[string]*Entry {
	all := s.after()
	out := map[string]*Entry{}
	for k, c := range s.cells {
		if !c.live() {
			continue
		}
		e := out[k.midashi]
		if e == nil {
			e = &Entry{Blocks: map[string][]Learned{}}
			out[k.midashi] = e
		}
		l := Learned{jisyo.ParseCandidate(c.raw, strings.Contains(k.midashi, "#")), c.count(), time.Unix(0, c.last.T), s.since(c, all)}
		if k.block == "" {
			e.Candidates = append(e.Candidates, l)
		} else {
			e.Blocks[k.block] = append(e.Blocks[k.block], l)
		}
	}
	byLast := func(a, b Learned) int { return cmp.Or(b.Last.Compare(a.Last), strings.Compare(a.Word, b.Word)) }
	for m, e := range out {
		if len(e.Candidates) == 0 {
			delete(out, m) // a block without its candidates
			continue
		}
		slices.SortFunc(e.Candidates, byLast)
		for _, ls := range e.Blocks {
			slices.SortFunc(ls, byLast)
		}
	}
	return out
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
