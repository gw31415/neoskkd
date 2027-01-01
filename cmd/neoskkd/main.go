// Command neoskkd is a dictionary server of SKK that orders the candidates
// of a reading by the text before it, with a model of kana-kanji conversion:
// shuntelligence (the default) or zenz (built with the tag "llama"). It
// serves the Extended goda-skk Dictionary Protocol (EGDP, docs/protocol.md) on a
// Unix socket.
//
//	neoskkd --lex kkc_lex_clean.bin --model shuntelligence-open-S9.bin --dict ~/.skk/SKK-JISYO.myhugejisyo.utf8 [--take-user-dict goda=~/.skk/user-jisyo.utf8]
//	neoskkd --backend zenz --model sweet-zenz-v1.2-small-Q8_0.gguf --dict ...
//	neoskkd bench --lex L --model M --dict SKK-JISYO.L [--cases testdata/cases.tsv]
//	neoskkd lookup [--socket S] [--okuri く] [--before 薬が] きk
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/gw31415/neoskkd/internal/jisyo"
	"github.com/gw31415/neoskkd/internal/rank"
	"github.com/gw31415/neoskkd/internal/server"
	"github.com/gw31415/neoskkd/internal/shunti"
	"github.com/gw31415/neoskkd/internal/userdict"
	"github.com/gw31415/neoskkd/internal/usersync"
	"github.com/gw31415/neoskkd/protocol"
)

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

// common are the flags of serve and bench.
type common struct {
	backend, model, refine string
	lex, variants          string
	pre                    string
	dicts                  list
	gpuLayers              int
	threads                int
	topK, k                int
	wRank, margin          float64
	wUser                  float64
	halfLife               int
	scale                  float64
	verbose, llamaV        bool
}

func (c *common) flags(fs *flag.FlagSet) {
	fs.StringVar(&c.backend, "backend", "shunti", "the model: shunti (shuntelligence) or zenz (llama.cpp, built with -tags llama)")
	fs.StringVar(&c.model, "model", "", "the model: shuntelligence-open-*.bin, or the gguf of zenz")
	fs.StringVar(&c.refine, "refine", "", "shunti: rescore close candidates with this zenz GGUF (built with -tags llama)")
	fs.StringVar(&c.lex, "lex", "", "shunti: the dictionary of the engine (kkc_lex_clean.bin; default: beside --model)")
	fs.StringVar(&c.variants, "variants", "", "shunti: the table of variants (kkc_variants_clean.tsv; default: beside --model, if there)")
	fs.IntVar(&c.k, "k", 40, "shunti: paths of the conversion")
	fs.Float64Var(&c.scale, "scale", 1000, "shunti: costs per unit of score")
	fs.Var(&c.dicts, "dict", "a dictionary of SKK-JISYO (repeat for more, in order)")
	fs.IntVar(&c.gpuLayers, "gpu-layers", -1, "layers on the GPU (0: the CPU only)")
	fs.IntVar(&c.threads, "threads", 0, "threads of the CPU (0: llama.cpp's default)")
	fs.IntVar(&c.topK, "top-k", 12, "candidates scored, from the first")
	fs.Float64Var(&c.wRank, "w-rank", 1.0, "weight of the order of the dictionaries")
	fs.Float64Var(&c.wUser, "w-user", 1.6, "weight of the confirmations of the user dictionary")
	fs.IntVar(&c.halfLife, "half-life", 1000, "the bonus of a confirmation halves after this many confirmations of other words")
	fs.Float64Var(&c.margin, "margin", 2.0, "the first is sure when its score exceeds the second's by this")
	fs.StringVar(&c.pre, "pre", "olmo", `the pre-tokenizer of the model ("-" for that of the file)`)
	fs.BoolVar(&c.verbose, "v", false, "log every lookup (with the text before it)")
	fs.BoolVar(&c.llamaV, "llama-log", false, "let llama.cpp log")
}

func (c *common) openDicts() (jisyo.Dicts, error) {
	var ds jisyo.Dicts
	for _, p := range c.dicts {
		t0 := time.Now()
		d, err := jisyo.Open(p, "")
		if err != nil {
			return nil, err
		}
		log.Printf("%s: %d entries in %v", d.Path, d.Len(), time.Since(t0).Round(time.Millisecond))
		ds = append(ds, d)
	}
	return ds, nil
}

