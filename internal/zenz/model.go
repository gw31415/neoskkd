//go:build llama

// Package zenz scores the candidates of a reading with a zenz model (a
// GPT-2 of kana-kanji conversion) through llama.cpp: the log probability of
// each output after the prompt
//
//	\uEE02<left context>\uEE00<reading in katakana>\uEE01<output></s>
//
// It generates no text. It is built with the tag "llama", after `make llama`
// builds llama.cpp (third_party/llama.cpp). For speed, the prefix the jobs share (the context and
// the reading) is computed once in sequence 0, kept from the last call where
// it is the same, and copied to a sequence per job; the rest of every job
// goes in one batch.
package zenz

import (
	"fmt"

	"github.com/gw31415/neoskkd/internal/rank"

	"math"
	"strings"
	"sync"
	"time"
)

// The tags of the prompt of zenz-v3.
const (
	InputTag        = "\uEE00"
	OutputTag       = "\uEE01"
	ContextTag      = "\uEE02"
	RightContextTag = "\uEE07"
)

// Params are the settings of a Model.
type Params struct {
	Path string
	// GPULayers: -1 (all) by default on a build with a GPU; 0 for the CPU.
	GPULayers *int
	// Threads for the CPU (0: llama.cpp's default).
	Threads int
	// MaxLeft is how many characters of the left context are used (40).
	MaxLeft int
	// MaxRight, for a model that learned the right context (40).
	MaxRight int
	// RightContext: the model learned it (zenz-v3.2 and later). Default: by
	// the name of the file.
	RightContext *bool
	// Pre is the pre-tokenizer read ("olmo"; "-" for that of the file).
	Pre string
}

const (
	nSeq = 32
	nCtx = 1024
)

// Model is a zenz model. Its methods are safe for concurrent use; the
// calls run one by one.
type Model struct {
	l        *llama
	end      int32
	maxLeft  int
	maxRight int
	right    bool

	mu     sync.Mutex
	prefix []int32
}

// Load reads the model.
func Load(p Params) (*Model, error) {
	gl := -1
	if p.GPULayers != nil {
		gl = *p.GPULayers
	}
	pre := p.Pre
	switch pre {
	case "":
		pre = "olmo"
	case "-":
		pre = ""
	}
	l, err := openLlama(p.Path, gl, nCtx, nSeq, p.Threads, pre)
	if err != nil {
		return nil, err
	}
	m := &Model{l: l, maxLeft: p.MaxLeft, maxRight: p.MaxRight}
	if m.maxLeft <= 0 {
		m.maxLeft = 40
	}
	if m.maxRight <= 0 {
		m.maxRight = 40
	}
	if p.RightContext != nil {
		m.right = *p.RightContext
	} else {
		m.right = strings.Contains(p.Path, "zenz-v3.2") || strings.Contains(p.Path, "zenz-v3.3")
	}
	// The output ends with "</s>", not the eos of the gguf ("<s>").
	end, err := l.tokenize("</s>", true)
	if err == nil && len(end) == 1 {
		m.end = end[0]
	} else {
		m.end = 3
	}
	return m, nil
}

// Close frees the model.
func (m *Model) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.l.close()
}

// RightContext reports whether the model uses the right context.
func (m *Model) RightContext() bool { return m.right }

// Variant is rank.Variant.
type Variant = rank.Variant

// ToKatakana turns the hiragana of s into katakana.
func ToKatakana(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'ぁ' && r <= 'ゖ' {
			return r + 0x60
		}
		return r
	}, s)
}

// normalize is the text as zenz's tokenizer takes it (preprocessText of
// AzooKeyKanaKanjiConverter).
func normalize(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, " ", "　"), "\n", "")
}

// Prompt is the prompt of reading after left (and before right, for a model
// that learned it).
func (m *Model) Prompt(left, right, reading string) string {
	var b strings.Builder
	if left != "" {
		b.WriteString(ContextTag)
		b.WriteString(lastRunes(left, m.maxLeft))
	}
	if right != "" && m.right {
		b.WriteString(RightContextTag)
		b.WriteString(firstRunes(right, m.maxRight))
	}
	b.WriteString(InputTag)
	b.WriteString(ToKatakana(reading))
	b.WriteString(OutputTag)
	return b.String()
}

func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func (m *Model) tok(s string) ([]int32, error) { return m.l.tokenize(normalize(s), false) }

