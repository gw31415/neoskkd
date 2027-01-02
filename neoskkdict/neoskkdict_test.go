package neoskkdict

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Shougo/goda-skk.vim/engine"
	"github.com/gw31415/neoskkd/protocol"
)

// recorder keeps the requests a fakeServer was asked, safe to read while
// the server's goroutines still run.
type recorder struct {
	mu  sync.Mutex
	got []protocol.Request
}

func (r *recorder) add(req protocol.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, req)
}

// requests returns a copy of the requests received so far.
func (r *recorder) requests() []protocol.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

// fakeServer answers on a socket with answer, after delay, and records the requests.
func fakeServer(t *testing.T, delay time.Duration, answer func(protocol.Request) protocol.Response) (string, *recorder) {
	t.Helper()
	// Unix socket paths are short, even when TMPDIR is long.
	dir, err := os.MkdirTemp("/tmp", "neoskkd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(dir, "s.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	rec := &recorder{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var req protocol.Request
					json.Unmarshal(sc.Bytes(), &req)
					rec.add(req)
					time.Sleep(delay)
					resp := answer(req)
					resp.ID = req.ID
					b, _ := json.Marshal(resp)
					c.Write(append(b, '\n'))
				}
			}()
		}
	}()
	return path, rec
}

func TestFakeServerSocketIsolation(t *testing.T) {
	var dirs []string
	for range 2 {
		t.Run("server", func(t *testing.T) {
			sock, _ := fakeServer(t, 0, nil)
			dir := filepath.Dir(sock)
			for _, previous := range dirs {
				if dir == previous {
					t.Errorf("socket directory reused: %s", dir)
				}
			}
			dirs = append(dirs, dir)
		})
	}
	for _, dir := range dirs {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("socket directory not removed: %s: %v", dir, err)
		}
	}
}

func TestLookupSure(t *testing.T) {
	sock, got := fakeServer(t, 0, func(req protocol.Request) protocol.Response {
		return protocol.Response{Sure: true, Candidates: []protocol.Candidate{
			{Text: "効", Kind: "word", From: "dict"},
			{Text: "a/b", Annotation: "x;y", Kind: "word", From: "dict"},
			{Text: "(skk-current-date)", Kind: "lisp", From: "dict"},
		}}
	})
	d := New(Params{Socket: sock})
	defer d.Close()
	cs, sure, err := d.LookupSure(context.Background(), engine.OkuriAri, "きk", "く", "薬が")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"効", `(concat "a\057b");(concat "x\073y")`, "(skk-current-date)"}
	if !slices.Equal(cs, want) || !sure {
		t.Errorf("%q %v", cs, sure)
	}
	// The connection is kept.
	d.LookupContext(context.Background(), engine.OkuriNasi, "こうえん", "教授の")
	r := got.requests()
	if len(r) != 2 {
		t.Fatalf("%+v", r)
	}
	if r[0].Type != "ari" || r[0].Word != "きk" || r[0].Okuri != "く" || r[0].Before != "薬が" || r[0].Client != "goda" || r[0].Op != "lookup" {
		t.Errorf("%+v", r[0])
	}
	if r[1].Type != "nasi" || r[1].Okuri != "" || r[1].ID != r[0].ID+1 {
		t.Errorf("%+v", r[1])
	}
}

func TestTimeout(t *testing.T) {
	sock, _ := fakeServer(t, 200*time.Millisecond, func(protocol.Request) protocol.Response {
		return protocol.Response{Candidates: []protocol.Candidate{{Text: "遅"}}}
	})
	d := New(Params{Socket: sock, Timeout: 50 * time.Millisecond})
	defer d.Close()
	cs, sure, err := d.LookupSure(context.Background(), engine.OkuriNasi, "おそ", "", "")
	if cs != nil || sure || err != nil {
		t.Errorf("too slow: %q %v %v", cs, sure, err)
	}
	// The next one is asked again (on a new connection).
	d.p.Timeout = time.Second
	if cs, _, _ := d.LookupSure(context.Background(), engine.OkuriNasi, "おそ", "", ""); !slices.Equal(cs, []string{"遅"}) {
		t.Errorf("after: %q", cs)
	}
}

func TestDown(t *testing.T) {
	d := New(Params{Socket: filepath.Join(t.TempDir(), "none.sock"), RetryAfter: time.Hour})
	_, _, err := d.LookupSure(context.Background(), engine.OkuriNasi, "かんじ", "", "")
	if err == nil {
		t.Error("no error the first time")
	}
	// Then it rests, without errors.
	cs, _, err := d.LookupSure(context.Background(), engine.OkuriNasi, "かんじ", "", "")
	if cs != nil || err != nil {
		t.Errorf("resting: %q %v", cs, err)
	}
}

// A server started again: the connection kept is closed, a new one is made.
func TestRestarted(t *testing.T) {
	sock, _ := fakeServer(t, 0, func(protocol.Request) protocol.Response {
		return protocol.Response{Candidates: []protocol.Candidate{{Text: "再"}}}
	})
	d := New(Params{Socket: sock})
	defer d.Close()
	d.Lookup(context.Background(), engine.OkuriNasi, "さい")
	d.conn.(*net.UnixConn).CloseRead() // as if the server went away
	cs, err := d.Lookup(context.Background(), engine.OkuriNasi, "さい")
	if err != nil || !slices.Equal(cs, []string{"再"}) {
		t.Errorf("%q %v", cs, err)
	}
}

func TestComplete(t *testing.T) {
	sock, got := fakeServer(t, 0, func(req protocol.Request) protocol.Response {
		return protocol.Response{Entries: []protocol.Entry{{Word: "こうえんかい", Candidates: []protocol.Candidate{{Text: "講演会", Annotation: "a;b", Kind: "word"}}}}}
	})
	d := New(Params{Socket: sock})
	defer d.Close()
	es, err := d.Complete(context.Background(), "こうえん")
	if err != nil || len(es) != 1 || es[0].Word != "こうえんかい" || es[0].Candidates[0] != `講演会;(concat "a\073b")` {
		t.Errorf("%+v %v", es, err)
	}
	if r := got.requests()[0]; r.Op != "complete" || r.Prefix != "こうえん" || r.Client != "goda" {
		t.Errorf("%+v", r)
	}
}
