// Package server answers the protocol (package protocol) on a Unix socket:
// it looks a reading up in the dictionaries and orders its candidates
// (package rank).
package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gw31415/neoskkd/internal/jisyo"
	"github.com/gw31415/neoskkd/internal/rank"
	"github.com/gw31415/neoskkd/internal/userdict"
	"github.com/gw31415/neoskkd/protocol"
)

// Engine looks readings up and orders their candidates.
type Engine struct {
	Dicts jisyo.Dicts
	// User is the user dictionary by client (default: "default"): those
	// opened (taking a file), the others opened in StateDir when a client
	// first learns.
	User map[string]*userdict.Store
	// StateDir keeps the operations of the user dictionaries
	// (userdict-<client>.jsonl) and the name of this device ("device").
	StateDir string
	// Changed, if set, is called when the user dictionary of client
	// records operations: own, of this device (for the sync).
	Changed func(client string, own bool)
	userMu  sync.Mutex
	// Verbose logs every lookup (with the text before it).
	Verbose bool
	// Params order the candidates by their priors until the model is
	// loaded.
	Params rank.Params

	ranker    atomic.Pointer[rank.Ranker]
	modelName atomic.Value // string
}

// SetRanker makes the engine ready, ordering with r.
func (e *Engine) SetRanker(r *rank.Ranker, modelName string) {
	e.modelName.Store(modelName)
	e.ranker.Store(r)
}

// Ready reports whether the model is loaded.
func (e *Engine) Ready() bool { return e.ranker.Load() != nil }

// order is the ranker of the model, or that of the priors.
func (e *Engine) order() *rank.Ranker {
	if r := e.ranker.Load(); r != nil {
		return r
	}
	return rank.New(nil, e.Params)
}

// learned is the candidates of the user dictionary for midashi: with okuri,
// the confirmations of those confirmed with it.
func (e *Engine) learned(client, midashi, okuri string, noUser bool) []userdict.Learned {
	if noUser {
		return nil
	}
	u, ok := e.user(client, false).Lookup(midashi)
	if !ok {
		return nil
	}
	out := slices.Clone(u.Candidates)
	for _, b := range u.Blocks[okuri] {
		for i := range out {
			if out[i].Word == b.Word {
				out[i].Count, out[i].Last, out[i].Since = b.Count, b.Last, b.Since
			}
		}
	}
	return out
}

// ClientName is the name of the user dictionary of client: "default" for
// "", for a name not of [A-Za-z0-9_-].
func ClientName(client string) string {
	if client == "" || strings.ContainsFunc(client, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	}) {
		return "default"
	}
	return client
}

// UserOptions are those of the user dictionary of client name.
func (e *Engine) UserOptions(name string) userdict.Options {
	return userdict.Options{
		Log:        filepath.Join(e.StateDir, "userdict-"+name+".jsonl"),
		DeviceFile: filepath.Join(e.StateDir, "device"),
		Changed: func(own bool) {
			if e.Changed != nil {
				e.Changed(name, own)
			}
		},
	}
}

// UserStore is the user dictionary of client; with create, opened (made)
// if it is not. nil when it cannot be.
func (e *Engine) UserStore(client string, create bool) *userdict.Store {
	return e.user(client, create)
}

