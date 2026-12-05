package usersync

import (
	"context"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gw31415/neoskkd/internal/server"
	"github.com/gw31415/neoskkd/internal/userdict"
)

func engine(t *testing.T) *server.Engine {
	t.Helper()
	e := &server.Engine{StateDir: t.TempDir()}
	t.Cleanup(e.Close)
	return e
}

func device(t *testing.T, e *server.Engine) string {
	d, err := userdict.DeviceName(filepath.Join(e.StateDir, "device"))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// view is what a user dictionary has: readings, their candidates and counts.
func view(e *server.Engine, client string) string {
	st := e.UserStore(client, false)
	if st == nil {
		return ""
	}
	out := ""
	for _, k := range st.List("") {
		en, _ := st.Lookup(k)
		out += k + ":"
		for _, c := range en.Candidates {
			out += fmt.Sprintf(" %s×%d", c.Word, c.Count)
		}
		out += "\n"
	}
	return out
}

func learn(t *testing.T, e *server.Engine, client, midashi, word string) {
	t.Helper()
	if err := e.UserStore(client, true).Learn(false, midashi, "", word); err != nil {
		t.Fatal(err)
	}
}

func TestConverge(t *testing.T) {
	hub, a, b := engine(t), engine(t), engine(t)
	srv := httptest.NewServer(&Handler{Stores: hub, Device: device(t, hub), Allow: Tailnet})
	defer srv.Close()
	peer := func(e *server.Engine) *Peer {
		return &Peer{URL: srv.URL, Stores: e, Device: device(t, e), State: StateFile(e.StateDir, srv.URL)}
	}
	pa, pb := peer(a), peer(b)
	ctx := context.Background()
	sync := func() {
		t.Helper()
		for _, p := range []*Peer{pa, pb, pa} {
			if err := p.Sync(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}

	learn(t, hub, "goda", "かんじ", "漢字")
	learn(t, a, "goda", "こうえん", "講演")
	learn(t, a, "goda", "こうえん", "講演")
	learn(t, b, "goda", "こうえん", "公演")
	learn(t, b, "amacskk", "きしゃ", "記者")
	sync()
	want := view(hub, "goda")
	if want == "" || view(a, "goda") != want || view(b, "goda") != want {
		t.Fatalf("goda differs:\nhub %s\na %s\nb %s", want, view(a, "goda"), view(b, "goda"))
	}
	if v := view(a, "amacskk"); v != "きしゃ: 記者×1\n" || view(hub, "amacskk") != v {
		t.Fatalf("amacskk: a %q hub %q", v, view(hub, "amacskk"))
	}
	t.Log(want)

	// A deletion on one device reaches the others; syncing again changes
	// nothing.
	if ok, err := b.UserStore("goda", false).Purge(false, "こうえん", "講演"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	sync()
	sync()
	want = view(b, "goda")
	if view(a, "goda") != want || view(hub, "goda") != want {
		t.Fatalf("after the deletion:\nhub %s\na %s\nb %s", view(hub, "goda"), view(a, "goda"), want)
	}
	ops, _ := a.UserStore("goda", false).Ops(0)
	if len(ops) != 5 { // 4 confirmations, 1 deletion: each once
		t.Fatalf("a has %d operations, not 5", len(ops))
	}
}

// A hub made again (its state lost) gets everything again.
func TestHubAgain(t *testing.T) {
	a := engine(t)
	learn(t, a, "goda", "かんじ", "漢字")
	sync := func(hub *server.Engine) {
		t.Helper()
		srv := httptest.NewServer(&Handler{Stores: hub, Device: device(t, hub), Allow: Tailnet})
		defer srv.Close()
		// The same URL for both hubs: the cursors are kept by URL.
		p := &Peer{URL: srv.URL, Stores: a, Device: device(t, a), State: StateFile(a.StateDir, "http://hub")}
		if err := p.Sync(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	h1, h2 := engine(t), engine(t)
	sync(h1)
	sync(h2)
	if v := view(h2, "goda"); v != "かんじ: 漢字×1\n" {
		t.Fatalf("the new hub has %q", v)
	}
}

func TestForbidden(t *testing.T) {
	h := &Handler{Stores: engine(t), Allow: nil}
	srv := httptest.NewServer(h)
	defer srv.Close()
	p := &Peer{URL: srv.URL, Stores: engine(t)}
	if err := p.Sync(context.Background()); err == nil {
		t.Fatal("synced with an address not allowed")
	}
}
