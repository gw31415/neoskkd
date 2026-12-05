package userdict

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"slices"
)

// A compaction keeps the record about as large as the vocabulary: the
// operations before a horizon are summed up by candidate (Fold), so that
// the dictionary, the counts and the ages in use stay the same.
//
// Like the ages in use, the horizon is counted in confirmations, not in
// time: it leaves the latest keep confirmations as they are, and is not
// later than the latest operation of any device that is still around.
// Each device sends its operations in order, so all those of a device up
// to its latest one here are here, and its operations to come are after
// the horizon. A device is gone once forget confirmations were made
// elsewhere after its latest (if it comes back with older operations,
// they are dropped).
//
// The record is written again with the horizon first (a new epoch, so the
// peers read it again), then the folds, then the operations after it.
var (
	keep     = 5000   // confirmations left as they are
	forget   = 100000 // confirmations after a device's latest: gone
	minFold  = 1000   // compact when at least this many confirmations fold
	checkGap = 1000   // look again after this many operations recorded
)

// silence is how many confirmations came after the latest of dev, given
// all those after the horizon.
func (s *state) silence(dev string, all []Stamp) int {
	f := Stamp{T: s.frontier[dev], Dev: dev}
	if f.cmp(s.horizon) <= 0 {
		return s.silent[dev] + len(all)
	}
	i, found := slices.BinarySearchFunc(all, f, Stamp.cmp)
	if found {
		i++
	}
	return len(all) - i
}

// horizonNow is the horizon a compaction would move to now (the state's
// if none).
func (s *state) horizonNow() Stamp {
	all := s.after()
	if len(all) <= keep {
		return s.horizon
	}
	h := all[len(all)-keep-1]
	for d, t := range s.frontier {
		if f := (Stamp{T: t, Dev: d}); f.cmp(h) < 0 && s.silence(d, all) < forget {
			h = f
		}
	}
	return h
}

// folds are the folds of the cells at horizon h (later than the state's),
// and how many confirmations they fold.
func (s *state) folds(h Stamp) (map[cellKey]Fold, int) {
	var all []Stamp // the entries' confirmations to fold, in order
	for k, c := range s.cells {
		if k.block != "" {
			continue
		}
		for st := range c.confirms {
			if st.cmp(h) <= 0 {
				all = append(all, st)
			}
		}
	}
	slices.SortFunc(all, Stamp.cmp)
	out := map[cellKey]Fold{}
	n := 0
	for k, c := range s.cells {
		f := Fold{Last: c.fold.Last, Deleted: c.fold.Deleted}
		var u []Stamp
		for st := range c.confirms {
			if st.cmp(h) <= 0 {
				u = append(u, st)
				f.Last = maxStamp(f.Last, st)
			}
		}
		n += len(u)
		if c.deleted.cmp(h) <= 0 {
			f.Deleted = c.deleted
		}
		// (A deletion after h stays an operation: the confirmations
		// folded are all before it, and do not count.)
		if f.Deleted == c.fold.Deleted {
			f.N = c.fold.N
		}
		for _, st := range u {
			if st.cmp(f.Deleted) > 0 {
				f.N++
			}
		}
		switch {
		case f.Last == (Stamp{}): // no confirmation folded
		case f.Last == c.fold.Last:
			f.After = c.fold.After + len(all)
		default:
			i, found := slices.BinarySearchFunc(all, f.Last, Stamp.cmp)
			if found {
				i++
			}
			f.After = len(all) - i
		}
		if f != (Fold{}) {
			out[k] = f
		}
	}
	return out, n
}

// Compact folds the operations before the horizon, if there are enough
// (or force); it reports whether it did.
func (s *Store) Compact(force bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compact(force)
}

func (s *Store) compact(force bool) (bool, error) {
	h := s.st.horizonNow()
	if h.cmp(s.st.horizon) <= 0 {
		h = s.st.horizon // only the lines no longer needed, if many
	}
	folds, n := s.st.folds(h)
	// The lines the record needs: the horizon, the folds, the operations
	// after it.
	need := 1 + len(folds)
	for _, c := range s.st.cells {
		for st := range c.confirms {
			if st.cmp(h) > 0 {
				need++
			}
		}
		if c.deleted.cmp(h) > 0 {
			need++
		}
	}
	waste := s.lines - need
	if !force && n < minFold && waste < minFold || n == 0 && waste <= 0 {
		return false, nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	st := s.stamp()
	front := map[string]int64{}
	silent := map[string]int{}
	all := s.st.after()
	for d, t := range s.st.frontier {
		front[d] = t
		// The confirmations after its latest, up to h.
		f := Stamp{T: t, Dev: d}
		if f.cmp(h) >= 0 {
			continue
		}
		n := 0
		if f.cmp(s.st.horizon) <= 0 {
			n = s.st.silent[d]
		}
		for _, c := range all {
			if c.cmp(f) > 0 && c.cmp(h) <= 0 {
				n++
			}
		}
		silent[d] = n
	}
	enc.Encode(Op{Kind: Horizon, Stamp: st, H: &h, Frontier: front, Silent: silent})
	keys := make([]cellKey, 0, len(folds))
	for k := range folds {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b cellKey) int {
		if a.midashi != b.midashi {
			return compareStr(a.midashi, b.midashi)
		}
		if a.block != b.block {
			return compareStr(a.block, b.block)
		}
		return compareStr(a.word, b.word)
	})
	for _, k := range keys {
		f := folds[k]
		enc.Encode(Op{Kind: Folded, Ari: k.ari, Midashi: k.midashi, Block: k.block, Word: k.word, Raw: s.st.cells[k].raw, Stamp: st, H: &h, Fold: &f})
	}
	// The operations after the horizon, in the order of the record.
	old, err := os.Open(s.opt.Log)
	if err != nil {
		return false, err
	}
	sc := bufio.NewScanner(old)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var op Op
		if json.Unmarshal(sc.Bytes(), &op) != nil {
			continue
		}
		if (op.Kind == Confirm || op.Kind == Delete) && op.Stamp.cmp(h) > 0 {
			b.Write(sc.Bytes())
			b.WriteByte('\n')
		}
	}
	old.Close()
	if err := sc.Err(); err != nil {
		return false, err
	}
	tmp := s.opt.Log + ".compact"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return false, err
	}
	if _, err := f.Write(b.Bytes()); err != nil {
		f.Close()
		return false, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return false, err
	}
	f.Close()
	if err := os.Rename(tmp, s.opt.Log); err != nil {
		return false, err
	}
	s.logf.Close()
	if s.logf, err = os.OpenFile(s.opt.Log, os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
		return false, err
	}
	// The state read again from the record written.
	s.st = newState()
	s.lines = 0
	if err := s.readLog(); err != nil {
		return false, err
	}
	s.entries = s.st.entries()
	return true, nil
}

func compareStr(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// SetCompaction sets how many confirmations are left as they are and how
// many make a compaction worth it (for tests elsewhere); restore sets them
// back.
func SetCompaction(keepN, minFoldN int) (restore func()) {
	k, m := keep, minFold
	keep, minFold = keepN, minFoldN
	return func() { keep, minFold = k, m }
}
