package userdict

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/gw31415/neoskkd/internal/jisyo"
	"golang.org/x/text/encoding/japanese"
)

// Options of a store.
type Options struct {
	// Path is the client's file (~/.skk/user-jisyo.utf8) to take: what the
	// client learns in it becomes operations, and it is emptied. "": none,
	// the client tells the server (Learn, Purge).
	Path string
	// Encoding of the file: "utf-8" (default) or "euc-jp".
	Encoding string
	// Log is the record of the operations (a JSON object a line).
	Log string
	// Device names this computer in the stamps; read from (or made in)
	// DeviceFile when empty.
	Device     string
	DeviceFile string
	// Changed, if set, is called (without blocking) after operations are
	// recorded: own, this device's (Learn, Purge, the client's file), or
	// not (Apply). For the sync to send them at once.
	Changed func(own bool)
}

// Store is a user dictionary kept as operations: it takes what the client
// writes in its file, and empties it.
type Store struct {
	opt Options

	mu      sync.Mutex
	st      *state
	clock   int64
	seen    string // the hash of the file as last read or written
	entries map[string]*Entry
	logf    *os.File
	// recorded counts the operations since compaction was looked at;
	// lines those of the record.
	recorded, lines int
}

// DefaultStateDir is ~/.local/state/neoskkd.
func DefaultStateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "neoskkd")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "state", "neoskkd")
}

