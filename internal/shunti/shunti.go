// Package shunti scores the candidates of a reading with shuntelligence
// (the converter of shunti IME: a lattice of a dictionary whose edges a small
// Transformer scores with the context, https://github.com/shuntilettuce/shuntelligence),
// whose engine (third_party/shuntelligence, C++17 with the standard library
// only) is compiled in by cgo.
//
// The engine converts a reading after the left context into its k best
// paths, each with a cost. The score of a candidate is minus the cost of the
// path that writes it, divided by Scale; one not among the k best gets that
// of the worst, less Miss.
package shunti

/*
#cgo CXXFLAGS: -std=c++17 -O2 -pthread -w
#cgo LDFLAGS: -lm -pthread
#cgo linux LDFLAGS: -lstdc++
#cgo darwin LDFLAGS: -lc++
#include <stdint.h>
#include <stdlib.h>
#include "capi.h"

// zs_convert converts on one thread (the paths are kept per thread): it sets
// the right context, converts, and copies the paths.
static int zs_convert(kkc_engine *e, const uint16_t *ctx, int nctx, const uint16_t *kana, int nk,
		const uint16_t *right, int nright, int k, uint16_t *out, int cap,
		double *costs, int32_t *counts, int32_t *ends, int32_t *lens, int wcap, uint16_t *text, int tcap) {
	if (nright > 0) kkc_set_right_ctx(e, right, nright);
	int n = kkc_convert(e, ctx, nctx, kana, nk, k, 1, out, cap);
	if (n < 0) return n;
	return kkc_last_paths(e, k, costs, counts, ends, lens, wcap, text, tcap);
}
*/
import "C"

import (
	"errors"
	"math"
	"os"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/gw31415/neoskkd/internal/rank"
)

// Params are the settings of an Engine.
type Params struct {
	// Lex is the dictionary (kkc_lex_clean.bin), Model the model
	// (shuntelligence-open-S9.bin).
	Lex, Model string
	// Variants is the table of the variants of writing
	// (kkc_variants_clean.tsv), optional.
	Variants string
	// K is how many paths the engine gives (40).
	K int
	// Scale divides the costs into scores (default 1000: with a Margin of 2,
	// sure of 15 of the 27 cases of testdata/cases.tsv with S9, 13 right).
	Scale float64
	// Miss is how much less a candidate not among the paths gets than the
	// worst (default 2, after Scale).
	Miss float64
	// Threads of the engine (0: its default).
	Threads int
	// MaxLeft, MaxRight are the characters of the context given (40, 40).
	MaxLeft, MaxRight int
}

// Engine is a shuntelligence engine. It is safe for concurrent use: the
// calls run one by one.
type Engine struct {
	p  Params
	mu sync.Mutex
	e  *C.kkc_engine
}

// Open reads the dictionary and the model.
func Open(p Params) (*Engine, error) {
	for _, f := range []string{p.Lex, p.Model} {
		if _, err := os.Stat(f); err != nil {
			return nil, err
		}
	}
	if p.K <= 0 {
		p.K = 40
	}
	if p.Scale <= 0 {
		p.Scale = 1000
	}
	if p.Miss <= 0 {
		p.Miss = 2
	}
	if p.MaxLeft <= 0 {
		p.MaxLeft = 40
	}
	if p.MaxRight <= 0 {
		p.MaxRight = 40
	}
	lex, model := C.CString(p.Lex), C.CString(p.Model)
	defer C.free(unsafe.Pointer(lex))
	defer C.free(unsafe.Pointer(model))
	e := C.kkc_open_files(lex, model)
	if e == nil {
		return nil, errors.New("shuntelligence: cannot open the dictionary or the model")
	}
	// S9, M5 and XS6 learned the latin words as "mid2" (PureXS2 ignores it).
	C.kkc_set_latin_mid2(e, 1)
	if p.Threads > 0 {
		C.kkc_set_threads(e, C.int(p.Threads))
	}
	if p.Variants != "" {
		b, err := os.ReadFile(p.Variants)
		if err != nil {
			C.kkc_close(e)
			return nil, err
		}
		u := utf16.Encode([]rune(string(b)))
		if len(u) > 0 {
			C.kkc_set_variants(e, (*C.uint16_t)(unsafe.Pointer(&u[0])), C.int(len(u)))
		}
	}
	return &Engine{p: p, e: e}, nil
}

