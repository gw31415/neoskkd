package userdict

import "slices"

// diff gives the operations that turn base into next, as the client
// rewrote it: a candidate that is gone is deleted, a new one confirmed,
// one the client moved up confirmed again; a reading new or moved up has
// its first candidate confirmed again. The stamps of next() increase:
// the operations go from the bottom of each list to its top, so that the
// state orders them as next does.
//
// Only what the client changed from base makes operations: the order of
// readings and candidates it did not move is that of the state, which may
// have operations of other devices next does not have.
func diff(base, next *view, stamp func() Stamp) []Op {
	var ops []Op
	for _, ari := range []bool{true, false} {
		ops = diffSection(ops, ari, base.section(ari), next.section(ari), stamp)
	}
	return ops
}

func diffSection(ops []Op, ari bool, base, next []entry, stamp func() Stamp) []Op {
	baseAt := map[string]int{}
	for i, e := range base {
		baseAt[e.midashi] = i
	}
	nextAt := map[string]int{}
	for i, e := range next {
		nextAt[e.midashi] = i
	}
	// Readings that are gone: all their candidates deleted.
	for _, e := range base {
		if _, ok := nextAt[e.midashi]; ok {
			continue
		}
		for _, it := range e.items {
			ops = append(ops, Op{Kind: Delete, Ari: ari, Midashi: e.midashi, Word: Word(it), Stamp: stamp()})
		}
		for _, b := range e.order {
			for _, it := range e.blocks[b] {
				ops = append(ops, Op{Kind: Delete, Ari: ari, Midashi: e.midashi, Block: b, Word: Word(it), Stamp: stamp()})
			}
		}
	}
	rank := make([]int, len(next))
	for i, e := range next {
		if j, ok := baseAt[e.midashi]; ok {
			rank[i] = j
		} else {
			rank[i] = -1
		}
	}
	moved := movedUp(rank)
	for i := len(next) - 1; i >= 0; i-- {
		e := next[i]
		var old entry
		if j := rank[i]; j >= 0 {
			old = base[j]
		}
		n := len(ops)
		for _, b := range blockNames(old, e) {
			ops = diffItems(ops, Op{Ari: ari, Midashi: e.midashi, Block: b}, old.blocks[b], e.blocks[b], stamp)
		}
		ops = diffItems(ops, Op{Ari: ari, Midashi: e.midashi}, old.items, e.items, stamp)
		changed := slices.ContainsFunc(ops[n:], func(o Op) bool { return o.Kind == Confirm && o.Block == "" })
		if (rank[i] < 0 || moved[i] || changed) && len(e.items) > 0 {
			last := ops[len(ops)-1]
			if !(len(ops) > n && last.Kind == Confirm && last.Block == "" && last.Word == Word(e.items[0])) {
				ops = append(ops, Op{Kind: Confirm, Ari: ari, Midashi: e.midashi, Word: Word(e.items[0]), Raw: e.items[0], Stamp: stamp()})
			}
		}
	}
	return ops
}

func blockNames(a, b entry) []string {
	names := slices.Clone(a.order)
	for _, o := range b.order {
		if !slices.Contains(names, o) {
			names = append(names, o)
		}
	}
	return names
}

// diffItems compares the candidates of a reading (or of a block): the
// deleted, then the new and the moved up from the bottom.
func diffItems(ops []Op, key Op, old, next []string, stamp func() Stamp) []Op {
	oldAt := map[string]int{}
	for i, it := range old {
		oldAt[Word(it)] = i
	}
	nextHas := map[string]bool{}
	for _, it := range next {
		nextHas[Word(it)] = true
	}
	for _, it := range old {
		if !nextHas[Word(it)] {
			op := key
			op.Kind, op.Word, op.Stamp = Delete, Word(it), stamp()
			ops = append(ops, op)
		}
	}
	rank := make([]int, len(next))
	for i, it := range next {
		if j, ok := oldAt[Word(it)]; ok {
			rank[i] = j
		} else {
			rank[i] = -1
		}
	}
	moved := movedUp(rank)
	for i := len(next) - 1; i >= 0; i-- {
		it := next[i]
		if rank[i] < 0 || moved[i] || old[rank[i]] != it {
			op := key
			op.Kind, op.Word, op.Raw, op.Stamp = Confirm, Word(it), it, stamp()
			ops = append(ops, op)
		}
	}
	return ops
}

// movedUp marks the items whose rank in the old list (-1 for none) is
// after that of one below them: moved up past it. Items the new list
// keeps in their old order are not marked.
func movedUp(rank []int) []bool {
	moved := make([]bool, len(rank))
	minBelow := int(^uint(0) >> 1)
	for i := len(rank) - 1; i >= 0; i-- {
		if rank[i] < 0 {
			continue
		}
		if rank[i] > minBelow {
			moved[i] = true
		}
		minBelow = min(minBelow, rank[i])
	}
	return moved
}

// cells lists the candidates of v.
func (v *view) cells() map[cellKey]bool {
	out := map[cellKey]bool{}
	for _, ari := range []bool{true, false} {
		for _, e := range v.section(ari) {
			for _, it := range e.items {
				out[cellKey{ari, e.midashi, "", Word(it)}] = true
			}
			for b, its := range e.blocks {
				for _, it := range its {
					out[cellKey{ari, e.midashi, b, Word(it)}] = true
				}
			}
		}
	}
	return out
}

// loaded reports whether next, the client's file, was made from written
// (ours) and not from before (the client's last file): it has a candidate
// only written has, or lacks one written deleted.
func loaded(next, written, before *view) bool {
	n, w, b := next.cells(), written.cells(), before.cells()
	for k := range w {
		if !b[k] && n[k] {
			return true
		}
	}
	for k := range b {
		if !w[k] && !n[k] {
			return true
		}
	}
	return false
}
