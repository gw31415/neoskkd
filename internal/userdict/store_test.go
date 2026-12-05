package userdict

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const start = `;; okuri-ari entries.
きk /効/聞/[く/効/]/
おおi /多/
;; okuri-nasi entries.
こうえん /公演/講演;lecture/
かんじ /漢字/
`

func open(t *testing.T, dir, dev, path string) *Store {
	t.Helper()
	s, err := Open(Options{Path: path, Log: filepath.Join(dir, dev+".jsonl"), Device: dev})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func write(t *testing.T, s *Store, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Sync(); err != nil {
		t.Fatal(err)
	}
}

func kinds(ops []Op) string {
	var out []string
	for _, o := range ops {
		w := o.Midashi + ":" + o.Word
		if o.Block != "" {
			w = o.Midashi + "[" + o.Block + "]:" + o.Word
		}
		out = append(out, o.Kind+" "+w)
	}
	return strings.Join(out, ", ")
}

const empty = ";; okuri-ari entries.\n;; okuri-nasi entries.\n"

// words are the candidates of m, the latest confirmed first, with their
// counts: "講演2".
func words(s *Store, m string) []string {
	e, _ := s.Lookup(m)
	if e == nil {
		return nil
	}
	var out []string
	for _, c := range e.Candidates {
		out = append(out, fmt.Sprintf("%s%d", c.Word, c.Count))
	}
	return out
}

func TestImport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user-jisyo")
	os.WriteFile(path, []byte(start), 0o600)
	s := open(t, dir, "a", path)
	if got := read(t, path); got != empty {
		t.Errorf("not emptied:\n%s", got)
	}
	if got := words(s, "こうえん"); !slices.Equal(got, []string{"公演1", "講演1"}) {
		t.Errorf("%v", got)
	}
	if e, _ := s.Lookup("こうえん"); e.Candidates[1].Annotation != "lecture" {
		t.Errorf("%+v", e)
	}
	if e, _ := s.Lookup("きk"); len(e.Blocks["く"]) != 1 || e.Blocks["く"][0].Word != "効" {
		t.Errorf("%+v", e)
	}
	if got := s.Complete("こう"); !slices.Equal(got, []string{"こうえん"}) {
		t.Errorf("%v", got)
	}
	if ops, _ := s.Ops(0); len(ops) != 7 {
		t.Errorf("%d: %s", len(ops), kinds(ops))
	}
}

// What goda writes after it read the empty file: the reading it learned.
func TestClientChanges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user-jisyo")
	os.WriteFile(path, []byte(start), 0o600)
	s := open(t, dir, "a", path)
	ops0, _ := s.Ops(0)
	since := ops0[len(ops0)-1].T
	next := func(want string) {
		t.Helper()
		ops, _ := s.Ops(since)
		if got := kinds(ops); got != want {
			t.Errorf("%s, want %s", got, want)
		}
		if len(ops) > 0 {
			since = ops[len(ops)-1].T
		}
	}

	write(t, s, path, empty+"こうえん /講演;lecture/\n")
	next("confirm こうえん:講演")
	if got := words(s, "こうえん"); !slices.Equal(got, []string{"講演2", "公演1"}) {
		t.Errorf("%v", got)
	}
	if got := read(t, path); got != empty {
		t.Errorf("not emptied:\n%s", got)
	}
	// The same again: confirmed again.
	write(t, s, path, empty+"こうえん /講演;lecture/\n")
	next("confirm こうえん:講演")
	if got := words(s, "こうえん"); !slices.Equal(got, []string{"講演3", "公演1"}) {
		t.Errorf("%v", got)
	}
	// With okurigana: the block too.
	write(t, s, path, ";; okuri-ari entries.\nきk /聞/[く/聞/]/\n;; okuri-nasi entries.\n")
	next("confirm きk[く]:聞, confirm きk:聞")
	if e, _ := s.Lookup("きk"); e.Candidates[0].Word != "聞" || len(e.Blocks["く"]) != 2 {
		t.Errorf("%+v", e)
	}
	// The ages in use: 講演 the confirmation of 聞 after it (once, though
	// recorded with its block), 公演 also the two of 講演.
	if e, _ := s.Lookup("こうえん"); e.Candidates[0].Since != 1 || e.Candidates[1].Since != 3 {
		t.Errorf("%+v", e.Candidates)
	}

	// While the server is not running.
	s.Close()
	os.WriteFile(path, []byte(empty+"あい /愛/\n"), 0o600)
	s = open(t, dir, "a", path)
	next("confirm あい:愛")
	if got := read(t, path); got != empty {
		t.Errorf("%s", got)
	}
}

func TestSync(t *testing.T) {
	dir := t.TempDir()
	pa, pb := filepath.Join(dir, "a-jisyo"), filepath.Join(dir, "b-jisyo")
	os.WriteFile(pa, []byte(start), 0o600)
	a := open(t, dir, "a", pa)
	b := open(t, dir, "b", pb) // no file
	write(t, b, pb, empty+"こうえん /講演/\n")
	opsA, _ := a.Ops(0)
	opsB, _ := b.Ops(0)
	for range 2 { // twice: the same
		if err := a.Apply(opsB); err != nil {
			t.Fatal(err)
		}
		if err := b.Apply(opsA); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []*Store{a, b} {
		if got := words(s, "こうえん"); !slices.Equal(got, []string{"講演2", "公演1"}) {
			t.Errorf("%s: %v", s.Device(), got)
		}
	}
	if got := read(t, pb); got != empty {
		t.Errorf("%s", got)
	}
	// A deletion on a: after it, b's confirmations do not count.
	del := Op{Kind: Delete, Midashi: "こうえん", Word: "講演", Stamp: Stamp{T: time.Now().UnixNano() + 1e9, Dev: "a"}}
	a.Apply([]Op{del})
	b.Apply([]Op{del})
	if got := words(b, "こうえん"); !slices.Equal(got, []string{"公演1"}) {
		t.Errorf("%v", got)
	}
}

func TestEUCJP(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user-jisyo")
	os.WriteFile(path, []byte(";; okuri-nasi entries.\n\xa4\xa2\xa4\xa4 /\xb0\xa6/\n"), 0o600) // あい /愛/
	s, err := Open(Options{Path: path, Encoding: "euc-jp", Log: filepath.Join(dir, "ops.jsonl"), Device: "a"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := words(s, "あい"); !slices.Equal(got, []string{"愛1"}) {
		t.Errorf("%v", got)
	}
}

func TestMovedUp(t *testing.T) {
	for _, c := range []struct {
		rank []int
		want []bool
	}{
		{[]int{2, 0, 1, 3}, []bool{true, false, false, false}},
		{[]int{-1, 0, 1}, []bool{false, false, false}},
		{[]int{0, 1, 2}, []bool{false, false, false}},
		{[]int{1, 0}, []bool{true, false}},
	} {
		if got := movedUp(c.rank); !slices.Equal(got, c.want) {
			t.Errorf("%v: %v", c.rank, got)
		}
	}
}