// Close frees the engine.
func (en *Engine) Close() {
	en.mu.Lock()
	defer en.mu.Unlock()
	if en.e != nil {
		C.kkc_close(en.e)
		en.e = nil
	}
}

// RightContext reports whether the model learned the text after.
func (en *Engine) RightContext() bool {
	en.mu.Lock()
	defer en.mu.Unlock()
	return C.kkc_has_right_ctx(en.e) != 0
}

// Path is a conversion of the reading and its cost (less is better).
type Path struct {
	Text string
	Cost float64
}

func u16(s string) []uint16 { return utf16.Encode([]rune(s)) }

func ptr(u []uint16) *C.uint16_t {
	if len(u) == 0 {
		return nil
	}
	return (*C.uint16_t)(unsafe.Pointer(&u[0]))
}

// Convert gives the k best paths of kana after left (and before right).
func (en *Engine) Convert(left, kana, right string, k int) ([]Path, error) {
	ctx, kn, rt := u16(lastRunes(left, en.p.MaxLeft)), u16(kana), u16(firstRunes(right, en.p.MaxRight))
	if len(kn) == 0 {
		return nil, nil
	}
	const wcap, tcap = 4096, 16384
	out := make([]uint16, 1<<14)
	costs := make([]float64, k)
	counts := make([]int32, k)
	ends := make([]int32, wcap)
	lens := make([]int32, wcap)
	text := make([]uint16, tcap)
	en.mu.Lock()
	n := C.zs_convert(en.e, ptr(ctx), C.int(len(ctx)), ptr(kn), C.int(len(kn)), ptr(rt), C.int(len(rt)),
		C.int(k), ptr(out), C.int(len(out)),
		(*C.double)(unsafe.Pointer(&costs[0])), (*C.int32_t)(unsafe.Pointer(&counts[0])),
		(*C.int32_t)(unsafe.Pointer(&ends[0])), (*C.int32_t)(unsafe.Pointer(&lens[0])), C.int(wcap),
		ptr(text), C.int(tcap))
	en.mu.Unlock()
	if n < 0 {
		return nil, errors.New("shuntelligence: the conversion failed")
	}
	var paths []Path
	w, t := 0, 0
	for p := range int(n) {
		var b []uint16
		for range counts[p] {
			b = append(b, text[t:t+int(lens[w])]...)
			t += int(lens[w])
			w++
		}
		paths = append(paths, Path{string(utf16.Decode(b)), costs[p]})
	}
	return paths, nil
}

// Score gives the score of each candidate's best variant (rank.Scorer).
func (en *Engine) Score(left, right string, variants [][]rank.Variant) ([]float64, time.Duration, error) {
	t0 := time.Now()
	costs := map[string]map[string]float64{} // reading → text → cost
	worst := map[string]float64{}
	for _, vs := range variants {
		for _, v := range vs {
			if _, ok := costs[v.Reading]; ok {
				continue
			}
			paths, err := en.Convert(left, v.Reading, right, en.p.K)
			if err != nil {
				return nil, 0, err
			}
			m := map[string]float64{}
			w := 0.0
			for _, p := range paths {
				if _, ok := m[p.Text]; !ok {
					m[p.Text] = p.Cost
				}
				w = max(w, p.Cost)
			}
			costs[v.Reading], worst[v.Reading] = m, w
		}
	}
	out := make([]float64, len(variants))
	for i, vs := range variants {
		out[i] = math.Inf(-1)
		for _, v := range vs {
			s := -worst[v.Reading]/en.p.Scale - en.p.Miss
			if c, ok := costs[v.Reading][v.Output]; ok {
				s = -c / en.p.Scale
			}
			out[i] = max(out[i], s)
		}
	}
	return out, time.Since(t0), nil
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
