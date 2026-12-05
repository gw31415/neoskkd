package userdict

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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

func words(s *Store, m string) []string {
	e, _ := s.Lookup(m)
	var out []string
	for _, c := range e.Candidates {
		out = append(out, c.Word)
	}
	return out
}

func TestImport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user-jisyo")
	os.WriteFile(path, []byte(start), 0o600)
	s := open(t, dir, "a", path)
	if got := read(t, path); got != start {
		t.Errorf("written though the same:\n%s", got)
	}
	if got := words(s, "こうえん"); !slices.Equal(got, []string{"公演", "講演"}) {
		t.Errorf("%v", got)
	}
	if e, _ := s.Lookup("きk"); e.Blocks["く"][0].Word != "効" {
		t.Errorf("%+v", e)
	}
	if got := s.Complete("こう"); !slices.Equal(got, []string{"こうえん"}) {
		t.Errorf("%v", got)
	}
	// Another record of the same file makes the same dictionary.
	ops, _ := s.Ops(0)
	if len(ops) != 7 {
		t.Errorf("%d: %s", len(ops), kinds(ops))
	}
	st := newState()
	for _, o := range ops {
		st.apply(o)
	}
	if got := st.view().format(); got != start {
		t.Errorf("view of the ops:\n%s", got)
	}
}

func TestClientChanges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "user-jisyo")
	os.WriteFile(path, []byte(start), 0o600)
	s := open(t, dir, "a", path)
	ops0, _ := s.Ops(0)
	since := ops0[len(ops0)-1].T

	// A confirmation: 講演 first, こうえん to the top (as goda writes it).
	learned := strings.Replace(start, "こうえん /公演/講演;lecture/\nかんじ /漢字/\n", "こうえん /講演;lecture/公演/\nかんじ /漢字/\n", 1)
	write(t, s, path, learned)
	ops, _ := s.Ops(since)
	if got := kinds(ops); got != "confirm こうえん:講演" {
		t.Errorf("%s", got)
	}
	since = ops[len(ops)-1].T
	// かんじ learned: to the top.
	learned2 := strings.Replace(learned, "こうえん /講演;lecture/公演/\nかんじ /漢字/\n", "かんじ /感じ/漢字/\nこうえん /講演;lecture/公演/\n", 1)
	write(t, s, path, learned2)
	ops, _ = s.Ops(since)
	if got := kinds(ops); got != "confirm かんじ:感じ" {
		t.Errorf("%s", got)
	}
	since = ops[len(ops)-1].T
	// With okurigana: 聞 first, in a new block of け.
	learned3 := strings.Replace(learned2, "きk /効/聞/[く/効/]/\nおおi /多/\n", "きk /聞/効/[く/効/]/[け/聞/]/\nおおi /多/\n", 1)
	write(t, s, path, learned3)
	ops, _ = s.Ops(since)
	if got := kinds(ops); got != "confirm きk[け]:聞, confirm きk:聞" {
		t.Errorf("%s", got)
	}
	since = ops[len(ops)-1].T
	// A purge.
	purged := strings.Replace(learned3, "こうえん /講演;lecture/公演/", "こうえん /講演;lecture/", 1)
	write(t, s, path, purged)
	ops, _ = s.Ops(since)
	if got := kinds(ops); got != "delete こうえん:公演" {
		t.Errorf("%s", got)
	}
	if got := read(t, path); got != purged {
		t.Errorf("written back:\n%s", got)
	}
	if got := words(s, "こうえん"); !slices.Equal(got, []string{"講演"}) {
		t.Errorf("%v", got)
	}

	// While the server is not running.
	s.Close()
	down := strings.Replace(purged, "かんじ /感じ/漢字/\n", "", 1)
	os.WriteFile(path, []byte(down), 0o600)
	s = open(t, dir, "a", path)
	ops, _ = s.Ops(since)
	if got := kinds(ops); !strings.HasSuffix(got, "delete かんじ:感じ, delete かんじ:漢字") {
		t.Errorf("%s", got)
	}
	if got := read(t, path); got != down {
		t.Errorf("%s", got)
	}
}

func TestSync(t *testing.T) {
	dir := t.TempDir()
	pa, pb := filepath.Join(dir, "a-jisyo"), filepath.Join(dir, "b-jisyo")
	os.WriteFile(pa, []byte(start), 0o600)
	a := open(t, dir, "a", pa)
	b := open(t, dir, "b", pb) // no file yet
	all, _ := a.Ops(0)
	if err := b.Apply(all); err != nil {
		t.Fatal(err)
	}
	if got := read(t, pb); got != start {
		t.Errorf("b:\n%s", got)
	}
	// Both learn at once; the operations go both ways.
	write(t, a, pa, strings.Replace(start, "こうえん /公演/講演;lecture/\n", "", 1)+"")
	write(t, a, pa, strings.Replace(read(t, pa), ";; okuri-nasi entries.\n", ";; okuri-nasi entries.\nこうえん /講演;lecture/公演/\n", 1))
	write(t, a, pa, strings.Replace(read(t, pa), ";; okuri-nasi entries.\n", ";; okuri-nasi entries.\nいぬ /犬/\n", 1))
	write(t, b, pb, strings.Replace(start, ";; okuri-nasi entries.\n", ";; okuri-nasi entries.\nあい /愛/\n", 1))
	opsA, _ := a.Ops(0)
	opsB, _ := b.Ops(0)
	if err := a.Apply(opsB); err != nil {
		t.Fatal(err)
	}
	if err := b.Apply(opsA); err != nil {
		t.Fatal(err)
	}
	fa, fb := read(t, pa), read(t, pb)
	if fa != fb {
		t.Errorf("not the same:\n%s\n%s", fa, fb)
	}
	if !strings.Contains(fa, "いぬ /犬/\nこうえん /講演;lecture/公演/\n") || !strings.Contains(fa, "あい /愛/") {
		t.Errorf("%s", fa)
	}
	// goda writes before it read ours: what it lacks of ours is kept.
	stale := strings.Replace(start, "かんじ /漢字/\n", "", 1)
	stale = strings.Replace(stale, ";; okuri-nasi entries.\n", ";; okuri-nasi entries.\nかんじ /感じ/漢字/\nあい /愛/\n", 1)
	write(t, b, pb, stale) // made from b's own last file, not from the one with いぬ
	got := read(t, pb)
	if !strings.Contains(got, "いぬ /犬/") || !strings.Contains(got, "こうえん /講演;lecture/公演/") || !strings.Contains(got, ";; okuri-nasi entries.\nかんじ /感じ/漢字/\n") {
		t.Errorf("lost:\n%s", got)
	}
	if got := words(b, "あい"); !slices.Equal(got, []string{"愛"}) {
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
	if got := words(s, "あい"); !slices.Equal(got, []string{"愛"}) {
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
