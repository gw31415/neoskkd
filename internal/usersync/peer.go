package usersync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gw31415/neoskkd/internal/userdict"
)

// Peer sends this device's operations to a neoskkd serving the sync, and
// takes the operations it has.
type Peer struct {
	// URL of the peer ("http://oci:1179").
	URL    string
	Stores Stores
	// Device is this device's name: its operations are not fetched back.
	Device string
	// State is the file of the cursors.
	State string
	// Every is the time between two syncs; Kick syncs sooner.
	Every time.Duration
	Kick  <-chan struct{}
	HTTP  *http.Client

	cursors map[string]*cursors
	lastErr string
}

// cursors of a client: how far it sent this device's record, and how far
// it fetched the peer's.
type cursors struct {
	// Remote is the peer's device name: another (its state made again)
	// starts both over.
	Remote  string          `json:"remote,omitempty"`
	Sent    userdict.Cursor `json:"sent"`
	Fetched userdict.Cursor `json:"fetched"`
}

// batch is the most operations a request carries.
const batch = 2000

// Run syncs at once, then every p.Every and soon after a kick, until ctx
// is done.
func (p *Peer) Run(ctx context.Context) {
	p.load()
	p.lastErr = "not yet" // log the first result
	t := time.NewTicker(p.Every)
	defer t.Stop()
	for {
		p.report(p.Sync(ctx))
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-p.Kick:
			// Gather what is confirmed in a row.
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

// report logs an error once, and the recovery.
func (p *Peer) report(err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if msg == p.lastErr {
		return
	}
	if err != nil {
		log.Printf("sync %s: %v", p.URL, err)
	} else {
		log.Printf("sync %s: ok", p.URL)
	}
	p.lastErr = msg
}

// Sync sends and fetches the operations of every client, here or there.
func (p *Peer) Sync(ctx context.Context) error {
	if p.cursors == nil {
		p.load()
	}
	var cr ClientsReply
	if err := p.do(ctx, http.MethodGet, "/v1/clients", nil, nil, &cr); err != nil {
		return err
	}
	clients := slices.Clone(p.Stores.Clients())
	for _, c := range cr.Clients {
		if !slices.Contains(clients, c) {
			clients = append(clients, c)
		}
	}
	slices.Sort(clients)
	for _, c := range clients {
		if err := p.syncClient(ctx, c, cr.Device); err != nil {
			return fmt.Errorf("%s: %w", c, err)
		}
	}
	return nil
}

func (p *Peer) syncClient(ctx context.Context, client, remote string) error {
	cur := p.cursors[client]
	if cur == nil {
		cur = &cursors{}
		p.cursors[client] = cur
	}
	if cur.Remote != remote {
		*cur = cursors{Remote: remote}
		p.save()
	}
	q := url.Values{"client": {client}}
	// Send.
	if st := p.Stores.UserStore(client, false); st != nil {
		for {
			b, err := st.OpsAfter(cur.Sent, batch, remote)
			if err != nil {
				return err
			}
			if len(b.Ops) > 0 {
				if err := p.do(ctx, http.MethodPost, "/v1/ops", q, PushRequest{Ops: b.Ops}, &PushReply{}); err != nil {
					return err
				}
			}
			if b.Next != cur.Sent {
				cur.Sent = b.Next
				p.save()
			}
			if !b.More {
				break
			}
		}
	}
	// Fetch.
	for {
		fq := url.Values{"client": {client}, "off": {strconv.FormatInt(cur.Fetched.Off, 10)},
			"epoch": {cur.Fetched.Epoch}, "skip": {p.Device}, "limit": {strconv.Itoa(batch)}}
		var r OpsReply
		if err := p.do(ctx, http.MethodGet, "/v1/ops", fq, nil, &r); err != nil {
			return err
		}
		if len(r.Ops) > 0 {
			st := p.Stores.UserStore(client, true)
			if st == nil {
				return fmt.Errorf("cannot open the user dictionary")
			}
			if err := st.Apply(r.Ops); err != nil {
				return err
			}
		}
		if r.Next != cur.Fetched {
			cur.Fetched = r.Next
			p.save()
		}
		if !r.More {
			return nil
		}
	}
}

func (p *Peer) do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	u := strings.TrimSuffix(p.URL, "/") + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.HTTP == nil {
		p.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := p.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, bytes.TrimSpace(b))
	}
	return json.NewDecoder(resp.Body).Decode(out)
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
	if err := os.MkdirAll(filepath.Dir(p.State), 0o700); err != nil {
		log.Printf("sync %s: %v", p.URL, err)
		return
	}
	err := os.WriteFile(tmp, b, 0o600)
	if err == nil {
		err = os.Rename(tmp, p.State)
	}
	if err != nil {
		log.Printf("sync %s: %v", p.URL, err)
	}
}

// StateFile is the file of the cursors of the peer url in dir.
func StateFile(dir, peerURL string) string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, strings.TrimPrefix(strings.TrimPrefix(peerURL, "http://"), "https://"))
	return filepath.Join(dir, "sync-"+name+".json")
}