// Clients are the names of the user dictionaries: those open, and those
// recorded in StateDir.
func (e *Engine) Clients() []string {
	e.userMu.Lock()
	names := map[string]bool{}
	for n := range e.User {
		names[n] = true
	}
	e.userMu.Unlock()
	if e.StateDir != "" {
		m, _ := filepath.Glob(filepath.Join(e.StateDir, "userdict-*.jsonl"))
		for _, p := range m {
			n := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "userdict-"), ".jsonl")
			if ClientName(n) == n {
				names[n] = true
			}
		}
	}
	out := make([]string, 0, len(names))
	for n := range names {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// user is the user dictionary of client; with create, opened if it is not
// (nil when it is not and create is false, or it cannot be opened).
func (e *Engine) user(client string, create bool) *userdict.Store {
	name := ClientName(client)
	e.userMu.Lock()
	defer e.userMu.Unlock()
	if u, ok := e.User[name]; ok {
		return u
	}
	if e.StateDir == "" {
		return nil
	}
	opt := e.UserOptions(name)
	if _, err := os.Stat(opt.Log); err != nil && !create {
		return nil
	}
	u, err := userdict.Open(opt)
	if err != nil {
		log.Printf("user dictionary %s: %v", name, err)
		return nil
	}
	if e.User == nil {
		e.User = map[string]*userdict.Store{}
	}
	e.User[name] = u
	return u
}

// Close closes the user dictionaries.
func (e *Engine) Close() {
	e.userMu.Lock()
	defer e.userMu.Unlock()
	for _, u := range e.User {
		u.Close()
	}
}

// learn records a confirmation (learn, register) or deletes (purge) a
// candidate in the client's user dictionary.
func (e *Engine) learn(req protocol.Request) protocol.Response {
	resp := protocol.Response{ID: req.ID}
	ari := false
	switch req.Type {
	case protocol.TypeNasi, "":
	case protocol.TypeAri:
		if _, c := jisyo.SplitMidashi(req.Word); c == "" {
			resp.Error = fmt.Sprintf("%q: no consonant of okurigana", req.Word)
			return resp
		}
		ari = true
	default:
		resp.Error = fmt.Sprintf("unknown type %q", req.Type)
		return resp
	}
	if req.Word == "" || req.Candidate == nil || req.Candidate.Text == "" {
		resp.Error = "word and candidate.text are needed"
		return resp
	}
	u := e.user(req.Client, true)
	if u == nil {
		resp.Error = "no user dictionary"
		return resp
	}
	var err error
	if req.Op == protocol.OpPurge {
		_, err = u.Purge(ari, req.Word, req.Candidate.Text)
	} else {
		c := jisyo.Candidate{Word: req.Candidate.Text, Annotation: req.Candidate.Annotation, Kind: jisyo.Kind(req.Candidate.Kind)}
		if c.Kind == "" {
			c.Kind = jisyo.Word
		}
		err = u.Learn(ari, req.Word, req.Okuri, jisyo.Format(c))
	}
	if err != nil {
		resp.Error = err.Error()
	}
	return resp
}

// userList gives the readings of the user dictionary that start with the
// prefix, by reading, their candidates the latest confirmed first.
func (e *Engine) userList(req protocol.Request) protocol.Response {
	resp := protocol.Response{ID: req.ID}
	u := e.user(req.Client, false)
	for _, k := range u.List(req.Prefix) {
		ue, ok := u.Lookup(k)
		if !ok {
			continue
		}
		typ := protocol.TypeNasi
		if _, c := jisyo.SplitMidashi(k); c != "" {
			typ = protocol.TypeAri
		}
		ent := protocol.Entry{Type: typ, Word: k}
		for _, c := range ue.Candidates {
			ent.Candidates = append(ent.Candidates, protocol.Candidate{Text: c.Word, Annotation: c.Annotation, Kind: string(c.Kind), From: protocol.FromUser, Count: c.Count})
		}
		resp.Entries = append(resp.Entries, ent)
		if req.N > 0 && len(resp.Entries) >= req.N {
			break
		}
	}
	return resp
}

// reverse gives the readings of the user dictionary that have the
// candidate's text, the latest confirmed first, each with that candidate.
func (e *Engine) reverse(req protocol.Request) protocol.Response {
	resp := protocol.Response{ID: req.ID}
	if req.Candidate == nil || req.Candidate.Text == "" {
		resp.Error = "candidate.text is needed"
		return resp
	}
	u := e.user(req.Client, false)
	type found struct {
		ent  protocol.Entry
		last time.Time
	}
	var fs []found
	for _, k := range u.List("") {
		ue, ok := u.Lookup(k)
		if !ok {
			continue
		}
		for _, c := range ue.Candidates {
			if c.Word != req.Candidate.Text {
				continue
			}
			typ := protocol.TypeNasi
			if _, cons := jisyo.SplitMidashi(k); cons != "" {
				typ = protocol.TypeAri
			}
			fs = append(fs, found{protocol.Entry{Type: typ, Word: k, Candidates: []protocol.Candidate{
				{Text: c.Word, Annotation: c.Annotation, Kind: string(c.Kind), From: protocol.FromUser, Count: c.Count},
			}}, c.Last})
			break
		}
	}
	slices.SortStableFunc(fs, func(a, b found) int { return b.last.Compare(a.last) })
	for _, f := range fs {
		resp.Entries = append(resp.Entries, f.ent)
		if req.N > 0 && len(resp.Entries) >= req.N {
			break
		}
	}
	return resp
}

// Handle answers a request.
func (e *Engine) Handle(req protocol.Request) protocol.Response {
	switch req.Op {
	case protocol.OpLookup:
		return e.lookup(req)
	case protocol.OpHealth:
		return e.health(req)
	case protocol.OpComplete:
		return e.complete(req)
	case protocol.OpUserOps, protocol.OpUserApply:
		return e.userOps(req)
	case protocol.OpLearn, protocol.OpRegister, protocol.OpPurge:
		return e.learn(req)
	case protocol.OpUserList:
		return e.userList(req)
	case protocol.OpReverse:
		return e.reverse(req)
	}
	return protocol.Response{ID: req.ID, Error: fmt.Sprintf("unknown op %q", req.Op)}
}

// Features of this server.
var Features = []string{
	protocol.FeatureLookup, protocol.FeatureOkuri, protocol.FeatureAnnotation,
	protocol.FeatureClient, protocol.FeatureComplete,
	protocol.FeatureUserOps, protocol.FeatureLearn, protocol.FeatureUserList,
	protocol.FeatureNoUser, protocol.FeatureReverse,
}

// maxComplete bounds the entries of a completion without n.
const maxComplete = 100

// complete gives the entries without okurigana whose reading starts with
// the prefix and is longer: those of the user dictionary, then those of the
// dictionaries, by reading; the candidates in the order of lookup, not
// scored.
func (e *Engine) complete(req protocol.Request) protocol.Response {
	t0 := time.Now()
	resp := protocol.Response{ID: req.ID}
	if req.Prefix == "" {
		return resp
	}
	limit := req.N
	if limit <= 0 {
		limit = maxComplete
	}
	var u *userdict.Store
	if !req.NoUser {
		u = e.user(req.Client, false)
	}
	keys := append(u.Complete(req.Prefix), e.Dicts.Complete(req.Prefix, limit)...)
	slices.Sort(keys)
	keys = slices.Compact(keys)
	if len(keys) > limit {
		keys = keys[:limit]
	}
	r := rank.New(nil, e.Params)
	for _, k := range keys {
		ent := protocol.Entry{Word: k}
		res, _ := r.Rank(rank.Query{Reading: k}, rank.Merge(e.learned(req.Client, k, "", req.NoUser), e.Dicts.Lookup(k).Candidates))
		for _, c := range res.Candidates {
			ent.Candidates = append(ent.Candidates, protocol.Candidate{Text: c.Word, Annotation: c.Annotation, Kind: string(c.Kind), From: string(c.From)})
		}
		if len(ent.Candidates) > 0 {
			resp.Entries = append(resp.Entries, ent)
		}
	}
	resp.Ms = round(float64(time.Since(t0).Microseconds()) / 1000)
	return resp
}

// userOps gives or merges the operations of the client's user dictionary.
func (e *Engine) userOps(req protocol.Request) protocol.Response {
	resp := protocol.Response{ID: req.ID}
	u := e.user(req.Client, req.Op == protocol.OpUserApply)
	if u == nil {
		resp.Error = "no user dictionary"
		return resp
	}
	resp.Device = u.Device()
	if req.Op == protocol.OpUserApply {
		var ops []userdict.Op
		if err := json.Unmarshal(req.Ops, &ops); err != nil {
			resp.Error = err.Error()
		} else if err := u.Apply(ops); err != nil {
			resp.Error = err.Error()
		}
		return resp
	}
	ops, err := u.Ops(req.Since)
	if err != nil {
		resp.Error = err.Error()
		return resp
	}
	if ops == nil {
		ops = []userdict.Op{}
	}
	resp.Ops, _ = json.Marshal(ops)
	return resp
}

func (e *Engine) health(req protocol.Request) protocol.Response {
	ready := e.Ready()
	r := protocol.Response{ID: req.ID, Ready: &ready, Version: protocol.Version, Features: Features}
	if s, ok := e.modelName.Load().(string); ok {
		r.Model = s
	}
	for _, d := range e.Dicts {
		r.Dicts = append(r.Dicts, d.Path)
	}
	return r
}

func (e *Engine) lookup(req protocol.Request) protocol.Response {
	t0 := time.Now()
	resp := protocol.Response{ID: req.ID}
	q := rank.Query{Okuri: req.Okuri, Before: req.Before}
	switch req.Type {
	case protocol.TypeNasi, "":
		q.Reading = req.Word
	case protocol.TypeAri:
		q.Reading, q.Consonant = jisyo.SplitMidashi(req.Word)
		if q.Consonant == "" {
			resp.Error = fmt.Sprintf("%q: no consonant of okurigana", req.Word)
			return resp
		}
	default:
		resp.Error = fmt.Sprintf("unknown type %q", req.Type)
		return resp
	}
	if req.Word == "" {
		return resp
	}
	dict := e.Dicts.Lookup(req.Word).Ordered(req.Okuri)
	cands := rank.Merge(e.learned(req.Client, req.Word, req.Okuri, req.NoUser), dict)
	res, err := e.order().Rank(q, cands)
	if err != nil {
		log.Printf("%s: %v (the priors only)", req.Word, err)
	}
	if res.Late {
		log.Printf("the model took longer than %v (the priors only)", e.order().Budget())
	}
	n := len(res.Candidates)
	if req.N > 0 {
		n = min(n, req.N)
	}
	for _, c := range res.Candidates[:n] {
		pc := protocol.Candidate{Text: c.Word, Annotation: c.Annotation, Kind: string(c.Kind), From: string(c.From)}
		if c.HasScore {
			s := round(c.Score)
			pc.Score = &s
		}
		resp.Candidates = append(resp.Candidates, pc)
	}
	resp.Sure = res.Sure
	resp.Ms = round(float64(time.Since(t0).Microseconds()) / 1000)
	if e.Verbose {
		log.Printf("%s%s [%s] %s → %s sure=%v %.1fms (model %.1fms)", req.Word, req.Okuri,
			lastRunes(res.Sentence, 20), words(cands, 5), words2(res.Candidates, 5), res.Sure, resp.Ms,
			float64(res.Model.Microseconds())/1000)
	}
	return resp
}

func round(f float64) float64 {
	return float64(int64(f*1000+copysign(0.5, f))) / 1000
}

func copysign(a, b float64) float64 {
	if b < 0 {
		return -a
	}
	return a
}

func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

func words(cs []rank.Source, n int) string {
	s := ""
	for i, c := range cs[:min(n, len(cs))] {
		if i > 0 {
			s += "/"
		}
		s += c.Word
	}
	return s
}

func words2(cs []rank.Ranked, n int) string {
	ss := make([]rank.Source, len(cs))
	for i, c := range cs {
		ss[i] = c.Source
	}
	return words(ss, n)
}

// Listen opens the Unix socket at path (its directory made, a stale socket
// removed), readable by the user only.
func Listen(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if c, err := net.Dial("unix", path); err == nil {
		c.Close()
		return nil, fmt.Errorf("%s: another server is listening", path)
	}
	os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// maxLine bounds a request.
const maxLine = 1 << 20

// Serve answers the connections of l until ctx is done.
func (e *Engine) Serve(ctx context.Context, l net.Listener) error {
	var wg sync.WaitGroup
	go func() {
		<-ctx.Done()
		l.Close()
	}()
	for {
		c, err := l.Accept()
		if err != nil {
			wg.Wait()
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.serveConn(ctx, c)
		}()
	}
}

// serveConn answers the requests of a connection in order.
func (e *Engine) serveConn(ctx context.Context, c net.Conn) {
	defer c.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			c.Close()
		case <-done:
		}
	}()
	r := bufio.NewReaderSize(c, 64<<10)
	w := bufio.NewWriter(c)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for {
		line, err := readLine(r)
		if err != nil {
			if !errors.Is(err, io.EOF) && ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
				log.Printf("connection: %v", err)
			}
			return
		}
		if len(line) == 0 {
			continue
		}
		var req protocol.Request
		var resp protocol.Response
		if err := json.Unmarshal(line, &req); err != nil {
			resp = protocol.Response{Error: "bad request: " + err.Error()}
		} else {
			resp = e.Handle(req)
		}
		if err := enc.Encode(resp); err != nil {
			return
		}
		if err := w.Flush(); err != nil {
			return
		}
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		buf = append(buf, chunk...)
		if len(buf) > maxLine {
			return nil, errors.New("request too long")
		}
		if !isPrefix {
			return buf, nil
		}
	}
}
