//go:build llama

package zenz

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

// The log probabilities of the Python prototype (llama-cpp-python 0.3.38,
// zenzserv/scorer.py) for testdata/logprobs.json: made by
// scripts/reference_logprobs.py.
type refCase struct {
	Left     string      `json:"left"`
	Variants [][]Variant `json:"variants"`
	Want     []float64   `json:"want"`
}

func loadModel(t testing.TB) *Model {
	path := os.Getenv("NEOSKKD_MODEL")
	if path == "" {
		t.Skip("NEOSKKD_MODEL is not set")
	}
	cpu := 0
	m, err := Load(Params{Path: path, GPULayers: &cpu})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func TestReferenceLogprobs(t *testing.T) {
	m := loadModel(t)
	b, err := os.ReadFile("../../testdata/logprobs.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []refCase
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	worst := 0.0
	defer func() { t.Logf("largest difference: %.5f", worst) }()
	// Twice: the second time the prefix is kept from the first.
	for round := range 2 {
		for _, c := range cases {
			got, _, err := m.Score(c.Left, "", c.Variants)
			if err != nil {
				t.Fatal(err)
			}
			for i := range got {
				worst = max(worst, math.Abs(got[i]-c.Want[i]))
				if math.Abs(got[i]-c.Want[i]) > 0.05 {
					t.Errorf("round %d %q %v: %.4f, want %.4f", round, c.Left, c.Variants[i], got[i], c.Want[i])
				}
			}
		}
	}
}

func TestPromptKatakana(t *testing.T) {
	if got := ToKatakana("きかいー"); got != "キカイー" {
		t.Errorf("%q", got)
	}
}
