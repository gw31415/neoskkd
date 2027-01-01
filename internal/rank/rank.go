// Package rank orders the candidates of a reading by the text before it.
// Each candidate has a prior
//
//	prior = WUser·log(1+count)·2^(−since/HalfLife) − WRank·log(1+rank)
//
// where rank is its place in the dictionaries (0 for a word only the user
// dictionary has), count how many times it was confirmed and since how
// many confirmations (of any word) came after its last (no bonus for a word
// never confirmed): the bonus fades with use, not while it is not used. The candidates are in the
// order of their priors; the first TopK of them, with the text before, are
// ordered by
//
//	score = lm + prior/2 + phrase bonus
//
// where lm is the log probability of the candidate after the current
// sentence of the text before. A word learned is so not first whatever the
// text: the model wins when it is sure enough.
package rank

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gw31415/neoskkd/internal/jisyo"
	"github.com/gw31415/neoskkd/internal/userdict"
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
	// Refine optionally scores close alternatives with a second model.
	Refine  Scorer
	Phrases *jisyo.Phrases // complete expressions in the system dictionaries
	TopK    int            // candidates scored (12)
	WRank   float64        // weight of the order of the dictionaries (1.0)
	WUser   float64        // weight of the confirmations (1.6)
	// HalfLife is how many confirmations of other words halve the bonus
	// of one (1000).
	HalfLife int
	Margin   float64 // the first is sure when its score exceeds the second's by this (2.0)
	MaxLeft  int     // characters of the sentence used (40)
	// Always scores even without text before (neoskkd bench).
	Always bool
	// Budget, if not 0, is how long Rank waits for the model: past it,
	// Rank gives the order of the priors (Result.Late), and the model
	// finishes in the background. When the memory is short, the pages of
	// the model may be swapped out, and a lookup can take seconds: a
	// client that gives up waiting would then have no candidates at all.
	Budget time.Duration
}

// Ranker orders candidates (by their priors only without a Scorer).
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
	if p.WUser == 0 {
		p.WUser = 1.6
	}
	if p.HalfLife <= 0 {
		p.HalfLife = 1000
	}
	if p.Margin == 0 {
		p.Margin = 2.0
	}
	if p.MaxLeft <= 0 {
		p.MaxLeft = 40
	}
	return &Ranker{s: s, p: p}
}

// Budget is Params.Budget.
func (r *Ranker) Budget() time.Duration { return r.p.Budget }

// From is where a candidate came from.
type From string

const (
	FromUser From = "user"
	FromDict From = "dict"
)

// Source is a candidate from the dictionaries and the user dictionary.
type Source struct {
	jisyo.Candidate
	// From is FromUser for a word confirmed.
	From From
	// Rank is its place in the dictionaries (-1: not there).
	Rank int
	// Count is how many times it was confirmed, Since how many
	// confirmations came after the last.
	Count int
	Since int
}

// Ranked is a candidate in its new place.
type Ranked struct {
	Source
	// Prior is the score without the model.
	Prior float64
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
	// Before is the text before the reading.
	Before string
}

// Result is the order of the candidates.
type Result struct {
	Candidates []Ranked
	Sure       bool
	// Sentence is the text before used ("" when not scored).
	Sentence string
	Model    time.Duration
	// Late is set when the model did not answer within Params.Budget:
	// the candidates are in the order of the priors.
	Late bool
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

// Merge is the candidates of the dictionaries in their order, then the
// words only the user dictionary has, each with its confirmations.
func Merge(user []userdict.Learned, dict []jisyo.Candidate) []Source {
	var out []Source
	at := map[string]int{}
	for _, c := range dict {
		if _, ok := at[c.Word]; !ok {
			at[c.Word] = len(out)
			out = append(out, Source{Candidate: c, From: FromDict, Rank: len(out)})
		}
	}
	for _, u := range user {
		if i, ok := at[u.Word]; ok {
			s := &out[i]
			s.From, s.Count, s.Since = FromUser, u.Count, u.Since
			if s.Annotation == "" {
				s.Annotation = u.Annotation
			}
			continue
		}
		at[u.Word] = len(out)
		out = append(out, Source{Candidate: u.Candidate, From: FromUser, Rank: -1, Count: u.Count, Since: u.Since})
	}
	return out
}

// prior is the score of c without the model.
func (r *Ranker) prior(c Source) float64 {
	p := 0.0
	if c.Rank > 0 {
		p -= r.p.WRank * math.Log1p(float64(c.Rank))
	}
	if c.Count > 0 {
		p += r.p.WUser * math.Log1p(float64(c.Count)) * math.Exp2(-float64(c.Since)/float64(r.p.HalfLife))
	}
	return p
}

func byScore(a, b float64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	}
	return 0
}

