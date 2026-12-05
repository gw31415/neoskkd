package usersync

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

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
			if c.Since > 0 {
				out += fmt.Sprintf("(%d)", c.Since)
			}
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

// hub serves an engine; Changed rings its streams.
func hub(t *testing.T) (*server.Engine, *httptest.Server) {
	e := engine(t)
	h := &Handler{Stores: e, Device: device(t, e), Allow: Tailnet}
	e.Changed = func(c string, own bool) { h.Changed(c) }
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return e, srv
}

// peer runs a peer of the hub at url, until the test ends.
func peer(t *testing.T, url string) *server.Engine {
	e := engine(t)
	p := &Peer{URL: url, Stores: e, Device: device(t, e), State: StateFile(e.StateDir, "http://hub")}
	e.Changed = func(c string, own bool) {
		if own {
			p.Changed(c)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })
	go func() { p.Run(ctx); close(done) }()
	return e
}

// until waits for f to hold.
func until(t *testing.T, what string, f func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatalf("not %s", what)
}

func TestConverge(t *testing.T) {
	h, srv := hub(t)
	learn(t, h, "goda", "かんじ", "漢字")
	pa := peer(t, srv.URL)
	learn(t, pa, "goda", "こうえん", "講演")
	b := peer(t, srv.URL)
	learn(t, b, "goda", "こうえん", "公演")
	learn(t, b, "amacskk", "きしゃ", "記者")

	same := func() bool {
		w := view(h, "goda")
		return w != "" && view(pa, "goda") == w && view(b, "goda") == w &&
			view(pa, "amacskk") == "きしゃ: 記者×1\n" && view(h, "amacskk") == view(pa, "amacskk")
	}
	until(t, "converged", same)
	t.Log(view(h, "goda"))

	// A deletion on one peer reaches the other at once.
	if ok, err := b.UserStore("goda", false).Purge(false, "こうえん", "講演"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	until(t, "deleted on the other peer", func() bool {
		return same() && view(pa, "goda") == view(b, "goda") && view(pa, "goda") == "かんじ: 漢字×1(2)\nこうえん: 公演×1\n"
	})
	time.Sleep(100 * time.Millisecond)
	ops, _ := pa.UserStore("goda", false).Ops(0)
	if len(ops) != 4 { // 漢字, 講演, 公演, the deletion: each once, though they came back
		t.Fatalf("a has %d operations, not 4: %v", len(ops), ops)
	}
}

// A peer catches up after the hub comes back, and a hub made again gets
// everything again.
func TestReconnect(t *testing.T) {
	a := engine(t)
	learn(t, a, "goda", "かんじ", "漢字")
	h1, srv1 := hub(t)
	p := &Peer{URL: srv1.URL, Stores: a, Device: device(t, a), State: StateFile(a.StateDir, "http://hub")}
	p.init()
	p.load()
	// run connects to url until stop.
	run := func(url string) (stop func()) {
		t.Helper()
		p.URL = url
		ctx, cancel := context.WithCancel(context.Background())
		ready, done := make(chan struct{}), make(chan struct{})
		go func() { p.session(ctx, ready); close(done) }()
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatal("no hello")
		}
		var once sync.Once
		stop = func() { once.Do(func() { cancel(); <-done }) }
		t.Cleanup(stop)
		return stop
	}
	stop := run(srv1.URL)
	until(t, "sent", func() bool { return view(h1, "goda") == "かんじ: 漢字×1\n" })
	stop()
	learn(t, h1, "goda", "こうえん", "講演") // while a is away
	learn(t, a, "goda", "きしゃ", "記者")
	stop = run(srv1.URL)
	until(t, "caught up", func() bool { w := view(a, "goda"); return w == view(h1, "goda") && len(w) > 40 })
	stop()

	// A hub made again gets everything, the hub's own operations too.
	h2, srv2 := hub(t)
	stop = run(srv2.URL)
	until(t, "sent again", func() bool { return view(h2, "goda") == view(a, "goda") })
	stop()

	// This device's record lost: it takes everything again.
	a.Close()
	os.Remove(filepath.Join(a.StateDir, "userdict-goda.jsonl"))
	a.User = nil
	stop = run(srv2.URL)
	until(t, "taken again", func() bool { return view(a, "goda") == view(h2, "goda") })
	stop()
}

func TestForbidden(t *testing.T) {
	h := &Handler{Stores: engine(t), Allow: nil}
	srv := httptest.NewServer(h)
	defer srv.Close()
	p := &Peer{URL: srv.URL, Stores: engine(t)}
	p.init()
	p.load()
	if err := p.session(context.Background(), nil); err == nil {
		t.Fatal("synced with an address not allowed")
	}
}

// A backlog larger than a batch, on both sides, goes over in batches.
func TestBacklog(t *testing.T) {
	h, srv := hub(t)
	a := engine(t)
	// Recorded at once (Learn writes the record each time: slow).
	bulk := func(e *server.Engine, dev, midashi string) {
		var ops []userdict.Op
		for i := range 2*batch + 10 {
			ops = append(ops, userdict.Op{Kind: userdict.Confirm, Midashi: fmt.Sprintf("%s%d", midashi, i), Word: "語", Raw: "語", Stamp: userdict.Stamp{T: int64(i + 1), Dev: dev}})
		}
		if err := e.UserStore("goda", true).Apply(ops); err != nil {
			t.Fatal(err)
		}
	}
	bulk(h, device(t, h), "はぶ")
	bulk(a, device(t, a), "えー")
	p := &Peer{URL: srv.URL, Stores: a, Device: device(t, a), State: StateFile(a.StateDir, "http://hub")}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t0 := time.Now()
	go func() { p.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	until(t, "caught up", func() bool {
		return len(h.UserStore("goda", false).List("")) == 2*(2*batch+10) && len(a.UserStore("goda", false).List("")) == 2*(2*batch+10)
	})
	t.Logf("caught up in %v", time.Since(t0))
}

// The hub compacts its record while a peer streams: the peer reads it
// again (a new epoch) and has the same dictionary; so after the peer
// compacts its own.
func TestCompaction(t *testing.T) {
	defer userdict.SetCompaction(5, 1)()
	h, srv := hub(t)
	a := peer(t, srv.URL)
	for i := range 30 {
		learn(t, h, "goda", fmt.Sprintf("はぶ%d", i%7), "ハブ")
		learn(t, a, "goda", fmt.Sprintf("えー%d", i%5), "エー")
	}
	same := func() bool { w := view(h, "goda"); return w != "" && view(a, "goda") == w }
	until(t, "converged", same)
	want := view(h, "goda")
	if ok, err := h.UserStore("goda", false).Compact(true); !ok || err != nil {
		t.Fatal("hub not compacted", err)
	}
	if view(h, "goda") != want {
		t.Fatalf("hub changed:\n%s\nwant\n%s", view(h, "goda"), want)
	}
	learn(t, h, "goda", "あと", "後")
	until(t, "after the hub's compaction", func() bool { return same() && view(a, "goda") != want })
	if ok, err := a.UserStore("goda", false).Compact(true); !ok || err != nil {
		t.Fatal("peer not compacted", err)
	}
	learn(t, a, "goda", "あと", "後")
	until(t, "after the peer's compaction", func() bool { return same() && view(h, "goda") != want })
	t.Log(view(h, "goda"))
}
