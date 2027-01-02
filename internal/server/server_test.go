package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gw31415/neoskkd/internal/jisyo"
	"github.com/gw31415/neoskkd/internal/rank"
	"github.com/gw31415/neoskkd/internal/userdict"
	"github.com/gw31415/neoskkd/protocol"
)

type fake map[string]float64

func (f fake) Score(_, _ string, vs [][]rank.Variant) ([]float64, time.Duration, error) {
	out := make([]float64, len(vs))
	for i, v := range vs {
		out[i] = -50
		for _, x := range v {
			if s, ok := f[x.Output]; ok {
				out[i] = max(out[i], s)
			}
		}
	}
	return out, 0, nil
}

func engine(t *testing.T) *Engine {
	dir := t.TempDir()
	dict := filepath.Join(dir, "jisyo")
	os.WriteFile(dict, []byte("きk /聞/聴/効/[く/効/]/\nこうえん /公園/公演/講演;lecture/a\\b/(concat \"a\\057b\")/\n#かい /第#1回/\n"), 0o644)
	user := filepath.Join(dir, "user")
	os.WriteFile(user, []byte("こうえん /公演/\n"), 0o644)
	d, err := jisyo.Open(dict, "")
	if err != nil {
		t.Fatal(err)
	}
	u, err := userdict.Open(userdict.Options{Path: user, Log: filepath.Join(dir, "ops.jsonl"), Device: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	return &Engine{Dicts: jisyo.Dicts{d}, User: map[string]*userdict.Store{"default": u}, StateDir: dir}
}

func TestLookup(t *testing.T) {
	e := engine(t)
	// Not ready: the order of the dictionaries.
	r := e.Handle(protocol.Request{ID: 1, Op: "lookup", Type: "nasi", Word: "こうえん", Before: "教授の"})
	if r.ID != 1 || r.Sure || len(r.Candidates) != 5 || r.Candidates[0].Text != "公演" || r.Candidates[0].From != "user" {
		t.Fatalf("%+v", r)
	}
	if c := r.Candidates[2]; c.Text != "講演" || c.Annotation != "lecture" || c.Kind != "word" || c.Score != nil {
		t.Errorf("%+v", c)
	}
	if c := r.Candidates[4]; c.Text != "a/b" {
		t.Errorf("concat: %+v", c)
	}
	h := e.Handle(protocol.Request{ID: 2, Op: "health"})
	if *h.Ready || h.Version != protocol.Version {
		t.Errorf("%+v", h)
	}

	e.SetRanker(rank.New(fake{"講演": -0.1, "公演": -6}, rank.Params{}), "fake")
	r = e.Handle(protocol.Request{ID: 3, Op: "lookup", Type: "nasi", Word: "こうえん", Before: "教授の", N: 2})
	if !r.Sure || len(r.Candidates) != 2 || r.Candidates[0].Text != "講演" || r.Candidates[0].Score == nil {
		t.Errorf("%+v", r)
	}
	// With okurigana: the block of く first.
	r = e.Handle(protocol.Request{ID: 4, Op: "lookup", Type: "ari", Word: "きk", Okuri: "く"})
	if r.Candidates[0].Text != "効" || r.Sure {
		t.Errorf("%+v", r)
	}
	r = e.Handle(protocol.Request{ID: 5, Op: "lookup", Type: "nasi", Word: "#かい", Before: "第"})
	if r.Candidates[0].Kind != "numeric" {
		t.Errorf("%+v", r)
	}
	for _, bad := range []protocol.Request{{Op: "x"}, {Op: "lookup", Type: "ari", Word: "きく"}, {Op: "lookup", Type: "y", Word: "き"}} {
		if r := e.Handle(bad); r.Error == "" {
			t.Errorf("%+v: no error", bad)
		}
	}
}

func TestServe(t *testing.T) {
	e := engine(t)
	// Keep the Unix socket path short regardless of TMPDIR.
	dir, err := os.MkdirTemp("/tmp", "neoskkd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	sock := filepath.Join(dir, "d", "s.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if st, _ := os.Stat(sock); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	if _, err := Listen(sock); err == nil {
		t.Error("listened twice")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- e.Serve(ctx, l) }()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	c.Write([]byte(`{"id":1,"op":"health"}` + "\n" + "\n" + `{"id":2,"op":"lookup","type":"nasi","word":"こうえん","unknown":1}` + "\n" + "not json\n"))
	r := bufio.NewReader(c)
	var ids []int64
	for range 3 {
		line, err := r.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var resp protocol.Response
		json.Unmarshal(line, &resp)
		ids = append(ids, resp.ID)
		if resp.ID == 0 && resp.Error == "" {
			t.Errorf("bad request: %s", line)
		}
	}
	if ids[0] != 1 || ids[1] != 2 {
		t.Errorf("%v", ids)
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestComplete(t *testing.T) {
	e := engine(t)
	r := e.Handle(protocol.Request{ID: 1, Op: "complete", Prefix: "こう"})
	if len(r.Entries) != 1 || r.Entries[0].Word != "こうえん" || r.Entries[0].Candidates[0].Text != "公演" || r.Entries[0].Candidates[0].From != "user" {
		t.Errorf("%+v", r)
	}
	if r := e.Handle(protocol.Request{ID: 2, Op: "complete", Prefix: "こうえん"}); len(r.Entries) != 0 {
		t.Errorf("the prefix itself: %+v", r)
	}
}

func TestLearn(t *testing.T) {
	e := engine(t)
	defer e.Close()
	ask := func(r protocol.Request) protocol.Response {
		t.Helper()
		resp := e.Handle(r)
		if resp.Error != "" {
			t.Fatalf("%+v: %s", r, resp.Error)
		}
		return resp
	}
	order := func(client string) string {
		t.Helper()
		r := ask(protocol.Request{Op: "lookup", Type: "nasi", Word: "こうえん", Client: client})
		var ws []string
		for _, c := range r.Candidates {
			ws = append(ws, c.Text)
		}
		return strings.Join(ws, " ")
	}
	// A client of its own (no file taken): its user dictionary is opened
	// when it first learns.
	if r := e.Handle(protocol.Request{Op: "user_list", Client: "macskk"}); r.Error != "" || len(r.Entries) != 0 {
		t.Errorf("%+v", r)
	}
	// The third of the dictionary comes first after two confirmations (1.6·log 3 > log 3).
	for range 2 {
		ask(protocol.Request{Op: "learn", Type: "nasi", Word: "こうえん", Client: "macskk", Candidate: &protocol.Candidate{Text: "講演", Annotation: "lecture"}})
	}
	if got := order("macskk"); !strings.HasPrefix(got, "講演 公園") {
		t.Errorf("learned: %s", got)
	}
	ask(protocol.Request{Op: "register", Type: "nasi", Word: "こうえん", Client: "macskk", Candidate: &protocol.Candidate{Text: "好園"}})
	ask(protocol.Request{Op: "learn", Type: "ari", Word: "きk", Okuri: "く", Client: "macskk", Candidate: &protocol.Candidate{Text: "聞"}})
	r := ask(protocol.Request{Op: "user_list", Client: "macskk"})
	if len(r.Entries) != 2 || r.Entries[0].Word != "きk" || r.Entries[0].Type != "ari" || r.Entries[1].Candidates[0].Text != "好園" || r.Entries[1].Candidates[1].Count != 2 {
		t.Errorf("%+v", r.Entries)
	}
	if e.User["macskk"] == nil {
		t.Fatal("not opened")
	}
	if ue, _ := e.User["macskk"].Lookup("きk"); len(ue.Blocks["く"]) != 1 {
		t.Errorf("block: %+v", ue)
	}
	// Purge: from the user dictionary (the dictionaries keep theirs).
	ask(protocol.Request{Op: "purge", Type: "nasi", Word: "こうえん", Client: "macskk", Candidate: &protocol.Candidate{Text: "好園"}})
	ask(protocol.Request{Op: "purge", Type: "nasi", Word: "こうえん", Client: "macskk", Candidate: &protocol.Candidate{Text: "講演"}})
	if got := order("macskk"); strings.Contains(got, "好園") || !strings.HasPrefix(got, "公園") {
		t.Errorf("purged: %s", got)
	}
	// The default client is apart.
	if got := order(""); !strings.HasPrefix(got, "公演") {
		t.Errorf("default: %s", got)
	}
	for _, bad := range []protocol.Request{
		{Op: "learn", Word: "こうえん"},
		{Op: "learn", Type: "ari", Word: "きく", Candidate: &protocol.Candidate{Text: "聞"}},
	} {
		if r := e.Handle(bad); r.Error == "" {
			t.Errorf("%+v: no error", bad)
		}
	}
}

func TestNoUserAndReverse(t *testing.T) {
	e := engine(t)
	defer e.Close()
	// no_user: the dictionaries only, in their order (a private mode).
	r := e.Handle(protocol.Request{Op: "lookup", Type: "nasi", Word: "こうえん", NoUser: true})
	if len(r.Candidates) != 5 || r.Candidates[0].Text != "公園" || r.Candidates[1].Text != "公演" || r.Candidates[1].From != "dict" {
		t.Errorf("lookup: %+v", r.Candidates)
	}
	e.Handle(protocol.Request{Op: "register", Word: "こうえんかい", Client: "macskk", Candidate: &protocol.Candidate{Text: "講演会"}})
	if r := e.Handle(protocol.Request{Op: "complete", Prefix: "こうえ", Client: "macskk", NoUser: true}); len(r.Entries) != 1 || r.Entries[0].Word != "こうえん" {
		t.Errorf("complete: %+v", r.Entries)
	}
	if r := e.Handle(protocol.Request{Op: "complete", Prefix: "こうえ", Client: "macskk"}); len(r.Entries) != 2 || r.Entries[1].Word != "こうえんかい" {
		t.Errorf("complete: %+v", r.Entries)
	}

	// reverse: the readings of the user dictionary, the latest first.
	e.Handle(protocol.Request{Op: "learn", Type: "ari", Word: "きk", Okuri: "く", Client: "macskk", Candidate: &protocol.Candidate{Text: "聞"}})
	e.Handle(protocol.Request{Op: "learn", Word: "ぶん", Client: "macskk", Candidate: &protocol.Candidate{Text: "聞"}})
	r = e.Handle(protocol.Request{Op: "reverse", Client: "macskk", Candidate: &protocol.Candidate{Text: "聞"}})
	if len(r.Entries) != 2 || r.Entries[0].Word != "ぶん" || r.Entries[1].Word != "きk" || r.Entries[1].Type != "ari" {
		t.Errorf("reverse: %+v", r.Entries)
	}
	if r := e.Handle(protocol.Request{Op: "reverse", Client: "macskk", Candidate: &protocol.Candidate{Text: "公園"}}); r.Error != "" || len(r.Entries) != 0 {
		t.Errorf("not in the user dictionary: %+v", r)
	}
	if r := e.Handle(protocol.Request{Op: "reverse", Client: "macskk"}); r.Error == "" {
		t.Error("no candidate: no error")
	}
}

type precedingOnly struct{ fake }

func (m precedingOnly) Score(left, right string, vs [][]rank.Variant) ([]float64, time.Duration, error) {
	if right != "" {
		panic("unexpected following text")
	}
	return m.fake.Score(left, right, vs)
}

func TestPhraseLookup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dict")
	data := "たいしょう /対象/大将/対称/\nさゆうたいしょう /左右対称;図形/\nうだいしょう /右大将/\nかk /書/掻/\nあせをかく /汗をかく/汗を掻く/\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := jisyo.Open(path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ds := jisyo.Dicts{d}
	e := &Engine{Dicts: ds}
	m := precedingOnly{fake{"対象": 0, "大将": 2, "対称": -1, "書く": 0, "掻く": -2, "書き": 0, "掻き": -2}}
	e.SetRanker(rank.New(m, rank.Params{Phrases: jisyo.IndexPhrases(ds)}), "test")
	for _, tc := range []struct{ before, word, okuri, want string }{
		{"この図形は左右", "たいしょう", "", "対称"},
		{"右", "たいしょう", "", "大将"},
		{"左右。", "たいしょう", "", "対象"},
		{"汗を", "かk", "く", "掻"},
		{"汗を", "かk", "き", "書"},
	} {
		req := protocol.Request{Op: "lookup", Before: tc.before, After: "後続の文", Word: tc.word, Okuri: tc.okuri, NoUser: true}
		if tc.okuri != "" {
			req.Type = "ari"
		}
		r := e.Handle(req)
		if len(r.Candidates) == 0 || r.Candidates[0].Text != tc.want {
			t.Errorf("%+v: %+v", tc, r)
		}
	}
}