// scorer is a model loaded.
type scorer interface {
	rank.Scorer
	Close()
}

// backends load the models by name.
var backends = map[string]func(c *common) (scorer, error){
	"shunti": loadShunti,
}

type models struct {
	scorer
	refine scorer
	name   string
}

func (m *models) Close() {
	if m.refine != nil {
		m.refine.Close()
	}
	m.scorer.Close()
}

func (c *common) loadModel() (*models, error) {
	if c.refine != "" && (c.backend != "shunti" || backends["zenz"] == nil) {
		return nil, fmt.Errorf("--refine needs --backend shunti and a build with -tags llama")
	}
	if c.model == "" {
		return nil, fmt.Errorf("no --model")
	}
	load, ok := backends[c.backend]
	if !ok {
		if c.backend == "zenz" {
			return nil, fmt.Errorf("this neoskkd is built without zenz (go build -tags llama, after make llama)")
		}
		return nil, fmt.Errorf("unknown backend %q", c.backend)
	}
	t0 := time.Now()
	m, err := load(c)
	if err != nil {
		return nil, err
	}
	log.Printf("%s: loaded in %v", filepath.Base(c.model), time.Since(t0).Round(time.Millisecond))
	ms := &models{scorer: m, name: modelName(c.model)}
	if c.refine != "" {
		cfg := *c
		cfg.model = c.refine
		ms.refine, err = backends["zenz"](&cfg)
		if err != nil {
			log.Printf("refinement unavailable, continuing with %s: %v", ms.name, err)
			ms.refine = nil
		} else {
			ms.name += "+" + modelName(c.refine)
		}
	}
	return ms, nil
}

func loadShunti(c *common) (scorer, error) {
	model := jisyo.ExpandHome(c.model)
	dir := filepath.Dir(model)
	lex := jisyo.ExpandHome(c.lex)
	if lex == "" {
		lex = filepath.Join(dir, "kkc_lex_clean.bin")
	}
	variants := jisyo.ExpandHome(c.variants)
	if variants == "" {
		if v := filepath.Join(dir, "kkc_variants_clean.tsv"); fileExists(v) {
			variants = v
		}
	}
	return shunti.Open(shunti.Params{Lex: lex, Model: model, Variants: variants, K: c.k, Scale: c.scale, Threads: c.threads})
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (c *common) rankParams(always bool) rank.Params {
	return rank.Params{TopK: c.topK, WRank: c.wRank, WUser: c.wUser, HalfLife: c.halfLife, Margin: c.margin, Always: always}
}

func modelName(path string) string {
	return strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".gguf"), ".bin")
}

