package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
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
	os.WriteFile(dict, []byte("きk /聞/聴/効/[く/効/]/\nこうえん /公園/講演;lecture/公演/a\\b/(concat \"a\\057b\")/\n#かい /第#1回/\n"), 0o644)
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
	return &Engine{Dicts: jisyo.Dicts{d}, User: map[string]*userdict.Store{"": u}}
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
	sock := filepath.Join(t.TempDir(), "d", "s.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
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
