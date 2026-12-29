package jisyo

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func words(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Word)
	}
	return out
}

func TestParseLine(t *testing.T) {
	e, ok := ParseLine(`おおi /大/多;many/[い/多/]/[き/大/]/`)
	if !ok || e.Reading != "おお" || e.Okuri != "i" {
		t.Fatalf("%+v", e)
	}
	if got := words(e.Candidates); !slices.Equal(got, []string{"大", "多"}) {
		t.Errorf("candidates %q", got)
	}
	if e.Candidates[1].Annotation != "many" {
		t.Errorf("annotation %q", e.Candidates[1].Annotation)
	}
	if got := words(e.Ordered("い")); !slices.Equal(got, []string{"多", "大"}) {
		t.Errorf("ordered %q", got)
	}
	if got := words(e.Ordered("")); !slices.Equal(got, []string{"大", "多"}) {
		t.Errorf("ordered without okuri %q", got)
	}
}

func TestKinds(t *testing.T) {
	e, _ := ParseLine(`#かい /第#1回/#3回/(skk-current-date)/(concat "and\057or");x/`)
	want := []Candidate{
		{"第#1回", "", Numeric}, {"#3回", "", Numeric},
		{"(skk-current-date)", "", Lisp}, {"and/or", "x", Word},
	}
	if !slices.Equal(e.Candidates, want) {
		t.Errorf("%+v", e.Candidates)
	}
	if e.Reading != "#かい" || e.Okuri != "" {
		t.Errorf("%q %q", e.Reading, e.Okuri)
	}
	c := Candidate{Word: "a/b", Annotation: "x;y", Kind: Word}
	if got := Format(c); got != `(concat "a\057b");(concat "x\073y")` {
		t.Errorf("format %q", got)
	}
	if p := ParseCandidate(Format(c), false); p != c {
		t.Errorf("round trip %+v", p)
	}
}

func TestSplitMidashi(t *testing.T) {
	for _, tc := range [][3]string{{"おおi", "おお", "i"}, {"file", "file", ""}, {"かんじ", "かんじ", ""}, {"ちょう>", "ちょう>", ""}} {
		r, o := SplitMidashi(tc[0])
		if r != tc[1] || o != tc[2] {
			t.Errorf("%q: %q %q", tc[0], r, o)
		}
	}
}

func TestFileUnsorted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jisyo")
	os.WriteFile(path, []byte(";; okuri-ari entries.\nわたるr /渡/亘/\nあつi /暑/熱/厚/\n;; okuri-nasi entries.\nこうえん /公園/講演/\nかんじ /漢字/\nこうえん /公演/公園/\n"), 0o644)
	d, err := Open(path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if got := d.Complete("", 0); !slices.Equal(got, []string{"かんじ", "こうえん"}) {
		t.Fatalf("completions %q", got)
	}
	e, ok := d.Lookup("こうえん")
	if !ok || !slices.Equal(words(e.Candidates), []string{"公園", "講演", "公演"}) {
		t.Errorf("%+v", e)
	}
	if e, _ := d.Lookup("あつi"); !slices.Equal(words(e.Candidates), []string{"暑", "熱", "厚"}) {
		t.Errorf("%+v", e)
	}
	if _, ok := d.Lookup("こう"); ok {
		t.Error("こう found")
	}
}

func TestEUCJP(t *testing.T) {
	path := os.Getenv("NEOSKKD_JISYO_L")
	if path == "" {
		t.Skip("NEOSKKD_JISYO_L is not set")
	}
	d, err := Open(path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	e, ok := d.Lookup("こうえん")
	if !ok || !slices.Contains(words(e.Candidates), "講演") {
		t.Errorf("%+v", e)
	}
}

func TestComplete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jisyo")
	os.WriteFile(path, []byte("こうえんかい /講演会/\nこう /高/\nこうえん /公園/\nこうえi /[い/恋/]/\nこうえんち /公園地/\nかんじ /漢字/\n"), 0o644)
	d, _ := Open(path, "")
	if got := d.Complete("こうえ", 0); !slices.Equal(got, []string{"こうえん", "こうえんかい", "こうえんち"}) {
		t.Errorf("%q", got)
	}
	if got := (Dicts{d, d}).Complete("こうえん", 1); !slices.Equal(got, []string{"こうえんかい"}) {
		t.Errorf("limit: %q", got)
	}
}
