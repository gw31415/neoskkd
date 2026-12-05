// Package usersync converges the user dictionaries of several devices: each
// neoskkd sends the operations it records to a hub and takes those of the
// others from it, as they are recorded (package userdict keeps them as a
// CRDT, so the order and repeats do not matter).
//
// The transport is HTTP, meant for a private network (a tailnet): one
// neoskkd serves (Handler, a server always on), the others are its peers
// (Peer). A peer keeps a stream of server-sent events open: the hub sends
// what its records have after the peer's cursors, then each operation as
// it is recorded. A peer sends its own operations by POST as it records
// them. The places reached in each record are kept as cursors (offsets in
// the append-only records), so after a disconnection both sides catch up
// from where they were.
//
//	GET  /v1/stream?device=D&cursor.C=OFF.EPOCH...  text/event-stream: hello, ops
//	POST /v1/ops?client=C  {"ops": [...]}           {"device"}
package usersync

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gw31415/neoskkd/internal/userdict"
)

// Stores are the user dictionaries by client (server.Engine).
type Stores interface {
	UserStore(client string, create bool) *userdict.Store
	Clients() []string
}

// Hello is the first event of a stream.
type Hello struct {
	Device  string   `json:"device"`
	Clients []string `json:"clients"`
}

// OpsEvent carries operations of a client's record, and the cursor after
// them.
type OpsEvent struct {
	Client string `json:"client"`
	userdict.Batch
}

// PushRequest is the body of POST /v1/ops.
type PushRequest struct {
	Ops []userdict.Op `json:"ops"`
}

// PushReply answers POST /v1/ops.
type PushReply struct {
	Device string `json:"device"`
}

// Tailnet are the addresses of Tailscale (and the loopback): the default of
// the addresses allowed.
var Tailnet = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
}

// Handler serves the sync for stores to the addresses of allow. Call
// Changed when a record grows.
type Handler struct {
	Stores Stores
	Device string
	Allow  []netip.Prefix

	mu   sync.Mutex
	subs map[*watch]bool
}

// watch is a stream waiting for records to grow.
type watch struct {
	mu    sync.Mutex
	dirty map[string]bool
	ring  chan struct{}
}

func (w *watch) mark(client string) {
	w.mu.Lock()
	w.dirty[client] = true
	w.mu.Unlock()
	select {
	case w.ring <- struct{}{}:
	default:
	}
}

func (w *watch) take() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for c := range w.dirty {
		out = append(out, c)
	}
	clear(w.dirty)
	return out
}

// Changed tells the streams that the record of client grew.
func (h *Handler) Changed(client string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for w := range h.subs {
		w.mark(client)
	}
}

const (
	maxBody   = 32 << 20
	batch     = 2000
	heartbeat = 25 * time.Second
)

func (h *Handler) allowed(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, p := range h.Allow {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.allowed(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch {
	case r.URL.Path == "/v1/stream" && r.Method == http.MethodGet:
		h.stream(w, r)
	case r.URL.Path == "/v1/ops" && r.Method == http.MethodPost:
		reply, err := h.push(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(reply)
	default:
		http.NotFound(w, r)
	}
}

// FormatCursor and ParseCursor write a cursor in a query: OFF.EPOCH.
func FormatCursor(c userdict.Cursor) string { return strconv.FormatInt(c.Off, 10) + "." + c.Epoch }

func ParseCursor(s string) userdict.Cursor {
	off, epoch, _ := strings.Cut(s, ".")
	n, _ := strconv.ParseInt(off, 10, 64)
	return userdict.Cursor{Off: n, Epoch: epoch}
}

// stream sends the operations after the peer's cursors, then those
// recorded, until the peer goes.
func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "no streaming", http.StatusInternalServerError)
		return
	}
	q := r.URL.Query()
	peer := q.Get("device")
	cursors := map[string]userdict.Cursor{}
	for k, v := range q {
		if c, ok := strings.CutPrefix(k, "cursor."); ok && len(v) > 0 {
			cursors[c] = ParseCursor(v[0])
		}
	}
	wt := &watch{dirty: map[string]bool{}, ring: make(chan struct{}, 1)}
	h.mu.Lock()
	if h.subs == nil {
		h.subs = map[*watch]bool{}
	}
	h.subs[wt] = true
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.subs, wt)
		h.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	send := func(event string, v any) error {
		b, _ := json.Marshal(v)
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return err
		}
		fl.Flush()
		return nil
	}
	clients := h.Stores.Clients()
	if err := send("hello", Hello{Device: h.Device, Clients: clients}); err != nil {
		return
	}
	// sendOps sends what the record of client has after the cursor.
	sendOps := func(client string) error {
		st := h.Stores.UserStore(client, false)
		if st == nil {
			return nil
		}
		for {
			b, err := st.OpsAfter(cursors[client], batch, peer)
			if err != nil {
				log.Printf("sync: %s: %v", client, err)
				return nil
			}
			if b.Next == cursors[client] {
				return nil
			}
			cursors[client] = b.Next
			if err := send("ops", OpsEvent{Client: client, Batch: b}); err != nil {
				return err
			}
			if !b.More {
				return nil
			}
		}
	}
	for _, c := range clients {
		if sendOps(c) != nil {
			return
		}
	}
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			if _, err := fmt.Fprint(w, ": beat\n\n"); err != nil {
				return
			}
			fl.Flush()
		case <-wt.ring:
			for _, c := range wt.take() {
				if sendOps(c) != nil {
					return
				}
			}
		}
	}
}

func (h *Handler) push(r *http.Request) (any, error) {
	var req PushRequest
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody)).Decode(&req); err != nil {
		return nil, err
	}
	if len(req.Ops) > 0 {
		client := r.URL.Query().Get("client")
		st := h.Stores.UserStore(client, true)
		if st == nil {
			return nil, fmt.Errorf("no user dictionary %q", client)
		}
		if err := st.Apply(req.Ops); err != nil {
			return nil, err
		}
	}
	return PushReply{Device: h.Device}, nil
}