func main() {
	log.SetFlags(0)
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve(args)
	case "bench":
		err = bench(args)
	case "lookup":
		err = lookup(args)
	default:
		err = fmt.Errorf("unknown command %q (serve, bench or lookup)", cmd)
	}
	if err != nil {
		log.Fatalf("neoskkd: %v", err)
	}
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	var c common
	c.flags(fs)
	socket := fs.String("socket", protocol.DefaultSocket(), "the Unix socket")
	var users list
	fs.Var(&users, "take-user-dict", "opt in to take a client's own user dictionary file: what it learns there becomes operations, and the file is emptied, so the client puts nothing learned first (for a client that cannot send learn/purge): CLIENT=PATH (repeat; ':euc-jp' after PATH for EUC-JP)")
	stateDir := fs.String("state", userdict.DefaultStateDir(), "where the operations of the user dictionaries and the name of this device are kept")
	syncListen := fs.String("sync-listen", "", "serve the sync of the user dictionaries over HTTP on this address (a tailnet address, \"100.x.y.z:1179\"); retried until it can listen")
	var syncAllow list
	fs.Var(&syncAllow, "sync-allow", "addresses allowed to sync, as CIDR (repeat; default: those of Tailscale and the loopback)")
	var peers list
	budget := fs.Duration("budget", 400*time.Millisecond, "how long a lookup waits for the model; past it, the candidates come in the order of the dictionaries and the user dictionary (0: wait for it). Clients give up after about 1s (amacSKK)")
	fs.Var(&peers, "sync-peer", "sync the user dictionaries with the neoskkd serving at this URL (\"http://oci:1179\"; repeat for more), as they change")
	fs.Parse(args)

	ds, err := c.openDicts()
	if err != nil {
		return err
	}
	e := &server.Engine{Dicts: ds, User: map[string]*userdict.Store{}, StateDir: *stateDir, Verbose: c.verbose, Params: c.rankParams(false)}
	defer e.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var hub *usersync.Handler
	var hubPeers []*usersync.Peer
	e.Changed = func(client string, own bool) {
		if hub != nil {
			hub.Changed(client)
		}
		if own {
			for _, p := range hubPeers {
				p.Changed(client)
			}
		}
	}
	if *syncListen != "" || len(peers) > 0 {
		dev, err := userdict.DeviceName(filepath.Join(*stateDir, "device"))
		if err != nil {
			return err
		}
		if *syncListen != "" {
			allow := usersync.Tailnet
			if len(syncAllow) > 0 {
				allow = nil
				for _, a := range syncAllow {
					p, err := netip.ParsePrefix(a)
					if err != nil {
						return fmt.Errorf("--sync-allow %s: %w", a, err)
					}
					allow = append(allow, p)
				}
			}
			hub = &usersync.Handler{Stores: e, Device: dev, Allow: allow}
		}
		for _, u := range peers {
			hubPeers = append(hubPeers, &usersync.Peer{URL: u, Stores: e, Device: dev, State: usersync.StateFile(*stateDir, u)})
		}
	}
	for _, u := range users {
		client, path, ok := strings.Cut(u, "=")
		if !ok {
			return fmt.Errorf("--take-user-dict %s: CLIENT=PATH", u)
		}
		enc := ""
		if p, en, ok := strings.Cut(path, ":"); ok && (en == "euc-jp" || en == "utf-8") {
			path, enc = p, en
		}
		name := server.ClientName(client)
		opt := e.UserOptions(name)
		opt.Path, opt.Encoding = path, enc
		st, err := userdict.Open(opt)
		if err != nil {
			return fmt.Errorf("user dictionary %s: %w", path, err)
		}
		go st.Watch(ctx)
		e.User[name] = st
	}
	// The sync, once the user dictionaries taken are open (else it would
	// open their records again).
	if hub != nil {
		go serveSync(ctx, *syncListen, hub)
	}
	for _, p := range hubPeers {
		go p.Run(ctx)
	}
	l, err := server.Listen(*socket)
	if err != nil {
		return err
	}
	defer os.Remove(*socket)
	log.Printf("listening on %s", *socket)

	// The keys sorted for completion, in the background.
	go func() {
		t0 := time.Now()
		for _, d := range ds {
			d.PrepareComplete()
		}
		log.Printf("completion ready in %v", time.Since(t0).Round(time.Millisecond))
	}()
	// The dictionaries answer while the model loads (ready: false).
	go func() {
		m, err := c.loadModel()
		if err != nil {
			log.Printf("model: %v (the order of the dictionaries only)", err)
			return
		}
		p := c.rankParams(false)
		p.Budget = *budget
		p.Refine = m.refine
		p.Phrases = jisyo.IndexPhrases(ds)
		e.SetRanker(rank.New(m, p), m.name)
	}()
	return e.Serve(ctx, l)
}

// serveSync serves the sync on addr until ctx is done, trying again while
// it cannot listen (the tailnet not up yet).
func serveSync(ctx context.Context, addr string, h http.Handler) {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	failed := ""
	for ctx.Err() == nil {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			if err.Error() != failed {
				log.Printf("sync: %v (trying again)", err)
				failed = err.Error()
			}
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
			}
			continue
		}
		log.Printf("sync: serving on %s", addr)
		if err := srv.Serve(l); err != nil && ctx.Err() == nil && err != http.ErrServerClosed {
			log.Printf("sync: %v", err)
		}
		return
	}
}

type benchCase struct {
	left, midashi, right, okuri, want string
}

