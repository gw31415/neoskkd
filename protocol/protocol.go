// Package protocol is the Extended goda-skk Dictionary Protocol (EGDP), between
// neoskkd and its clients: one JSON object a line on a Unix socket
// (docs/protocol.md). It has no cgo, for the
// clients (neoskkdict).
package protocol

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Version of the protocol. A receiver ignores the fields it does not know;
// a field never changes its meaning (a new one has a new name).
const Version = 1

// Features the server has (Health.Features).
const (
	FeatureLookup     = "lookup"
	FeatureOkuri      = "okuri"      // okuri of lookup
	FeatureAnnotation = "annotation" // annotation and kind apart from text
	FeatureClient     = "client"     // user dictionaries by client
	FeatureAfter      = "after"      // after, with a model that learned it
	FeatureComplete   = "complete"   // op complete
	FeatureUserOps    = "user_ops"   // ops user_ops and user_apply
	FeatureLearn      = "learn"      // ops learn, register and purge
	FeatureUserList   = "user_list"  // op user_list
	FeatureNoUser     = "no_user"    // no_user of lookup and complete
	FeatureReverse    = "reverse"    // op reverse
)

// Ops.
const (
	OpLookup   = "lookup"
	OpHealth   = "health"
	OpComplete = "complete"
	// OpUserOps gives the operations of the user dictionary after since.
	OpUserOps = "user_ops"
	// OpUserApply merges operations (of other devices) into it.
	OpUserApply = "user_apply"
	// OpLearn: the client confirmed a candidate of a reading (a
	// conversion, a completion).
	OpLearn = "learn"
	// OpRegister: the user registered a word for a reading.
	OpRegister = "register"
	// OpPurge: the user removed a candidate from the user dictionary.
	OpPurge = "purge"
	// OpUserList gives the readings of the user dictionary.
	OpUserList = "user_list"
	// OpReverse gives the readings of the user dictionary that have a
	// candidate.
	OpReverse = "reverse"
)

// Types of a reading.
const (
	TypeNasi = "nasi" // without okurigana
	TypeAri  = "ari"  // with okurigana: word ends with its consonant ("おおi")
)

// Request is a line from the client.
type Request struct {
	ID int64  `json:"id"`
	Op string `json:"op"`

	// lookup
	Type   string `json:"type,omitempty"`
	Word   string `json:"word,omitempty"`
	Okuri  string `json:"okuri,omitempty"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Client string `json:"client,omitempty"`
	N      int    `json:"n,omitempty"`
	// NoUser leaves the user dictionary out of lookup and complete (a
	// client's private mode): neither its words nor its confirmations.
	NoUser bool `json:"no_user,omitempty"`

	// complete, user_list
	Prefix string `json:"prefix,omitempty"`

	// learn, register, purge (with type, word, okuri, client): the
	// candidate, as lookup gives it (text and annotation; kind is not
	// needed). For purge and reverse, only text counts.
	Candidate *Candidate `json:"candidate,omitempty"`

	// user_ops, user_apply (with client)
	Since int64           `json:"since,omitempty"`
	Ops   json.RawMessage `json:"ops,omitempty"`
}

// Kinds of a candidate.
const (
	KindWord    = "word"
	KindNumeric = "numeric"
	KindLisp    = "lisp"
)

// Froms of a candidate.
const (
	FromUser = "user"
	FromDict = "dict"
)

// Candidate is a candidate of a lookup.
type Candidate struct {
	// Text is the word, without the annotation; the stem for a reading
	// with okurigana ("多", not "多い"). The expression of a Lisp one.
	Text       string   `json:"text"`
	Annotation string   `json:"annotation,omitempty"`
	Kind       string   `json:"kind"`
	From       string   `json:"from"`
	Score      *float64 `json:"score,omitempty"`
	// Count is how many times it was confirmed, of user_list.
	Count int `json:"count,omitempty"`
}

// Entry is a reading and its candidates: of complete (without okurigana),
// of user_list (with type).
type Entry struct {
	Type       string      `json:"type,omitempty"`
	Word       string      `json:"word"`
	Candidates []Candidate `json:"candidates"`
}

// Response is a line from the server, for the request of the same ID.
type Response struct {
	ID    int64  `json:"id"`
	Error string `json:"error,omitempty"`

	// lookup
	Candidates []Candidate `json:"candidates,omitempty"`
	Sure       bool        `json:"sure,omitempty"`
	Ms         float64     `json:"ms,omitempty"`

	// complete, user_list
	Entries []Entry `json:"entries,omitempty"`

	// user_ops: the operations (docs/protocol.md); device: this server's
	Ops    json.RawMessage `json:"ops,omitempty"`
	Device string          `json:"device,omitempty"`

	// health
	Ready    *bool    `json:"ready,omitempty"`
	Version  int      `json:"version,omitempty"`
	Features []string `json:"features,omitempty"`
	Model    string   `json:"model,omitempty"`
	Dicts    []string `json:"dicts,omitempty"`
}

// DefaultSocket is where the server listens by default:
// $XDG_RUNTIME_DIR/neoskkd.sock, or ~/.local/state/neoskkd/neoskkd.sock.
func DefaultSocket() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "neoskkd.sock")
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "neoskkd.sock")
	}
	return filepath.Join(h, ".local", "state", "neoskkd", "neoskkd.sock")
}
