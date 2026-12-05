package neoskkdict_test

// Tests through the engine of goda-skk.vim, as Vim drives it: the keys go
// to its handler "handle", and what it gives back is typed into a line.
// With NEOSKKD_SHUNTI (the folder of the release shuntelligence-open-v1)
// and NEOSKKD_JISYO_L (SKK-JISYO.L), a real neoskkd runs in another
// process.

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Shougo/goda-skk.vim/engine"
	"github.com/Shougo/goda.vim/sdk"
	"github.com/gw31415/neoskkd/neoskkdict"
)

// vim is a line of a buffer in insert mode, the keys going to the plugin.
type vim struct {
	t    *testing.T
	p    *engine.Plugin
	line string
	on   bool
}

func (v *vim) Meta() sdk.Meta { return sdk.Meta{} }
func (v *vim) Call(_ context.Context, fn string, args ...any) (any, error) {
	switch fn {
	case "getbufline":
		return []any{}, nil // no line before
	case "confirm":
		return int64(0), nil
	}
	return nil, nil
}
func (v *vim) Notify(context.Context, string, ...any) error { return nil }
func (v *vim) Eval(context.Context, string) (any, error)    { return nil, nil }
func (v *vim) Cmd(context.Context, string) error            { return nil }

func newVim(t *testing.T, dicts ...engine.Dictionary) *vim {
	p, err := engine.New(engine.Config{
		Dictionaries:   dicts,
		UserDictionary: filepath.Join(t.TempDir(), "user-jisyo"),
	})
	if err != nil {
		t.Fatal(err)
	}
	v := &vim{t: t, p: p}
	v.call("enable")
	return v
}

func (v *vim) call(fn string, keys ...string) engine.Result {
	v.t.Helper()
	if keys == nil {
		keys = []string{}
	}
	st := engine.Status{Mode: "i", PrevInput: v.line, Bufnr: 1, Lnum: 1, Selected: -1}
	r, err := v.p.Handlers()["handle"](context.Background(), v, []any{fn, keys, st, v.on})
	if err != nil {
		v.t.Fatal(err)
	}
	res := r.(engine.Result)
	keysOut := strings.ReplaceAll(res.Keys, "\x07u", "")
	for _, c := range keysOut {
		switch c {
		case '\b':
			_, n := utf8.DecodeLastRuneInString(v.line)
			v.line = v.line[:len(v.line)-n]
		case '\x1b':
		default:
			v.line += string(c)
		}
	}
	if res.Enable {
		v.on = true
	}
	if res.Disable {
		v.on = false
	}
	return res
}

// typ types the keys: a character each, or "<...>".
func (v *vim) typ(keys string) {
	v.t.Helper()
	for keys != "" {
		k := keys[:1]
		if keys[0] == '<' {
			if i := strings.IndexByte(keys, '>'); i > 0 {
				k = keys[:i+1]
			}
		} else {
			_, n := utf8.DecodeRuneInString(keys)
			k = keys[:n]
		}
		keys = keys[len(k):]
		if k == " " {
			k = "<space>"
		}
		v.call("handleKey", k)
	}
}

// memDict is a dictionary in memory, as skkserv would give.
type memDict map[string][]string

func (d memDict) Lookup(_ context.Context, _ engine.HenkanType, word string) ([]string, error) {
	return d[word], nil
}
func (d memDict) Complete(context.Context, string) ([]engine.Entry, error) { return nil, nil }

// skkserv is the order of SKK-JISYO.L, the shared server's.
var skkserv = memDict{
	"こうえん": {"公園", "講演", "公演", "後援", "好演"},
	"きk":   {"聞", "聴", "効", "利", "訊"},
	"かんじ":  {"漢字", "感じ", "幹事"},
}

// startServer runs neoskkd on a socket of its own.
func startServer(t *testing.T) (socket string, stop func()) {
	dir, jisyoL := os.Getenv("NEOSKKD_SHUNTI"), os.Getenv("NEOSKKD_JISYO_L")
	if dir == "" || jisyoL == "" {
		t.Skip("NEOSKKD_SHUNTI or NEOSKKD_JISYO_L is not set")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "neoskkd")
	build := exec.Command("go", "build", "-o", bin, "../cmd/neoskkd")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	socket = filepath.Join(tmp, "neoskkd.sock")
	cmd := exec.Command(bin, "--socket", socket, "--model", filepath.Join(dir, "shuntelligence-open-S9.bin"), "--dict", jisyoL)
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	logs := make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			logs <- sc.Text()
		}
		close(logs)
	}()
	stop = func() {
		cmd.Process.Signal(syscall.SIGTERM)
		cmd.Wait()
	}
	t.Cleanup(stop)
	// Wait until the model is loaded.
	d := neoskkdict.New(neoskkdict.Params{Socket: socket, RetryAfter: time.Millisecond})
	defer d.Close()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if r, _ := d.Health(context.Background()); r != nil && r.Ready != nil && *r.Ready {
			return socket, stop
		}
	}
	for l := range logs {
		t.Log(l)
	}
	t.Fatal("neoskkd is not ready")
	return
}

func TestEngine(t *testing.T) {
	socket, stop := startServer(t)
	nd := neoskkdict.New(neoskkdict.Params{Socket: socket})
	dicts := []engine.Dictionary{engine.Prefer(nd), skkserv}
	for _, tc := range []struct{ before, keys, want string }{
		{"教授の", "Kouenn <c-j>", "教授の講演"},
		{"薬が", "KiKu<c-j>", "薬が効く"},
		{"またとない", "Kikai <c-j>", "またとない機会"},
		// Without the text before: the order of the dictionaries.
		{"", "Kouenn <c-j>", "公園"},
	} {
		v := newVim(t, dicts...)
		v.line = tc.before
		v.typ(tc.keys)
		if v.line != tc.want {
			t.Errorf("%s|%s: %q, want %q", tc.before, tc.keys, v.line, tc.want)
		}
	}

	// neoskkd stopped: skkserv goes on converting.
	stop()
	v := newVim(t, dicts...)
	v.line = "教授の"
	start := time.Now()
	v.typ("Kouenn <c-j>")
	if v.line != "教授の公園" {
		t.Errorf("stopped: %q", v.line)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("stopped: took %v", d)
	}
}

// The candidate the user dictionary learned stays first, even when
// neoskkd is sure of another: goda-skk.vim v0.23.0 does not let Prefer take
// its place (lookupQuery.learnedFirst: a homophone chosen by the text was
// wrong where it did).
func TestEngineLearned(t *testing.T) {
	socket, _ := startServer(t)
	nd := neoskkdict.New(neoskkdict.Params{Socket: socket})
	v := newVim(t, engine.Prefer(nd), skkserv)
	// 公演 learned (the third, chosen with two spaces).
	v.typ("Kouenn   <c-j>")
	if !strings.HasSuffix(v.line, "公演") {
		t.Fatalf("learning: %q", v.line)
	}
	// After "教授の", neoskkd is sure of 講演; 公演 learned stays first.
	v.line = "教授の"
	v.typ("Kouenn <c-j>")
	if v.line != "教授の公演" {
		t.Errorf("learned: %q", v.line)
	}
	// A reading not learned: 講演.
	v = newVim(t, engine.Prefer(nd), skkserv)
	v.line = "教授の"
	v.typ("Kouenn <c-j>")
	if v.line != "教授の講演" {
		t.Errorf("not learned: %q", v.line)
	}
}
