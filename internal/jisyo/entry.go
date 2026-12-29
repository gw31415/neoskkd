// Package jisyo reads the dictionaries of SKK (the SKK-JISYO format) into
// neoskkd's own form of an entry, which does not depend on how a line of
// SKK-JISYO writes it: the reading and the consonant of its okurigana
// apart, each candidate's word and annotation apart, the okuri blocks
// ("[い/多/]") by their okurigana, and the numeric ("#1") and Lisp
// candidates marked as such. Another format (the JSON of skk-dict's new
// format, when it is decided) is another reader of the same form.
package jisyo

import (
	"strconv"
	"strings"
)

// Kind is the kind of a candidate.
type Kind string

const (
	// Word is a word as it is.
	Word Kind = "word"
	// Numeric is a template of the numeric conversion ("第#1回"), which
	// the client expands.
	Numeric Kind = "numeric"
	// Lisp is a Lisp expression the client evaluates ("(current-time-string)").
	Lisp Kind = "lisp"
)

// Candidate is a candidate of a reading.
type Candidate struct {
	// Word, unescaped: (concat "a\057b") is "a/b". The Lisp expression
	// itself for a Lisp candidate.
	Word string
	// Annotation without the ";", unescaped.
	Annotation string
	Kind       Kind
}

// Entry is the candidates of a reading.
type Entry struct {
	// Reading without the consonant of the okurigana ("おお" of "おおi").
	Reading string
	// Okuri is that consonant ("i"), "" for a reading without okurigana.
	Okuri      string
	Candidates []Candidate
	// Blocks are the candidates by the okurigana ("い" → 多), from the okuri
	// blocks.
	Blocks map[string][]Candidate
}

// Midashi is the key of the entry in SKK-JISYO ("おおi").
func (e *Entry) Midashi() string { return e.Reading + e.Okuri }

// SplitMidashi splits a key of SKK-JISYO into the reading and the consonant
// of its okurigana: "おおi" → "おお", "i". A key of ASCII only ("file") or
// one ending with ">" (a prefix) has none.
func SplitMidashi(m string) (reading, okuri string) {
	if hasOkuri(m) {
		return m[:len(m)-1], string(m[len(m)-1])
	}
	return m, ""
}

func hasOkuri[T string | []byte](m T) bool {
	if len(m) < 2 || m[len(m)-1] < 'a' || m[len(m)-1] > 'z' {
		return false
	}
	for i := 0; i < len(m)-1; i++ {
		if m[i] >= 0x80 {
			return true
		}
	}
	return false
}

// ParseLine parses a line of SKK-JISYO: "おおi /多/大/[い/多/]/". ok is false
// for a comment or a line that is no entry.
func ParseLine(line string) (e Entry, ok bool) {
	if line == "" || line[0] == ';' {
		return e, false
	}
	key, body, found := strings.Cut(line, " ")
	if !found || key == "" {
		return e, false
	}
	e.Reading, e.Okuri = SplitMidashi(key)
	numeric := strings.Contains(key, "#")
	body = strings.TrimSpace(body)
	body = strings.TrimPrefix(body, "/")
	body = strings.TrimSuffix(body, "/")
	var block string
	inBlock := false
	for _, part := range strings.Split(body, "/") {
		switch {
		case strings.HasPrefix(part, "[") && !inBlock:
			inBlock, block = true, part[1:]
			continue
		case part == "]" && inBlock:
			inBlock = false
			continue
		case part == "":
			continue
		}
		c := ParseCandidate(part, numeric)
		if inBlock {
			if e.Blocks == nil {
				e.Blocks = map[string][]Candidate{}
			}
			e.Blocks[block] = append(e.Blocks[block], c)
		} else {
			e.Candidates = append(e.Candidates, c)
		}
	}
	return e, len(e.Candidates) > 0 || len(e.Blocks) > 0
}

// ParseCandidate parses a candidate of SKK-JISYO ("撃;(fire) 銃を撃つ"),
// of a numeric reading with numeric.
func ParseCandidate(s string, numeric bool) Candidate {
	word, ann, _ := strings.Cut(s, ";")
	c := Candidate{Word: word, Annotation: unconcat(ann), Kind: Word}
	switch {
	case strings.HasPrefix(word, "("):
		if w, ok := concat(word); ok {
			c.Word = w
		} else {
			c.Kind = Lisp
		}
	case numeric && strings.Contains(word, "#"):
		c.Kind = Numeric
	}
	return c
}

// unconcat is s, or the string of the concat that s is.
func unconcat(s string) string {
	if w, ok := concat(s); ok {
		return w
	}
	return s
}

// concat gives the string of (concat "..." ...), the way SKK-JISYO writes
// a word with "/" or ";": ok is false for another expression.
func concat(s string) (string, bool) {
	rest, ok := strings.CutPrefix(s, "(concat ")
	if !ok {
		return "", false
	}
	rest, ok = strings.CutSuffix(strings.TrimSpace(rest), ")")
	if !ok {
		return "", false
	}
	var b strings.Builder
	for rest = strings.TrimSpace(rest); rest != ""; rest = strings.TrimSpace(rest) {
		if rest[0] != '"' {
			return "", false
		}
		// The end of the string literal.
		i := 1
		for i < len(rest) && rest[i] != '"' {
			if rest[i] == '\\' {
				i++
			}
			i++
		}
		if i >= len(rest) {
			return "", false
		}
		lit, err := unquote(rest[1:i])
		if err != nil {
			return "", false
		}
		b.WriteString(lit)
		rest = rest[i+1:]
	}
	return b.String(), true
}

// unquote unescapes the inside of a string literal of Emacs Lisp: \057 is
// octal, \" and \\ are themselves.
func unquote(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		if s[i] >= '0' && s[i] <= '7' {
			j := i
			for j < len(s) && j < i+3 && s[j] >= '0' && s[j] <= '7' {
				j++
			}
			n, err := strconv.ParseUint(s[i:j], 8, 8)
			if err != nil {
				return "", err
			}
			b.WriteByte(byte(n))
			i = j - 1
			continue
		}
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String(), nil
}

// Format writes c back as SKK-JISYO does: a word or an annotation with
// "/" or ";" as (concat "...").
func Format(c Candidate) string {
	s := escape(c.Word, c.Kind != Lisp)
	if c.Annotation != "" {
		s += ";" + escape(c.Annotation, true)
	}
	return s
}

func escape(s string, quote bool) string {
	if !quote || !strings.ContainsAny(s, "/;") {
		return s
	}
	var b strings.Builder
	b.WriteString(`(concat "`)
	for _, r := range s {
		switch r {
		case '/':
			b.WriteString(`\057`)
		case ';':
			b.WriteString(`\073`)
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(`")`)
	return b.String()
}
