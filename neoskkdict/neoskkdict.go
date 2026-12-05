// Package neoskkdict is a dictionary of goda-skk.vim
// (github.com/Shougo/goda-skk.vim) that asks neoskkd: the candidates of the
// dictionaries of neoskkd, ordered by the text before the reading, and
// whether it is sure of the first. Wrapped with engine.Prefer, its first
// candidate comes before the order learned only when it is sure:
//
//	Dictionaries: []engine.Dictionary{
//		engine.Prefer(neoskkdict.New(neoskkdict.Params{})),
//	},
//
// It is an engine.OkuriDictionary and an engine.SureDictionary, and
// completes from the dictionaries of the server too. A server that does not answer in time (Timeout) gives no
// candidates, and one that cannot be reached is tried again every few
// seconds only, so that typing does not wait for it.
package neoskkdict

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/Shougo/goda-skk.vim/engine"
	"github.com/gw31415/neoskkd/internal/jisyo"
	"github.com/gw31415/neoskkd/protocol"
)

// Params are the settings of the dictionary.
type Params struct {
	// Socket of the server (default protocol.DefaultSocket()).
	Socket string
	// Client is the name told to the server, which chooses its user
	// dictionary by it (default "goda").
	Client string
	// Candidates asked for (0: all).
	Candidates int
	// Completions: the entries of a completion asked for (0: the
	// server's default, 100).
	Completions int
	// Timeout bounds a lookup (default 300ms).
	Timeout time.Duration
	// RetryAfter: a server that could not be reached is left alone this
	// long (default 5s).
	RetryAfter time.Duration
}

// Dictionary is neoskkd as a dictionary.
type Dictionary struct {
	p Params

	mu       sync.Mutex
	conn     net.Conn
	r        *bufio.Reader
	nextID   int64
	failedAt time.Time
	reported bool
}

// New returns the dictionary.
func New(p Params) *Dictionary {
	if p.Socket == "" {
		p.Socket = protocol.DefaultSocket()
	}
	if p.Client == "" {
		p.Client = "goda"
	}
	if p.Timeout <= 0 {
		p.Timeout = 300 * time.Millisecond
	}
	if p.RetryAfter <= 0 {
		p.RetryAfter = 5 * time.Second
	}
	return &Dictionary{p: p}
}

// Lookup asks for the candidates of word without the text before it.
func (d *Dictionary) Lookup(ctx context.Context, typ engine.HenkanType, word string) ([]string, error) {
	cs, _, err := d.LookupSure(ctx, typ, word, "", "")
	return cs, err
}

// LookupContext asks for the candidates of word after before.
func (d *Dictionary) LookupContext(ctx context.Context, typ engine.HenkanType, word, before string) ([]string, error) {
	cs, _, err := d.LookupSure(ctx, typ, word, "", before)
	return cs, err
}

// LookupOkuri asks for the candidates (stems) of word ("おおi") with the
// okurigana typed (okuri, "い") after before.
func (d *Dictionary) LookupOkuri(ctx context.Context, word, okuri, before string) ([]string, error) {
	cs, _, err := d.LookupSure(ctx, engine.OkuriAri, word, okuri, before)
	return cs, err
}

// LookupSure asks for the candidates of word, and whether the server is
// sure of the first (engine.Prefer).
func (d *Dictionary) LookupSure(ctx context.Context, typ engine.HenkanType, word, okuri, before string) ([]string, bool, error) {
	if word == "" {
		return nil, false, nil
	}
	req := protocol.Request{Op: protocol.OpLookup, Type: protocol.TypeNasi, Word: word, Before: before, Client: d.p.Client, N: d.p.Candidates}
	if typ == engine.OkuriAri {
		req.Type, req.Okuri = protocol.TypeAri, okuri
	}
	resp, err := d.Ask(ctx, req)
	if err != nil || resp == nil {
		return nil, false, err
	}
	if resp.Error != "" {
		return nil, false, fmt.Errorf("neoskkd: %s", resp.Error)
	}
	out := make([]string, 0, len(resp.Candidates))
	for _, c := range resp.Candidates {
		out = append(out, Format(c))
	}
	return out, resp.Sure, nil
}

// Complete gives the entries without okurigana whose reading starts with
// prefix (and is longer), from the user dictionary and the dictionaries of
// the server.
func (d *Dictionary) Complete(ctx context.Context, prefix string) ([]engine.Entry, error) {
	if prefix == "" {
		return nil, nil
	}
	resp, err := d.Ask(ctx, protocol.Request{Op: protocol.OpComplete, Prefix: prefix, Client: d.p.Client, N: d.p.Completions})
	if err != nil || resp == nil {
		return nil, err
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("neoskkd: %s", resp.Error)
	}
	out := make([]engine.Entry, 0, len(resp.Entries))
	for _, e := range resp.Entries {
		ent := engine.Entry{Word: e.Word}
		for _, c := range e.Candidates {
			ent.Candidates = append(ent.Candidates, Format(c))
		}
		out = append(out, ent)
	}
	return out, nil
}

