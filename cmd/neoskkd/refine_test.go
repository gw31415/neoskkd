//go:build llama

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gw31415/neoskkd/internal/jisyo"
	"github.com/gw31415/neoskkd/internal/rank"
)

func TestLeftContextWithRefinement(t *testing.T) {
	base, z, dict := os.Getenv("NEOSKKD_SHUNTI"), os.Getenv("NEOSKKD_REFINE"), os.Getenv("NEOSKKD_HUGE")
	if base == "" || z == "" || dict == "" {
		t.Skip("set NEOSKKD_SHUNTI, NEOSKKD_REFINE and NEOSKKD_HUGE")
	}
	c := common{backend: "shunti", model: filepath.Join(base, "shuntelligence-open-S9.bin"), refine: z, dicts: list{dict}, threads: 2}
	ds, err := c.openDicts()
	if err != nil {
		t.Fatal(err)
	}
	m, err := c.loadModel()
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if m.refine == nil {
		t.Fatal("missing refiner")
	}
	r := rank.New(m, rank.Params{Refine: m.refine, Phrases: jisyo.IndexPhrases(ds)})
	for _, tc := range []struct{ left, word, want string }{
		{"翻訳の", "せいど", "精度"}, {"教育", "せいど", "制度"},
		{"損害を", "ほしょう", "補償"}, {"品質を", "ほしょう", "保証"}, {"人権を", "ほしょう", "保障"},
		{"国の安全を", "ほしょう", "保障"}, {"被害を", "ほしょう", "補償"},
	} {
		cs := rank.Merge(nil, ds.Lookup(tc.word).Ordered(""))
		res, err := r.Rank(rank.Query{Before: tc.left, Reading: tc.word}, cs)
		if err != nil || len(res.Candidates) == 0 || res.Candidates[0].Word != tc.want {
			t.Errorf("%s%s: want %s, got %+v (%v)", tc.left, tc.word, tc.want, res, err)
		}
	}
}
