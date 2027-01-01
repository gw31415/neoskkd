package rank

import (
	"strings"
	"testing"
	"time"

	"github.com/gw31415/neoskkd/internal/jisyo"
	"github.com/gw31415/neoskkd/internal/userdict"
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
	for i, w := range ws {
		out = append(out, Source{Candidate: jisyo.Candidate{Word: w, Kind: jisyo.Word}, From: FromDict, Rank: i})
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
	// The order of the dictionaries counts: 公園 -5, 講演 -0.1-(log 2)/2, 公演 -3-(log 3)/2.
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
		{Candidate: jisyo.Candidate{Word: "#1回", Kind: jisyo.Numeric}, From: FromDict, Rank: 0},
		{Candidate: jisyo.Candidate{Word: "(lisp)", Kind: jisyo.Lisp}, From: FromDict, Rank: 1},
		{Candidate: jisyo.Candidate{Word: "回", Kind: jisyo.Word}, From: FromDict, Rank: 2},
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
	w := func(s string) jisyo.Candidate { return jisyo.Candidate{Word: s, Kind: jisyo.Word} }
	user := []userdict.Learned{
		{Candidate: w("公演"), Count: 2},
		{Candidate: w("孔園"), Count: 1, Since: 2000},
		{Candidate: w("好園"), Count: 1},
	}
	m := Merge(user, []jisyo.Candidate{w("公園"), w("講演"), w("公演"), w("孔園")})
	if len(m) != 5 || m[2].Word != "公演" || m[2].From != FromUser || m[2].Rank != 2 || m[0].From != FromDict || m[4].Rank != -1 {
		t.Fatalf("%+v", m)
	}
	// Without the model: by the priors. 好園, only in the user dictionary
	// (registered), first; 公演 confirmed twice now goes up past 公園
	// (1.6·log 3 − log 3 > 0); 孔園, two half-lives of use ago, does not pass 講演.
	r := New(nil, Params{})
	res, _ := r.Rank(Query{Reading: "こうえん", Before: "教授の"}, m)
	var got []string
	for _, c := range res.Candidates {
		got = append(got, c.Word)
	}
	if strings.Join(got, " ") != "好園 公演 公園 講演 孔園" {
		t.Errorf("%v", got)
	}
	// With the model sure of 講演: it wins over the confirmation.
	var left string
	r = New(fake{map[string]float64{"講演": -1, "公演": -6, "公園": -5, "孔園": -9, "好園": -9}, &left}, Params{})
	res, _ = r.Rank(Query{Reading: "こうえん", Before: "教授の"}, m)
	if res.Candidates[0].Word != "講演" {
		t.Errorf("%+v", res.Candidates)
	}
}

// slow is a model that answers after a while.
type slow struct{ d time.Duration }

func (s slow) Score(_, _ string, vs [][]Variant) ([]float64, time.Duration, error) {
	time.Sleep(s.d)
	out := make([]float64, len(vs))
	out[len(out)-1] = 100 // the last first
	return out, s.d, nil
}

func TestRankBudget(t *testing.T) {
	q := Query{Reading: "かんじ", Before: "大事な"}
	cs := cands("漢字", "幹事", "感じ")
	r := New(slow{200 * time.Millisecond}, Params{Budget: 20 * time.Millisecond})
	t0 := time.Now()
	res, err := r.Rank(q, cs)
	if err != nil {
		t.Fatal(err)
	}
	if el := time.Since(t0); el > 150*time.Millisecond {
		t.Errorf("waited %v for a budget of 20ms", el)
	}
	if !res.Late || first(res) != "漢字" || res.Candidates[0].HasScore {
		t.Errorf("late=%v first=%s: want the order of the priors", res.Late, first(res))
	}
	r = New(slow{0}, Params{Budget: time.Second})
	if res, _ := r.Rank(q, cs); res.Late || first(res) != "感じ" {
		t.Errorf("late=%v first=%s: want the model's order in time", res.Late, first(res))
	}
}

func TestFrequentAlternative(t *testing.T) {
	var left string
	r := New(fake{map[string]float64{"公園": -3.5, "講演": 0}, &left}, Params{})
	cs := cands("公園", "講演")
	cs[0].Count = 20
	for before, want := range map[string]string{"教授の": "講演", "": "公園", "前の文。": "公園"} {
		res, err := r.Rank(Query{Reading: "こうえん", Before: before}, cs)
		if err != nil || first(res) != want {
			t.Errorf("%q: got %+v %v", before, res, err)
		}
	}
}

func TestRefine(t *testing.T) {
	var baseLeft, secondLeft string
	primary := fake{map[string]float64{"A": 0, "B": -1, "C": -9}, &baseLeft}
	second := fake{map[string]float64{"A": -4, "B": 0, "C": 0}, &secondLeft}
	cs := cands("A", "B", "C")
	cs[0].Count = 20
	r := New(primary, Params{Refine: second})
	for _, before := range []string{"", "前文。"} {
		res, err := r.Rank(Query{Before: before}, cs)
		if err != nil || first(res) != "A" || res.Candidates[0].HasScore || secondLeft != "" {
			t.Fatalf("%q: %+v %v", before, res, err)
		}
	}
	res, err := r.Rank(Query{Before: "前文。左"}, cs)
	if err != nil || first(res) != "B" || secondLeft != "左" || baseLeft != secondLeft {
		t.Fatalf("%+v %v", res, err)
	}
	secondLeft = ""
	primary.lm["B"] = -20
	res, err = r.Rank(Query{Before: "左"}, cs)
	if err != nil || first(res) != "A" || secondLeft != "" {
		t.Fatalf("uncontested: %+v %v", res, err)
	}
}

func TestRefineTimeoutKeepsFirstPass(t *testing.T) {
	var left string
	primary := fake{map[string]float64{"A": -1, "B": 0, "C": -2}, &left}
	r := New(primary, Params{Refine: slow{200 * time.Millisecond}, Budget: 30 * time.Millisecond})
	res, err := r.Rank(Query{Before: "左"}, cands("A", "B", "C"))
	if err != nil || res.Late || !res.Candidates[0].Scored || first(res) != "B" {
		t.Fatalf("%+v %v", res, err)
	}
}