// Rank orders the candidates of q.
func (r *Ranker) Rank(q Query, cands []Source) (Result, error) {
	res := Result{Candidates: make([]Ranked, len(cands))}
	for i, c := range cands {
		res.Candidates[i] = Ranked{Source: c, Prior: r.prior(c)}
	}
	slices.SortStableFunc(res.Candidates, func(a, b Ranked) int { return byScore(a.Prior, b.Prior) })
	left := CurrentSentence(q.Before, r.p.MaxLeft)
	if r.s == nil || left == "" && !r.p.Always {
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
	started := time.Now()
	lms, d, late, err := score(r.s, left, variants, r.p.Budget)
	if late {
		res.Late = true
		return res, nil
	}
	if err != nil {
		return res, err
	}
	res.Model, res.Sentence = d, left
	prefix := []rune(left)
	for j, i := range scorable {
		c := &head[i]
		c.LM, c.Scored = lms[j], true
		// A whole dictionary expression is strong evidence. Never guess
		// a missing okurigana for the phrase lookup.
		if (q.Consonant == "" || q.Okuri != "") && r.p.Phrases.Matches(prefix, c.Word+q.Okuri, q.Reading+q.Okuri) {
			c.Score = 5
		}
	}
	for i := range head {
		// Keep full priors on the unscored path.
		head[i].Score += head[i].LM + head[i].Prior/2
		head[i].HasScore = true
	}
	if r.p.Refine != nil && left != "" {
		r.refine(started, left, head, scorable, variants)
		res.Model = time.Since(started)
	}
	// Numeric and Lisp candidates get the mean of the final model scores.
	var fill float64
	for _, i := range scorable {
		fill += head[i].LM
	}
	fill /= float64(len(scorable))
	for i := range head {
		if !head[i].Scored {
			head[i].LM = fill
			head[i].Score += fill
		}
	}
	slices.SortStableFunc(head, func(a, b Ranked) int { return byScore(a.Score, b.Score) })
	res.Sure = left != "" && head[0].Scored && head[0].Score-head[1].Score >= r.p.Margin
	return res, nil
}

// refine only compares alternatives that can still win. Unlike the first
// pass it is optional: a timeout or error keeps the context-aware order.
func (r *Ranker) refine(started time.Time, left string, head []Ranked, scorable []int, variants [][]Variant) {
	const limit = 6.0
	best := math.Inf(-1)
	for _, i := range scorable {
		best = max(best, head[i].Score)
	}
	var indices []int
	var subset [][]Variant
	for j, i := range scorable {
		if best-head[i].Score < limit {
			indices = append(indices, i)
			subset = append(subset, variants[j])
		}
	}
	remaining := r.p.Budget - time.Since(started)
	if len(indices) < 2 || (r.p.Budget > 0 && remaining <= 0) {
		return
	}
	lp, _, late, err := score(r.p.Refine, left, subset, remaining)
	if late || err != nil || len(lp) != len(indices) {
		return
	}
	for _, v := range lp {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return
		}
	}
	// Compare log odds within this reading. Bound the effect of rare
	// spellings split into many tokens.
	peak := slices.Max(lp)
	for j, i := range indices {
		delta := min(limit, 1.5*(peak-lp[j]))
		head[i].Score -= delta
		head[i].LM -= delta
	}
}

// score asks the model, waiting at most Params.Budget (late: it did not
// answer in time; its answer is then dropped).
func score(s Scorer, left string, variants [][]Variant, budget time.Duration) (lms []float64, d time.Duration, late bool, err error) {
	if budget <= 0 {
		lms, d, err = s.Score(left, "", variants)
		return lms, d, false, err
	}
	type answer struct {
		lms []float64
		d   time.Duration
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		lms, d, err := s.Score(left, "", variants)
		ch <- answer{lms, d, err}
	}()
	t := time.NewTimer(budget)
	defer t.Stop()
	select {
	case a := <-ch:
		return a.lms, a.d, false, a.err
	case <-t.C:
		return nil, 0, true, nil
	}
}
