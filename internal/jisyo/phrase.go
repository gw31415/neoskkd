package jisyo

import (
	"bytes"
	"slices"
	"unicode/utf8"
)

// Phrases indexes whole expressions by their written form. Only the hash
// and line number are stored. Recheck both spelling and reading on a hit.
type Phrases struct {
	files   Dicts
	entries [][]uint64
}

func IndexPhrases(ds Dicts) *Phrases {
	p := &Phrases{files: ds}
	for _, d := range ds {
		index := make([]uint64, 0, len(d.lines))
		for i, l := range d.lines {
			key := d.key(l)
			if hasOkuri(key) || bytes.IndexByte(key, '#') >= 0 {
				continue
			}
			rest := d.data[int(l.off)+int(l.klen)+1:]
			if end := bytes.IndexByte(rest, '\n'); end >= 0 {
				rest = rest[:end]
			}
			for raw := range bytes.SplitSeq(rest, []byte("/")) {
				if len(raw) == 0 {
					continue
				}
				if raw[0] == '[' {
					break
				}
				word, _, _ := bytes.Cut(raw, []byte(";"))
				if len(word) < 3 || raw[0] == '(' || utf8.RuneCount(word) < 3 {
					continue
				}
				index = append(index, hash(word)<<32|uint64(i))
			}
		}
		slices.Sort(index)
		p.entries = append(p.entries, index)
	}
	return p
}

// Matches reports whether word completes an entry whose reading ends
// in yomi. A single character of overlap is too ambiguous (右大将 for 左右).
func (p *Phrases) Matches(left []rune, word, yomi string) bool {
	if p == nil || yomi == "" || word == "" {
		return false
	}
	for n := min(8, len(left)); n >= 2; n-- {
		phrase := string(left[len(left)-n:]) + word
		h := hash([]byte(phrase)) << 32
		for j, index := range p.entries {
			d := p.files[j]
			i, _ := slices.BinarySearch(index, h)
			for ; i < len(index) && index[i]>>32 == h>>32; i++ {
				l := d.lines[uint32(index[i])]
				key := d.key(l)
				if len(key) <= len(yomi) || !bytes.HasSuffix(key, []byte(yomi)) {
					continue
				}
				e, _ := ParseLine(d.text(l))
				for _, c := range e.Candidates {
					if c.Kind == Word && c.Word == phrase {
						return true
					}
				}
			}
		}
	}
	return false
}