// Learn tells the server that candidate (as goda writes it, "講演;lecture")
// of word was confirmed: with typ engine.OkuriAri, word is "おおi" and okuri
// the okurigana typed ("い").
func (d *Dictionary) Learn(ctx context.Context, typ engine.HenkanType, word, okuri, candidate string) error {
	return d.userOp(ctx, protocol.OpLearn, typ, word, okuri, candidate)
}

// Register tells the server that the user registered candidate for word.
func (d *Dictionary) Register(ctx context.Context, typ engine.HenkanType, word, okuri, candidate string) error {
	return d.userOp(ctx, protocol.OpRegister, typ, word, okuri, candidate)
}

// Purge removes candidate of word from the user dictionary of the server.
func (d *Dictionary) Purge(ctx context.Context, typ engine.HenkanType, word, candidate string) error {
	return d.userOp(ctx, protocol.OpPurge, typ, word, "", candidate)
}

func (d *Dictionary) userOp(ctx context.Context, op string, typ engine.HenkanType, word, okuri, candidate string) error {
	c := Parse(candidate)
	req := protocol.Request{Op: op, Type: protocol.TypeNasi, Word: word, Client: d.p.Client, Candidate: &c}
	if typ == engine.OkuriAri {
		req.Type, req.Okuri = protocol.TypeAri, okuri
	}
	resp, err := d.Ask(ctx, req)
	if err != nil {
		return err
	}
	if resp == nil {
		return errors.New("neoskkd: no answer")
	}
	if resp.Error != "" {
		return fmt.Errorf("neoskkd: %s", resp.Error)
	}
	return nil
}

// Parse is a candidate as goda writes it ("講演;lecture", "(concat \"a\\057b\")")
// as the protocol has it.
func Parse(s string) protocol.Candidate {
	c := jisyo.ParseCandidate(s, false)
	return protocol.Candidate{Text: c.Word, Annotation: c.Annotation, Kind: string(c.Kind)}
}

// Health asks the server for its state.
func (d *Dictionary) Health(ctx context.Context) (*protocol.Response, error) {
	return d.Ask(ctx, protocol.Request{Op: protocol.OpHealth})
}

// Ask sends req (its ID set here) and gives the response: nil without an
// error when the server is resting after a failure or too slow.
func (d *Dictionary) Ask(ctx context.Context, req protocol.Request) (*protocol.Response, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.failedAt.IsZero() && time.Since(d.failedAt) < d.p.RetryAfter {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, d.p.Timeout)
	defer cancel()
	d.nextID++
	req.ID = d.nextID
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	// A connection kept from before may have been closed by a server
	// started again: then once more on a new one.
	for try := 0; ; try++ {
		reused := d.conn != nil
		if !reused {
			var dl net.Dialer
			c, err := dl.DialContext(ctx, "unix", d.p.Socket)
			if err != nil {
				return nil, d.fail(err)
			}
			d.conn, d.r = c, bufio.NewReader(c)
		}
		resp, err := d.roundTrip(ctx, b, req.ID)
		if err == nil {
			d.failedAt, d.reported = time.Time{}, false
			return resp, nil
		}
		d.conn.Close()
		d.conn, d.r = nil, nil
		var ne net.Error
		if ctx.Err() != nil || (errors.As(err, &ne) && ne.Timeout()) {
			return nil, nil // too slow: nothing this time
		}
		if !reused || try > 0 {
			return nil, d.fail(err)
		}
	}
}

func (d *Dictionary) roundTrip(ctx context.Context, b []byte, id int64) (*protocol.Response, error) {
	deadline, _ := ctx.Deadline()
	d.conn.SetDeadline(deadline)
	if _, err := d.conn.Write(b); err != nil {
		return nil, err
	}
	for {
		line, err := d.r.ReadBytes('\n')
		if err != nil {
			return nil, err
		}
		var resp protocol.Response
		if err := json.Unmarshal(line, &resp); err != nil {
			return nil, err
		}
		if resp.ID == id {
			return &resp, nil
		}
	}
}

// fail rests after err, reported once until the server answers again.
func (d *Dictionary) fail(err error) error {
	d.failedAt = time.Now()
	if d.reported {
		return nil
	}
	d.reported = true
	return fmt.Errorf("neoskkd %s: %w", d.p.Socket, err)
}

// Close closes the connection.
func (d *Dictionary) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.conn != nil {
		err := d.conn.Close()
		d.conn, d.r = nil, nil
		return err
	}
	return nil
}

// Format writes a candidate as SKK-JISYO does, as goda-skk reads it: the
// annotation after ";", and a word or an annotation with "/" or ";" as
// (concat "...").
func Format(c protocol.Candidate) string {
	s := c.Text
	if c.Kind != protocol.KindLisp {
		s = escape(s)
	}
	if c.Annotation != "" {
		s += ";" + escape(c.Annotation)
	}
	return s
}

func escape(s string) string {
	if !strings.ContainsAny(s, "/;") {
		return s
	}
	var b strings.Builder
	b.WriteString(`(concat "`)
	for _, r := range s {
		switch r {
		case '/':
			b.WriteString(`\057`)
		case ';':
			b.WriteString(`\073`)
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(`")`)
	return b.String()
}

var (
	_ engine.OkuriDictionary = (*Dictionary)(nil)
	_ engine.SureDictionary  = (*Dictionary)(nil)
)
