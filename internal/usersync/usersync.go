// Package usersync converges the user dictionaries of several devices: each
// neoskkd sends the operations it recorded to its peers and takes theirs
// (package userdict keeps them as a CRDT, so the order and repeats do not
// matter).
//
// The transport is HTTP with JSON, meant for a private network (a tailnet):
// one neoskkd serves (Handler, usually a server always on), the others are
// its peers (Peer) and both send and fetch. The places reached in each
// record are kept as cursors (offsets in the append-only records), so each
// operation goes over once.
//
//	GET  /v1/clients                                   {"device", "clients"}
//	GET  /v1/ops?client=C&off=N&epoch=E&skip=D&limit=L {"device", "ops", "next", "more"}
//	POST /v1/ops?client=C  {"ops": [...]}              {"device"}
package usersync

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/gw31415/neoskkd/internal/userdict"
)

// Stores are the user dictionaries by client (server.Engine).
type Stores interface {
	UserStore(client string, create bool) *userdict.Store
	Clients() []string
}

// ClientsReply answers GET /v1/clients.
type ClientsReply struct {
	Device  string   `json:"device"`
	Clients []string `json:"clients"`
}

// OpsReply answers GET /v1/ops.
type OpsReply struct {
	Device string `json:"device"`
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

// Handler serves the sync for stores to the addresses of allow.
type Handler struct {
	Stores Stores
	Device string
	Allow  []netip.Prefix
}

const (
	maxBody  = 32 << 20
	maxBatch = 5000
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
	var reply any
	var err error
	switch {
	case r.URL.Path == "/v1/clients" && r.Method == http.MethodGet:
		reply = ClientsReply{Device: h.Device, Clients: h.Stores.Clients()}
	case r.URL.Path == "/v1/ops" && r.Method == http.MethodGet:
		reply, err = h.ops(r)
	case r.URL.Path == "/v1/ops" && r.Method == http.MethodPost:
		reply, err = h.push(r)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(reply)
}

func (h *Handler) ops(r *http.Request) (any, error) {
	q := r.URL.Query()
	reply := OpsReply{Device: h.Device, Batch: userdict.Batch{Ops: []userdict.Op{}}}
	st := h.Stores.UserStore(q.Get("client"), false)
	if st == nil {
		return reply, nil // nothing recorded yet
	}
	off, _ := strconv.ParseInt(q.Get("off"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > maxBatch {
		limit = maxBatch
	}
	b, err := st.OpsAfter(userdict.Cursor{Off: off, Epoch: q.Get("epoch")}, limit, q.Get("skip"))
	if err != nil {
		return nil, err
	}
	reply.Batch = b
	return reply, nil
}

func (h *Handler) push(r *http.Request) (any, error) {
	var req PushRequest
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBody)).Decode(&req); err != nil {
		return nil, err
	}
	if len(req.Ops) > 0 {
		st := h.Stores.UserStore(r.URL.Query().Get("client"), true)
		if st == nil {
			return nil, fmt.Errorf("no user dictionary %q", r.URL.Query().Get("client"))
		}
		if err := st.Apply(req.Ops); err != nil {
			return nil, err
		}
	}
	return PushReply{Device: h.Device}, nil
}
