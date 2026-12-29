package jisyo

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/text/encoding/japanese"
)

// File is a dictionary file of SKK-JISYO, mapped in memory with an index of
// its lines by key: the file need not be sorted (myhugejisyo is made by a
// program).
type File struct {
	Path  string
	data  []byte
	mmap  bool
	lines []line
	table []uint32 // index+1 in lines of the first line of a key, 0 for none

	// sorted are the indexes in lines of the last lines of the keys
	// without okurigana, sorted by key, for completion (made once asked).
	sortOnce sync.Once
	sorted   []uint32
}

type line struct {
	off  uint32
	next uint32 // index+1 of the next line of the same key, 0 for none
	klen uint16
}

// ExpandHome expands a leading "~/".
func ExpandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, rest)
		}
	}
	return p
}

// Open reads the file and indexes it by key (a hash table: the file need not
// be sorted, and a lookup costs one probe or so): UTF-8, or EUC-JP when its first line says
// "coding: euc-jp" (or encoding says so: "utf-8", "euc-jp", "" to detect).
func Open(path, encoding string) (*File, error) {
	path = ExpandHome(path)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	if size >= 1<<32 {
		return nil, fmt.Errorf("%s: too large", path)
	}
	d := &File{Path: path}
	if size > 0 {
		d.data, err = syscall.Mmap(int(f.Fd()), 0, int(size), syscall.PROT_READ, syscall.MAP_SHARED)
		if err != nil {
			return nil, fmt.Errorf("mmap %s: %w", path, err)
		}
		d.mmap = true
	}
	if isEUCJP(d.data, encoding) {
		u, err := japanese.EUCJP.NewDecoder().Bytes(d.data)
		if err != nil {
			d.Close()
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		d.Close()
		d.data = u
	}
	d.buildIndex()
	return d, nil
}

func isEUCJP(b []byte, encoding string) bool {
	switch strings.ToLower(strings.ReplaceAll(encoding, "_", "-")) {
	case "euc-jp", "euc-jis-2004", "eucjp":
		return true
	case "utf-8", "utf8":
		return false
	}
	head := b[:min(len(b), 200)]
	if i := bytes.IndexByte(head, '\n'); i >= 0 {
		head = head[:i]
	}
	head = bytes.ToLower(head)
	return bytes.Contains(head, []byte("coding: euc-jp")) || bytes.Contains(head, []byte("coding: euc-jis-2004"))
}

func (d *File) buildIndex() {
	data := d.data
	d.lines = make([]line, 0, len(data)/48)
	for off := 0; off < len(data); {
		end := bytes.IndexByte(data[off:], '\n')
		if end < 0 {
			end = len(data)
		} else {
			end += off
		}
		if end > off && data[off] != ';' {
			if sp := bytes.IndexByte(data[off:end], ' '); sp > 0 && sp < 1<<16 {
				d.lines = append(d.lines, line{off: uint32(off), klen: uint16(sp)})
			}
		}
		off = end + 1
	}
	// An open-addressing hash table of the first line of each key; the
	// other lines of a key are chained after it, in the order of the file.
	size := 1
	for size < 2*len(d.lines) {
		size <<= 1
	}
	d.table = make([]uint32, size)

	mask := uint64(size - 1)
	// Prepend in reverse order so duplicate entries stay in file order
	// without a temporary tail pointer for every line.
	for i := len(d.lines) - 1; i >= 0; i-- {
		k := d.key(d.lines[i])
		for h := hash(k) & mask; ; h = (h + 1) & mask {
			j := d.table[h]
			if j == 0 || bytes.Equal(d.key(d.lines[j-1]), k) {
				d.lines[i].next = j
				d.table[h] = uint32(i + 1)
				break
			}
		}
	}
}

// hash is FNV-1a.
func hash(b []byte) uint64 {
	h := uint64(14695981039346656037)
	for _, c := range b {
		h ^= uint64(c)
		h *= 1099511628211
	}
	return h
}

func (d *File) key(l line) []byte { return d.data[l.off : l.off+uint32(l.klen)] }

func (d *File) text(l line) string {
	end := bytes.IndexByte(d.data[l.off:], '\n')
	if end < 0 {
		return string(d.data[l.off:])
	}
	return strings.TrimSuffix(string(d.data[l.off:int(l.off)+end]), "\r")
}

// Len is the number of entries (lines).
func (d *File) Len() int { return len(d.lines) }

// Lookup gives the entry of a key ("おおi"), merging its lines.
func (d *File) Lookup(midashi string) (Entry, bool) {
	if len(d.table) == 0 {
		return Entry{}, false
	}
	k := []byte(midashi)
	mask := uint64(len(d.table) - 1)
	var out Entry
	for h := hash(k) & mask; ; h = (h + 1) & mask {
		j := d.table[h]
		if j == 0 {
			return Entry{}, false
		}
		if bytes.Equal(d.key(d.lines[j-1]), k) {
			for ; j != 0; j = d.lines[j-1].next {
				if e, ok := ParseLine(d.text(d.lines[j-1])); ok {
					out = Merge(out, e)
				}
			}
			break
		}
	}
	return out, len(out.Candidates) > 0 || len(out.Blocks) > 0
}

// PrepareComplete sorts the keys for Complete, once, after server startup.
func (d *File) PrepareComplete() {
	d.sortOnce.Do(func() {
		// The last line of each chain has the same key as its head.
		// Walking in file order preserves runs of already sorted keys.
		eligible := func(l line) bool { return l.next == 0 && !hasOkuri(d.key(l)) }
		n := 0
		for _, l := range d.lines {
			if eligible(l) {
				n++
			}
		}
		d.sorted = make([]uint32, 0, n)
		for i, l := range d.lines {
			if eligible(l) {
				d.sorted = append(d.sorted, uint32(i))
			}
		}
		slices.SortFunc(d.sorted, func(a, b uint32) int { return bytes.Compare(d.key(d.lines[a]), d.key(d.lines[b])) })
	})
}

// Complete gives the keys without okurigana that start with prefix and are
// longer, in order, at most limit (0: all).
func (d *File) Complete(prefix string, limit int) []string {
	d.PrepareComplete()
	p := []byte(prefix)
	i, _ := slices.BinarySearchFunc(d.sorted, p, func(j uint32, p []byte) int { return bytes.Compare(d.key(d.lines[j]), p) })
	var out []string
	for ; i < len(d.sorted) && (limit <= 0 || len(out) < limit); i++ {
		k := d.key(d.lines[d.sorted[i]])
		if !bytes.HasPrefix(k, p) {
			break
		}
		if len(k) > len(p) {
			out = append(out, string(k))
		}
	}
	return out
}

// Close unmaps the file.
func (d *File) Close() error {
	if d.mmap {
		d.mmap = false
		return syscall.Munmap(d.data)
	}
	return nil
}

// Merge appends the candidates of b to a, without those whose word a has.
func Merge(a, b Entry) Entry {
	if a.Reading == "" && a.Okuri == "" {
		a.Reading, a.Okuri = b.Reading, b.Okuri
	}
	a.Candidates = appendNew(a.Candidates, b.Candidates)
	for k, cs := range b.Blocks {
		if a.Blocks == nil {
			a.Blocks = map[string][]Candidate{}
		}
		a.Blocks[k] = appendNew(a.Blocks[k], cs)
	}
	return a
}

func appendNew(a, b []Candidate) []Candidate {
	for _, c := range b {
		if !slices.ContainsFunc(a, func(x Candidate) bool { return x.Word == c.Word }) {
			a = append(a, c)
		}
	}
	return a
}

// Ordered are the candidates of e for the okurigana typed (okuri, "" when
// unknown): those of its okuri block first, then the others.
func (e Entry) Ordered(okuri string) []Candidate {
	var out []Candidate
	if okuri != "" {
		out = appendNew(out, e.Blocks[okuri])
	}
	return appendNew(out, e.Candidates)
}

// Complete gives the keys without okurigana of every file that start with
// prefix and are longer, in order, each once, at most limit (0: all).
func (ds Dicts) Complete(prefix string, limit int) []string {
	var all []string
	for _, d := range ds {
		all = append(all, d.Complete(prefix, limit)...)
	}
	slices.Sort(all)
	all = slices.Compact(all)
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all
}

// Dicts are dictionary files looked up in order.
type Dicts []*File

// Lookup gives the entry of midashi from every file, merged in order.
func (ds Dicts) Lookup(midashi string) Entry {
	var out Entry
	for _, d := range ds {
		if e, ok := d.Lookup(midashi); ok {
			out = Merge(out, e)
		}
	}
	if out.Reading == "" && out.Okuri == "" {
		out.Reading, out.Okuri = SplitMidashi(midashi)
	}
	return out
}
