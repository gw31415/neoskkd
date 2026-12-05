package rank

import (
	"testing"
	"time"

	"github.com/gw31415/neoskkd/internal/jisyo"
)

// fake scores the outputs it knows, after a left context it records.
type fake struct {
	lm   map[string]float64
	left *string
}

func (f fake) Score(left, _ string, vs [][]Variant) ([]float64, time.Duration, error) {
	*f.left = left
	out := make([]float64, len(vs))
	for i, v := range vs {
		out[i] = -100
		for _, x := range v {
			if s, ok := f.lm[x.Output]; ok {
				out[i] = max(out[i], s)
			}
		}
	}
	return out, 0, nil
}

func cands(ws ...string) []Source {
	var out []Source
	for _, w := range ws {
		out = append(out, Source{jisyo.Candidate{Word: w, Kind: jisyo.Word}, FromDict})
	}
	return out
}

func first(r Result) string { return r.Candidates[0].Word }

func TestRank(t *testing.T) {
	var left string
	r := New(fake{map[string]float64{"公園": -5, "講演": -0.1, "公演": -3}, &left}, Params{})
	res, _ := r.Rank(Query{Reading: "こうえん", Before: "近所の公園で遊ぶ。教授の"}, cands("公園", "講演", "公演"))
	if first(res) != "講演" || !res.Sure || left != "教授の" {
		t.Errorf("%+v left %q", res, left)
	}
	// The order of the dictionaries counts: 公園 -5, 講演 -0.1-log 2, 公演 -3-log 3.
	if res.Candidates[1].Word != "公演" {
		t.Errorf("second %q", res.Candidates[1].Word)
	}
	// Without the text before: as they were, not sure.
	res, _ = r.Rank(Query{Reading: "こうえん", Before: "遊ぶ。"}, cands("公園", "講演"))
	if first(res) != "公園" || res.Sure || res.Candidates[0].HasScore {
		t.Errorf("no text: %+v", res)
	}
}

func TestRankOkuri(t *testing.T) {
	var left string
	r := New(fake{map[string]float64{"効く": -0.5, "聞く": -4, "利き": -0.1}, &left}, Params{})
	res, _ := r.Rank(Query{Reading: "き", Consonant: "k", Okuri: "く", Before: "薬が"}, cands("聞", "利", "効"))
	if first(res) != "効" {
		t.Errorf("%+v", res)
	}
	// The okurigana not told: every kana of the row.
	res, _ = r.Rank(Query{Reading: "き", Consonant: "k", Before: "薬が"}, cands("聞", "利", "効"))
	if first(res) != "利" {
		t.Errorf("row: %+v", res)
	}
}

func TestRankKinds(t *testing.T) {
	var left string
	r := New(fake{map[string]float64{"第一回": -1, "一回": -9}, &left}, Params{TopK: 2})
	cs := []Source{
		{jisyo.Candidate{Word: "#1回", Kind: jisyo.Numeric}, FromDict},
		{jisyo.Candidate{Word: "(lisp)", Kind: jisyo.Lisp}, FromDict},
		{jisyo.Candidate{Word: "回", Kind: jisyo.Word}, FromDict},
	}
	res, _ := r.Rank(Query{Reading: "#かい", Before: "第"}, cs)
	// Fewer than two to score: the order as it was.
	if first(res) != "#1回" || res.Sure {
		t.Errorf("%+v", res)
	}
}

func TestCurrentSentence(t *testing.T) {
	for _, tc := range [][2]string{
		{"前の文。今の文の", "今の文の"},
		{"一行目\n二行目", "二行目"},
		{"終わり。", ""},
		{"あいうえおかきくけこ", "かきくけこ"},
	} {
		if got := CurrentSentence(tc[0], 5); got != tc[1] {
			t.Errorf("%q: %q", tc[0], got)
		}
	}
}

func TestMerge(t *testing.T) {
	m := Merge([]jisyo.Candidate{{Word: "公演"}}, []jisyo.Candidate{{Word: "公園"}, {Word: "公演"}})
	if len(m) != 2 || m[0].Word != "公演" || m[0].From != FromUser || m[1].From != FromDict {
		t.Errorf("%+v", m)
	}
}