// Score gives the score of each candidate, the log probability of its best
// variant, and how long it took.
func (m *Model) Score(left, right string, variants [][]Variant) ([]float64, time.Duration, error) {
	t0 := time.Now()
	type job struct {
		prompt, out []int32
		owner       int
	}
	var jobs []job
	cache := map[string][]int32{}
	for i, vs := range variants {
		for _, v := range vs {
			p := m.Prompt(left, right, v.Reading)
			pt, ok := cache[p]
			if !ok {
				var err error
				if pt, err = m.tok(p); err != nil {
					return nil, 0, err
				}
				cache[p] = pt
			}
			ot, err := m.tok(v.Output)
			if err != nil {
				return nil, 0, err
			}
			jobs = append(jobs, job{pt, append(ot, m.end), i})
		}
	}
	out := make([]float64, len(variants))
	for i := range out {
		out[i] = math.Inf(-1)
	}
	if len(jobs) == 0 {
		return out, time.Since(t0), nil
	}
	ps := make([][2][]int32, len(jobs))
	for i, j := range jobs {
		ps[i] = [2][]int32{j.prompt, j.out}
	}
	m.mu.Lock()
	lps, err := m.scoreJobs(ps)
	m.mu.Unlock()
	if err != nil {
		return nil, 0, err
	}
	for i, j := range jobs {
		out[j.owner] = max(out[j.owner], lps[i])
	}
	return out, time.Since(t0), nil
}

// setPrefix puts prefix in sequence 0, keeping what it shares with the last
// one.
func (m *Model) setPrefix(prefix []int32) error {
	lcp := 0
	for lcp < len(m.prefix) && lcp < len(prefix) && m.prefix[lcp] == prefix[lcp] {
		lcp++
	}
	if lcp == 0 {
		m.l.clear()
	} else {
		m.l.seqRm(0, lcp, -1)
	}
	m.prefix = nil
	if lcp < len(prefix) {
		items := make([]item, 0, len(prefix)-lcp)
		for i := lcp; i < len(prefix); i++ {
			items = append(items, item{tok: prefix[i], pos: int32(i), seq: 0})
		}
		if err := m.l.decode(items); err != nil {
			m.l.clear()
			return err
		}
	}
	m.prefix = append([]int32(nil), prefix...)
	return nil
}

// scoreJobs gives the log probability of each job (prompt, output + </s>).
func (m *Model) scoreJobs(jobs [][2][]int32) ([]float64, error) {
	// Each job keeps at least one token of its prompt.
	n := len(jobs[0][0])
	for _, j := range jobs {
		n = min(n, len(j[0]))
	}
	n--
	first := jobs[0][0]
	k := 0
	for k < n {
		same := true
		for _, j := range jobs {
			if j[0][k] != first[k] {
				same = false
				break
			}
		}
		if !same {
			break
		}
		k++
	}
	if err := m.setPrefix(first[:k]); err != nil {
		return nil, err
	}
	var results []float64
	for start := 0; start < len(jobs); start += nSeq - 1 {
		chunk := jobs[start:min(start+nSeq-1, len(jobs))]
		var items []item
		where := make([]int, len(chunk))
		for s, j := range chunk {
			seq := s + 1
			m.l.seqRm(seq, -1, -1)
			if k > 0 {
				m.l.seqCp(0, seq, 0, k)
			}
			ptoks, out := j[0], j[1]
			// The last token (</s>) is not fed: the logits before it tell it.
			toks := append(append([]int32(nil), ptoks[k:]...), out[:len(out)-1]...)
			lastPrompt := len(ptoks) - 1 - k
			where[s] = len(items) + lastPrompt
			for i, t := range toks {
				items = append(items, item{tok: t, pos: int32(k + i), seq: int32(seq), logits: i >= lastPrompt})
			}
		}
		if len(items)+k > nCtx {
			return nil, fmt.Errorf("too long: %d tokens", len(items)+k)
		}
		err := m.l.decode(items)
		if err == nil {
			for s, j := range chunk {
				lp := 0.0
				for i, t := range j[1] {
					lp += logSoftmaxAt(m.l.logits(where[s]+i), t)
				}
				results = append(results, lp)
			}
		}
		for s := range chunk {
			m.l.seqRm(s+1, -1, -1)
		}
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

func logSoftmaxAt(logits []float32, tok int32) float64 {
	mx := float64(logits[0])
	for _, v := range logits {
		mx = max(mx, float64(v))
	}
	sum := 0.0
	for _, v := range logits {
		sum += math.Exp(float64(v) - mx)
	}
	return float64(logits[tok]) - mx - math.Log(sum)
}
