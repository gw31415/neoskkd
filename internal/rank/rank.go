// Package rank orders the candidates of a reading by the text before it:
// the candidates of the user dictionary (in the order learned) and of the
// dictionaries (in their order), the first TopK of them scored by the model
//
//	score = lm − WRank·log(1+rank)
//
// where lm is the log probability of the candidate after the current
// sentence of the text before, and rank its place in that order. The others
// follow in their order.
package rank

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gw31415/neoskkd/internal/jisyo"
)

// Variant is a reading and an output to score for a candidate: with
// okurigana, one per okurigana ("おおい" → "多い").
type Variant struct {
	Reading string // hiragana
	Output  string
}

// Scorer gives the score of each candidate's best variant after left (and
// before right): the log probability of a language model (internal/zenz),
// or minus the cost of the path of a converter (internal/shunti).
type Scorer interface {
	Score(left, right string, variants [][]Variant) ([]float64, time.Duration, error)
}

// Params are the settings of a Ranker.
type Params struct {
	TopK    int     // candidates scored (12)
	WRank   float64 // weight of the order of the dictionaries (1.0)
	Margin  float64 // the first is sure when its score exceeds the second's by this (2.0)
	MaxLeft int     // characters of the sentence used (40)
	// Always scores even without text before (neoskkd bench).
	Always bool
}

// Ranker orders candidates.
type Ranker struct {
	s Scorer
	p Params
}

// New returns a Ranker; the zero values of p are the defaults.
func New(s Scorer, p Params) *Ranker {
	if p.TopK <= 0 {
		p.TopK = 12
	}
	if p.WRank == 0 {
		p.WRank = 1.0
	}
	if p.Margin == 0 {
		p.Margin = 2.0
	}
	if p.MaxLeft <= 0 {
		p.MaxLeft = 40
	}
	return &Ranker{s: s, p: p}
}

// From is where a candidate came from.
type From string

const (
	FromUser From = "user"
	FromDict From = "dict"
)

// Source is a candidate from a dictionary.
type Source struct {
	jisyo.Candidate
	From From
}

// Ranked is a candidate in its new place.
type Ranked struct {
	Source
	// Score is the total score, when HasScore: the TopK first, when the
	// text before is known.
	Score    float64
	HasScore bool
	// LM is the log probability from the model, when Scored (false for a
	// numeric or Lisp candidate, which is given the mean).
	LM     float64
	Scored bool
}

// Query is a lookup.
type Query struct {
	// Reading without the consonant ("おお"), and the consonant of the
	// okurigana ("i"), "" without okurigana.
	Reading, Consonant string
	// Okuri is the okurigana typed ("い"), "" when unknown.
	Okuri string
	// Before is the text before the reading, After that after it.
	Before, After string
}

// Result is the order of the candidates.
type Result struct {
	Candidates []Ranked
	Sure       bool
	// Sentence is the text before used ("" when not scored).
	Sentence string
	Model    time.Duration
}

// SentenceEnds end a sentence.
const SentenceEnds = "。．！？!?\n"

// CurrentSentence is the end of before after the last end of a sentence,
// at most n characters: the words of the sentences before draw the model
// to others of the same reading ("公園で遊ぶ。教授の" → 公園).
func CurrentSentence(before string, n int) string {
	if i := strings.LastIndexAny(before, SentenceEnds); i >= 0 {
		_, size := utf8.DecodeRuneInString(before[i:])
		before = before[i+size:]
	}
	before = strings.TrimSpace(before)
	if r := []rune(before); len(r) > n {
		before = string(r[len(r)-n:])
	}
	return before
}

// okuriRows are the okurigana a consonant may be, when it was not told.
var okuriRows = map[string]string{
	"a": "あ", "i": "い", "u": "う", "e": "え", "o": "お",
	"k": "かきくけこ", "g": "がぎぐげご", "s": "さしすせそ", "z": "ざじずぜぞ", "j": "じ",
	"t": "たちつてとっ", "c": "ち", "d": "だぢづでど", "n": "なにぬねのん", "h": "はひふへほ",
	"f": "ふ", "b": "ばびぶべぼ", "p": "ぱぴぷぺぽ", "m": "まみむめも", "y": "やゆよ",
	"r": "らりるれろ", "w": "わを", "x": "ぁぃぅぇぉゃゅょっ",
}

// Merge is the order goda gives them: those of the user dictionary, then
// those of the dictionaries, each word once (the first kept).
func Merge(user, dict []jisyo.Candidate) []Source {
	var out []Source
	seen := map[string]bool{}
	add := func(cs []jisyo.Candidate, f From) {
		for _, c := range cs {
			if !seen[c.Word] {
				seen[c.Word] = true
				out = append(out, Source{c, f})
			}
		}
	}
	add(user, FromUser)
	add(dict, FromDict)
	return out
}

// Rank orders the candidates of q.
func (r *Ranker) Rank(q Query, cands []Source) (Result, error) {
	res := Result{Candidates: make([]Ranked, len(cands))}
	for i, c := range cands {
		res.Candidates[i] = Ranked{Source: c}
	}
	left := CurrentSentence(q.Before, r.p.MaxLeft)
	if left == "" && !r.p.Always {
		return res, nil
	}
	var okuris []string
	if q.Consonant != "" {
		if q.Okuri != "" {
			okuris = []string{q.Okuri}
		} else {
			for _, k := range okuriRows[q.Consonant] {
				okuris = append(okuris, string(k))
			}
		}
		if len(okuris) == 0 {
			return res, nil
		}
	}
	head := res.Candidates[:min(r.p.TopK, len(cands))]
	var scorable []int
	var variants [][]Variant
	for i, c := range head {
		if c.Kind != jisyo.Word || c.Word == "" || strings.Contains(q.Reading, "#") {
			continue
		}
		if q.Consonant != "" {
			vs := make([]Variant, len(okuris))
			for j, o := range okuris {
				vs[j] = Variant{Reading: q.Reading + o, Output: c.Word + o}
			}
			variants = append(variants, vs)
		} else {
			variants = append(variants, []Variant{{Reading: q.Reading, Output: c.Word}})
		}
		scorable = append(scorable, i)
	}
	if len(scorable) < 2 {
		return res, nil
	}
	lms, d, err := r.s.Score(left, q.After, variants)
	if err != nil {
		return res, err
	}
	res.Model, res.Sentence = d, left
	// Those not scored in the head (numeric, Lisp) get the mean, so that
	// they stay about where they were.
	fill := 0.0
	for _, lm := range lms {
		fill += lm
	}
	fill /= float64(len(lms))
	for i := range head {
		head[i].LM = fill
	}
	for j, i := range scorable {
		head[i].LM = lms[j]
		head[i].Scored = true
	}
	type keyed struct {
		Ranked
		rank int
	}
	ks := make([]keyed, len(head))
	for i, c := range head {
		c.Score = c.LM - r.p.WRank*math.Log1p(float64(i))
		c.HasScore = true
		ks[i] = keyed{c, i}
	}
	slices.SortStableFunc(ks, func(a, b keyed) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return a.rank - b.rank
	})
	for i, k := range ks {
		head[i] = k.Ranked
	}
	res.Sure = left != "" && head[0].Scored && head[0].Score-head[1].Score >= r.p.Margin
	return res, nil
}
