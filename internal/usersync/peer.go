package usersync

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gw31415/neoskkd/internal/userdict"
)

// Peer keeps this device's user dictionaries in sync with a hub: it sends
// its operations as it records them, and takes the hub's as they come.
type Peer struct {
	// URL of the hub ("http://oci:1179").
	URL    string
	Stores Stores
	// Device is this device's name: its operations are not sent back.
	Device string
	// State is the file of the cursors.
	State string
	HTTP  *http.Client

	mu      sync.Mutex
	dirty   map[string]bool
	ring    chan struct{}
	cursors map[string]*cursors
	lastErr string
}

// cursors of a client: how far it sent this device's record, and how far
// it took the hub's.
type cursors struct {
	// Remote is the hub's device name: another (its state made again)
	// starts both over.
	Remote string `json:"remote,omitempty"`
	// Sent: this device's record, up to where its own operations were
	// sent. All: send those of every device, to a hub made again.
	Sent    userdict.Cursor `json:"sent"`
	All     bool            `json:"all,omitempty"`
	Fetched userdict.Cursor `json:"fetched"`
}

// Changed tells the peer that this device recorded operations of client.
func (p *Peer) Changed(client string) {
	p.init()
	p.mu.Lock()
	p.dirty[client] = true
	p.mu.Unlock()
	select {
	case p.ring <- struct{}{}:
	default:
	}
}

func (p *Peer) init() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ring == nil {
		p.ring = make(chan struct{}, 1)
		p.dirty = map[string]bool{}
	}
}

func (p *Peer) takeDirty() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for c := range p.dirty {
		out = append(out, c)
	}
	clear(p.dirty)
	return out
}

// Run keeps a stream with the hub until ctx is done, connecting again
// after a pause when it breaks.
func (p *Peer) Run(ctx context.Context) {
	p.init()
	p.load()
	p.lastErr = "not yet"
	wait := time.Second
	for ctx.Err() == nil {
		t0 := time.Now()
		err := p.session(ctx, nil)
		if ctx.Err() != nil {
			return
		}
		p.report(err)
		if time.Since(t0) > time.Minute {
			wait = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		case <-p.ring:
			// Something to send: try now (it is sent at the hello).
		}
		wait = min(wait*2, time.Minute)
	}
}

// report logs an error once, and the recovery.
func (p *Peer) report(err error) {
	msg := "ok"
	if err != nil {
		msg = err.Error()
	}
	if msg == p.lastErr {
		return
	}
	if err != nil {
		log.Printf("sync %s: %v", p.URL, err)
	} else {
		log.Printf("sync %s: connected", p.URL)
	}
	p.lastErr = msg
}

// event is one of the stream.
type event struct {
	name string
	data []byte
}

// idle is how long a stream may say nothing (the hub beats more often).
const idle = 3 * heartbeat

// wakeCheck is how often a session looks whether the computer slept.
const wakeCheck = 5 * time.Second

// session streams until it breaks. ready, if set, is closed when the
// peer caught up (for tests).
func (p *Peer) session(ctx context.Context, ready chan<- struct{}) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	q := url.Values{}
	for c, cur := range p.cursors {
		// This device's record made again (removed): take everything
		// again, and send what it has from its start.
		epoch := ""
		if st := p.Stores.UserStore(c, false); st != nil {
			epoch = st.Epoch()
		}
		if cur.Sent.Epoch != epoch {
			*cur = cursors{Remote: cur.Remote}
			p.save()
		}
		if cur.Fetched.Epoch != "" {
			q.Set("cursor."+c, FormatCursor(cur.Fetched))
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base()+"/v1/stream?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := (&http.Client{Transport: p.client().Transport}).Do(req) // no timeout: it streams
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("stream: %s: %s", resp.Status, bytes.TrimSpace(b))
	}

	events := make(chan event)
	readErr := make(chan error, 1)
	alive := make(chan struct{}, 1)
	go func() { readErr <- readEvents(resp.Body, events, alive) }()
	timer := time.NewTimer(idle)
	defer timer.Stop()
	// The computer slept (the wall clock jumped ahead of the monotonic
	// one): the connection is likely dead, though it does not know yet.
	tick := time.NewTicker(wakeCheck)
	defer tick.Stop()
	last := time.Now()

	var remote string
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return fmt.Errorf("stream: %w", err)
		case <-timer.C:
			return errors.New("stream: the hub says nothing")
		case now := <-tick.C:
			if now.Round(0).Sub(last.Round(0))-now.Sub(last) > wakeCheck {
				return errors.New("stream: woke from sleep")
			}
			last = now
		case <-alive:
			timer.Reset(idle)
		case ev := <-events:
			timer.Reset(idle)
			switch ev.name {
			case "hello":
				var h Hello
				if err := json.Unmarshal(ev.data, &h); err != nil {
					return err
				}
				remote = h.Device
				clients := slices.Clone(p.Stores.Clients())
				for _, c := range h.Clients {
					if !slices.Contains(clients, c) {
						clients = append(clients, c)
					}
				}
				for _, c := range clients {
					if err := p.send(ctx, c, remote); err != nil {
						return err
					}
				}
				p.report(nil)
				if ready != nil {
					close(ready)
					ready = nil
				}
			case "ops":
				var oe OpsEvent
				if err := json.Unmarshal(ev.data, &oe); err != nil {
					return err
				}
				cur := p.cursor(oe.Client, remote)
				if len(oe.Ops) > 0 {
					st := p.Stores.UserStore(oe.Client, true)
					if st == nil {
						return fmt.Errorf("%s: cannot open the user dictionary", oe.Client)
					}
					if err := st.Apply(oe.Ops); err != nil {
						return err
					}
				}
				cur.Fetched = oe.Next
				p.save()
				// Mark them sent: they are not this device's (and keep the
				// record's epoch in the cursor).
				if err := p.send(ctx, oe.Client, remote); err != nil {
					return err
				}
			}
		case <-p.ring:
			if remote == "" {
				continue // sent at the hello
			}
			for _, c := range p.takeDirty() {
				if err := p.send(ctx, c, remote); err != nil {
					p.Changed(c) // again after connecting
					return err
				}
			}
		}
	}
}