func readCases(path string) ([]benchCase, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []benchCase
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := sc.Text()
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		fs := strings.Split(l, "\t")
		if len(fs) != 5 {
			return nil, fmt.Errorf("%s: %q: not 5 fields", path, l)
		}
		out = append(out, benchCase{fs[0], fs[1], fs[2], fs[3], fs[4]})
	}
	return out, sc.Err()
}

// bench orders the candidates of the cases (left context, reading, right
// context, okurigana, answer) and counts the right first ones, as
// zenzserv/bench.py did.
func bench(args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	var c common
	c.flags(fs)
	cases := fs.String("cases", "testdata/cases.tsv", "the cases")
	always := fs.Bool("always", false, "score the cases without text before too (as the prototype's bench)")
	repeat := fs.Int("repeat", 1, "rounds (the times are of all)")
	fs.Parse(args)
	cs, err := readCases(*cases)
	if err != nil {
		return err
	}
	ds, err := c.openDicts()
	if err != nil {
		return err
	}
	m, err := c.loadModel()
	if err != nil {
		return err
	}
	defer m.Close()
	p := c.rankParams(*always)
	p.Refine = m.refine
	p.Phrases = jisyo.IndexPhrases(ds)
	r := rank.New(m, p)
	fmt.Printf("== %s (前文のみ)\n", m.name)
	ok, dictOK, n, sure, sureOK := 0, 0, 0, 0, 0
	var times []time.Duration
	for round := range *repeat {
		for _, bc := range cs {
			entry := ds.Lookup(bc.midashi)
			cands := rank.Merge(nil, entry.Ordered(bc.okuri))
			if len(cands) == 0 {
				fmt.Printf("  -- %s: 辞書に無い\n", bc.midashi)
				continue
			}
			q := rank.Query{Before: bc.left, Okuri: bc.okuri}
			q.Reading, q.Consonant = jisyo.SplitMidashi(bc.midashi)
			t0 := time.Now()
			res, err := r.Rank(q, cands)
			if err != nil {
				return err
			}
			times = append(times, time.Since(t0))
			if round > 0 {
				continue
			}
			n++
			first, dictFirst := res.Candidates[0].Word, cands[0].Word
			mark := "✗"
			if first == bc.want {
				ok++
				mark = "✓"
			}
			if dictFirst == bc.want {
				dictOK++
			}
			s := ""
			if res.Sure {
				sure++
				s = " sure"
				if first == bc.want {
					sureOK++
				}
			}
			fmt.Printf("  %s %s[%s%s]%s  → %s%s  (正解 %s、辞書の1位 %s)\n", mark, bc.left, bc.midashi, bc.okuri, bc.right, first, s, bc.want, dictFirst)
		}
	}
	slices.Sort(times)
	fmt.Printf("  正解 %d/%d  (辞書の順のまま %d/%d)  sure %d (うち正解 %d)  時間 中央値 %.1fms 最大 %.1fms\n",
		ok, n, dictOK, n, sure, sureOK, ms(times[len(times)/2]), ms(times[len(times)-1]))
	return nil
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// lookup asks a server, for trying.
func lookup(args []string) error {
	fs := flag.NewFlagSet("lookup", flag.ExitOnError)
	socket := fs.String("socket", protocol.DefaultSocket(), "the Unix socket")
	okuri := fs.String("okuri", "", "the okurigana typed (with a reading with okurigana)")
	before := fs.String("before", "", "the text before the reading")
	health := fs.Bool("health", false, "ask health instead")
	fs.Parse(args)
	req := protocol.Request{ID: 1, Op: protocol.OpLookup, Word: fs.Arg(0), Okuri: *okuri, Before: *before, Type: protocol.TypeNasi}
	if *health {
		req = protocol.Request{ID: 1, Op: protocol.OpHealth}
	} else if r, o := jisyo.SplitMidashi(req.Word); o != "" && r != "" {
		req.Type = protocol.TypeAri
	}
	conn, err := net.Dial("unix", *socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	b, _ := json.Marshal(req)
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return err
	}
	os.Stdout.Write(line)
	return nil
}