// Open reads the record and the file. Without a record, the file is the
// first operations; with one, what the client changed while the server
// was not running.
func Open(opt Options) (*Store, error) {
	opt.Path = jisyo.ExpandHome(opt.Path)
	if opt.Device == "" {
		d, err := device(opt.DeviceFile)
		if err != nil {
			return nil, err
		}
		opt.Device = d
	}
	if err := os.MkdirAll(filepath.Dir(opt.Log), 0o700); err != nil {
		return nil, err
	}
	s := &Store{opt: opt, st: newState()}
	if err := s.readLog(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(opt.Log, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	s.logf = f
	if _, err := s.compact(false); err != nil {
		log.Printf("user dictionary %s: compact: %v", opt.Log, err)
	}
	if err := s.Sync(); err != nil {
		f.Close()
		return nil, err
	}
	return s, nil
}

// DeviceName is the name of this computer in the stamps, read from path,
// or made (hostname-random) and written there.
func DeviceName(path string) (string, error) { return device(path) }

func device(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil && len(bytes.TrimSpace(b)) > 0 {
		return string(bytes.TrimSpace(b)), nil
	}
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	var r [4]byte
	rand.Read(r[:])
	d := h + "-" + hex.EncodeToString(r[:])
	if path == "" {
		return d, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	return d, os.WriteFile(path, []byte(d+"\n"), 0o600)
}

func (s *Store) readLog() error {
	f, err := os.Open(s.opt.Log)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var op Op
		if json.Unmarshal(sc.Bytes(), &op) != nil {
			continue // a line cut by a crash
		}
		s.st.apply(op)
		s.clock = max(s.clock, op.T)
		s.lines++
	}
	return sc.Err()
}

// stamp is the next time of the hybrid logical clock.
func (s *Store) stamp() Stamp {
	s.clock = max(s.clock+1, time.Now().UnixNano())
	return Stamp{T: s.clock, Dev: s.opt.Device}
}

func (s *Store) record(ops []Op) error {
	var b bytes.Buffer
	for _, op := range ops {
		j, _ := json.Marshal(op)
		b.Write(j)
		b.WriteByte('\n')
	}
	if _, err := s.logf.Write(b.Bytes()); err != nil {
		return err
	}
	if err := s.logf.Sync(); err != nil {
		return err
	}
	s.lines += len(ops)
	if s.recorded += len(ops); s.recorded >= checkGap {
		s.recorded = 0
		if _, err := s.compact(false); err != nil {
			log.Printf("user dictionary %s: compact: %v", s.opt.Log, err)
		}
	}
	return nil
}

func (s *Store) euc() bool {
	e := strings.ToLower(s.opt.Encoding)
	return e == "euc-jp" || e == "euc_jp"
}

func hash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Sync reads the client's file: what it changed becomes operations, and
// the file is emptied.
func (s *Store) Sync() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opt.Path == "" {
		s.entries = s.st.entries()
		return nil
	}
	b, err := os.ReadFile(s.opt.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		b = nil
	case err != nil:
		return err
	}
	if b != nil && hash(b) == s.seen && s.entries != nil {
		return nil
	}
	next := &view{}
	if b != nil {
		s.seen = hash(b)
		text := b
		if s.euc() {
			if text, err = japanese.EUCJP.NewDecoder().Bytes(b); err != nil {
				return fmt.Errorf("%s: %w", s.opt.Path, err)
			}
		}
		// The client read the empty file before it learned (goda reads
		// the file again at every lookup): all it has is new.
		next = parseView(string(text))
		ops := diff(&view{}, next, s.stamp)
		for _, op := range ops {
			s.st.apply(op)
		}
		if err := s.record(ops); err != nil {
			return err
		}
		s.changed(len(ops), true)
	}
	s.entries = s.st.entries()
	if b == nil || next.same(&view{}) {
		return nil
	}
	return s.write(&view{})
}

func (s *Store) write(v *view) error {
	text := []byte(v.format())
	if s.euc() {
		var err error
		if text, err = japanese.EUCJP.NewEncoder().Bytes(text); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(s.opt.Path), 0o700); err != nil {
		return err
	}
	tmp := s.opt.Path + ".neoskkd.tmp"
	if err := os.WriteFile(tmp, text, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.opt.Path); err != nil {
		return err
	}
	s.seen = hash(text)
	return nil
}

// Learn records a confirmation of the candidate raw (as SKK-JISYO writes
// it, "講演;lecture") of midashi ("おおi" with ari): a conversion, a
// completion or a registration. okuri is the okurigana typed ("い"),
// which confirms raw in its block too.
func (s *Store) Learn(ari bool, midashi, okuri, raw string) error {
	if midashi == "" || raw == "" {
		return errors.New("no reading or candidate")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w := Word(raw)
	var ops []Op
	if r := []rune(okuri); ari && len(r) > 0 {
		ops = append(ops, Op{Kind: Confirm, Ari: ari, Midashi: midashi, Block: string(r[0]), Word: w, Raw: raw, Stamp: s.stamp()})
	}
	ops = append(ops, Op{Kind: Confirm, Ari: ari, Midashi: midashi, Word: w, Raw: raw, Stamp: s.stamp()})
	return s.applyOwn(ops)
}

// Purge deletes the candidate word of midashi, in its blocks too. It
// reports whether the user dictionary had it.
func (s *Store) Purge(ari bool, midashi, word string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ops []Op
	for k, c := range s.st.cells {
		if k.ari == ari && k.midashi == midashi && k.word == word && c.live() {
			ops = append(ops, Op{Kind: Delete, Ari: ari, Midashi: midashi, Block: k.block, Word: word, Stamp: s.stamp()})
		}
	}
	if len(ops) == 0 {
		return false, nil
	}
	return true, s.applyOwn(ops)
}

func (s *Store) applyOwn(ops []Op) error {
	for _, op := range ops {
		s.st.apply(op)
	}
	if err := s.record(ops); err != nil {
		return err
	}
	s.changed(len(ops), true)
	s.entries = s.st.entries()
	return nil
}

func (s *Store) changed(n int, own bool) {
	if n > 0 && s.opt.Changed != nil {
		s.opt.Changed(own)
	}
}

// List gives the readings that start with prefix, by reading.
func (s *Store) List(prefix string) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.entries {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// Apply merges operations of other devices.
func (s *Store) Apply(ops []Op) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var kept []Op
	for _, op := range ops {
		if !slices.Contains([]string{Confirm, Delete, Horizon, Folded}, op.Kind) || op.Dev == "" {
			continue
		}
		s.clock = max(s.clock, op.T)
		if s.st.apply(op) {
			kept = append(kept, op)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	if err := s.record(kept); err != nil {
		return err
	}
	s.changed(len(kept), false)
	s.entries = s.st.entries()
	return nil
}

// Ops gives the operations of the record whose time is after since.
func (s *Store) Ops(since int64) ([]Op, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(s.opt.Log)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Op
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var op Op
		if json.Unmarshal(sc.Bytes(), &op) == nil && op.T > since {
			out = append(out, op)
		}
	}
	return out, sc.Err()
}

// Device is the name of this computer in the stamps.
func (s *Store) Device() string { return s.opt.Device }

// Watch syncs when the file changes, until ctx is done: by the
// notifications of the system, and every few seconds in case one is lost.
func (s *Store) Watch(ctx context.Context) {
	if s.opt.Path == "" {
		return
	}
	w, err := fsnotify.NewWatcher()
	if err == nil {
		// The directory: the client replaces the file (a rename).
		if err = w.Add(filepath.Dir(s.opt.Path)); err != nil {
			w.Close()
		}
	}
	var events <-chan fsnotify.Event
	if err == nil {
		defer w.Close()
		events = w.Events
	} else {
		log.Printf("user dictionary %s: watch: %v (looked at every %v)", s.opt.Path, err, poll)
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	var debounce <-chan time.Time
	sync := func() {
		if err := s.Sync(); err != nil {
			log.Printf("user dictionary %s: %v", s.opt.Path, err)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-events:
			if filepath.Clean(ev.Name) == filepath.Clean(s.opt.Path) {
				debounce = time.After(debounceFor)
			}
		case <-debounce:
			debounce = nil
			sync()
		case <-tick.C:
			sync()
		}
	}
}

const (
	poll        = 5 * time.Second
	debounceFor = 5 * time.Millisecond
)

// Close closes the record.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logf.Close()
}

// Lookup gives the entry of midashi ("おおi").
func (s *Store) Lookup(midashi string) (*Entry, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[midashi]
	return e, ok
}

// Complete gives the readings without okurigana that start with prefix
// and are longer.
func (s *Store) Complete(prefix string) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.entries {
		if _, okuri := jisyo.SplitMidashi(k); okuri == "" && len(k) > len(prefix) && strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out
}