// readEvents reads server-sent events until the stream ends. A comment
// (the heartbeat) rings alive.
func readEvents(r io.Reader, out chan<- event, alive chan<- struct{}) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, maxBody)
	var ev event
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if ev.name != "" || ev.data != nil {
				out <- ev
			}
			ev = event{}
		case strings.HasPrefix(line, ":"):
			select {
			case alive <- struct{}{}:
			default:
			}
		case strings.HasPrefix(line, "event:"):
			ev.name = strings.TrimSpace(line[len("event:"):])
		case strings.HasPrefix(line, "data:"):
			if ev.data != nil {
				ev.data = append(ev.data, '\n')
			}
			ev.data = append(ev.data, strings.TrimPrefix(line[len("data:"):], " ")...)
		}
	}
	return sc.Err()
}

// cursor is that of client, started over if the hub is another.
func (p *Peer) cursor(client, remote string) *cursors {
	cur := p.cursors[client]
	if cur == nil {
		cur = &cursors{Remote: remote, All: true}
		p.cursors[client] = cur
	}
	if cur.Remote != remote {
		// Another hub (or the first): it may lack any operation here.
		*cur = cursors{Remote: remote, All: true}
		p.save()
	}
	return cur
}

// send posts the operations of client's record after its cursor.
func (p *Peer) send(ctx context.Context, client, remote string) error {
	st := p.Stores.UserStore(client, false)
	if st == nil {
		return nil
	}
	cur := p.cursor(client, remote)
	// This device's operations (its compactions stay here: the hub has
	// all they fold).
	keep := func(op userdict.Op) bool {
		return op.Dev == p.Device && (op.Kind == userdict.Confirm || op.Kind == userdict.Delete)
	}
	if cur.All {
		keep = func(op userdict.Op) bool { return op.Dev != remote }
	}
	for {
		b, err := st.OpsAfter(cur.Sent, batch, keep)
		if err != nil {
			return err
		}
		if len(b.Ops) > 0 {
			if err := p.post(ctx, client, b.Ops); err != nil {
				return err
			}
		}
		if b.Next != cur.Sent {
			cur.Sent = b.Next
			p.save()
		}
		if !b.More {
			if cur.All {
				cur.All = false
				p.save()
			}
			return nil
		}
	}
}

func (p *Peer) base() string { return strings.TrimSuffix(p.URL, "/") }

func (p *Peer) client() *http.Client {
	if p.HTTP == nil {
		p.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	return p.HTTP
}

func (p *Peer) post(ctx context.Context, client string, ops []userdict.Op) error {
	body, err := json.Marshal(PushRequest{Ops: ops})
	if err != nil {
		return err
	}
	u := p.base() + "/v1/ops?" + url.Values{"client": {client}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("send %s: %s: %s", client, resp.Status, bytes.TrimSpace(b))
	}
	return nil
}

func (p *Peer) load() {
	p.cursors = map[string]*cursors{}
	if b, err := os.ReadFile(p.State); err == nil {
		json.Unmarshal(b, &p.cursors)
	}
}

func (p *Peer) save() {
	if p.State == "" {
		return
	}
	b, _ := json.MarshalIndent(p.cursors, "", "  ")
	tmp := p.State + ".tmp"
	err := os.MkdirAll(filepath.Dir(p.State), 0o700)
	if err == nil {
		err = os.WriteFile(tmp, b, 0o600)
	}
	if err == nil {
		err = os.Rename(tmp, p.State)
	}
	if err != nil {
		log.Printf("sync %s: %v", p.URL, err)
	}
}

// StateFile is the file of the cursors of the hub at url in dir.
func StateFile(dir, hubURL string) string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, strings.TrimPrefix(strings.TrimPrefix(hubURL, "http://"), "https://"))
	return filepath.Join(dir, "sync-"+name+".json")
}
