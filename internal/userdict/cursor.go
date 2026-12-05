package userdict

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// Cursor is a place in the record of a device: the record is only
// appended to, so the operations after a cursor are those recorded since.
// Epoch names the record (the stamp of its first operation): a record made
// again (its state removed) has another, and the cursor starts over.
type Cursor struct {
	Off   int64  `json:"off"`
	Epoch string `json:"epoch,omitempty"`
}

// Batch is operations of the record and the cursor after them.
type Batch struct {
	Ops  []Op   `json:"ops"`
	Next Cursor `json:"next"`
	// More: the record has more after Next.
	More bool `json:"more,omitempty"`
}

// OpsAfter gives up to limit operations recorded after c (0: no limit),
// those keep keeps (nil: all). A cursor of another record, or past its
// end, starts from the beginning.
func (s *Store) OpsAfter(c Cursor, limit int, keep func(Op) bool) (Batch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(s.opt.Log)
	if err != nil {
		return Batch{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Batch{}, err
	}
	epoch, err := firstStamp(f)
	if err != nil {
		return Batch{}, err
	}
	if c.Epoch != epoch || c.Off > fi.Size() || c.Off < 0 {
		c = Cursor{Epoch: epoch}
	}
	if _, err := f.Seek(c.Off, io.SeekStart); err != nil {
		return Batch{}, err
	}
	out := Batch{Ops: []Op{}, Next: c}
	r := bufio.NewReaderSize(f, 64<<10)
	n := 0
	for {
		line, err := r.ReadBytes('\n')
		if err == io.EOF {
			break // an unfinished line: not yet
		}
		if err != nil {
			return Batch{}, err
		}
		if limit > 0 && n >= limit {
			out.More = true
			break
		}
		out.Next.Off += int64(len(line))
		var op Op
		if json.Unmarshal(line, &op) != nil || keep != nil && !keep(op) {
			continue
		}
		out.Ops = append(out.Ops, op)
		n++
	}
	return out, nil
}

// firstStamp is the stamp of the first operation of the record ("" when
// it has none), read from f's start.
func firstStamp(f *os.File) (string, error) {
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			if err == io.EOF {
				return "", nil
			}
			return "", err
		}
		var op Op
		if json.Unmarshal(bytes.TrimSpace(line), &op) == nil && op.Dev != "" {
			return fmt.Sprintf("%d-%s", op.T, op.Dev), nil
		}
	}
}

// Epoch names the record now ("" while it is empty): see Cursor.
func (s *Store) Epoch() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(s.opt.Log)
	if err != nil {
		return ""
	}
	defer f.Close()
	e, _ := firstStamp(f)
	return e
}
