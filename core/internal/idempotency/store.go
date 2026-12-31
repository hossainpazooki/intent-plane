// Package idempotency tracks reserved idempotency keys at the dispatch edge.
//
// Reserve is the dispatch-edge gate that enforces at-most-once: a key may be
// claimed exactly once. The store is deterministic and holds no wallclock or
// randomness; reservation order does not affect the outcome of any single key.
//
// Under CONTRACT.md §7.2 the store is mutex-guarded (it is shared across
// concurrent requests at boot time) and gains a durable constructor, OpenStore.
// NewStore remains the in-memory store used by unit tests; both satisfy the same
// Reserve contract.
package idempotency

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"

	"github.com/hossainpazooki/intent-plane/core/internal/intent"
)

// syncFile is how OpenStore syncs. A variable, so that a test can stand in for it.
var syncFile = (*os.File).Sync

// reservation is one durable JSONL line: {"key":..,"id":..}.
type reservation struct {
	Key string `json:"key"`
	ID  string `json:"id"`
}

// Store tracks reserved idempotency keys. Reserve is the dispatch-edge gate.
// A store from NewStore is in-memory only (f == nil); a store from OpenStore is
// durable. Both satisfy the identical Reserve contract.
type Store struct {
	mu       sync.Mutex
	reserved map[intent.IdempotencyKey]string
	f        *os.File // nil for in-memory stores
	needsNL  bool     // the file ends, or after a failed write or sync can end, in a piece of a line; prepend \n on next append
	notice   string   // see Notice; written by OpenStore alone
}

// NewStore returns a fresh, empty in-memory store (no file IO).
func NewStore() *Store {
	return &Store{reserved: make(map[intent.IdempotencyKey]string)}
}

// OpenStore opens (creating dir/file if absent) a durable, file-backed
// idempotency store at <dir>/idempotency.jsonl, full-scans it and
// <dir>/events.jsonl to recover ALL previously reserved keys, and returns a Store
// whose successful Reserve appends {"key":..,"id":..} and fsyncs BEFORE returning
// ok=true. Reserve semantics are unchanged (fresh ok; collision refused; empty
// refused). Reservations survive process restart. Where a used key may be lost it
// returns an error that says what the owner has to do.
//
// A key that stands on no whole line of idempotency.jsonl is written back there,
// also where it then returns that error: so no key goes with a line that the
// owner takes out. No line that stands there is changed.
func OpenStore(dir string) (*Store, error) {
	path := filepath.Join(dir, "idempotency.jsonl")
	used, err := readUsedKeys(path, filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return nil, err
	}
	s := &Store{reserved: used.onWholeLine, needsNL: used.needsNL}
	var back []byte
	n := 0
	for _, key := range used.others {
		if _, held := s.reserved[intent.IdempotencyKey(key)]; !held {
			s.reserved[intent.IdempotencyKey(key)] = ""
			back = append(back, asLine(key)...)
			n++
		}
	}
	if used.missing && !used.feedIsBlank {
		// Plain text: whatever is cut from it, it is not the beginning of a key's line.
		back = append(back, "stop: this file was missing beside a feed that is not empty, so a used key may be lost\n"...)
		if err := writeWhole(path, back); err != nil {
			return nil, err
		}
		return nil, stopError(path, []string{strconv.Itoa(n + 1)})
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	s.f, err = os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	err = s.writeBack(back)
	if err == nil {
		err = syncFolder(dir)
	}
	if err == nil && len(used.damaged) > 0 {
		err = stopError(path, used.damaged)
	}
	if err != nil {
		s.f.Close()
		return nil, err
	}
	s.notice = used.notice(n)
	return s, nil
}

// asLine is a key's line, with an id behind the key here too, an empty one: as
// the last text on its line, one damaged byte at its end would make the line pass
// for a piece that shows no key.
func asLine(key string) []byte {
	line, _ := json.Marshal(reservation{Key: key}) // no text fails
	return append(line, '\n')
}

// writeBack appends lines and syncs the file, also where there are none: the sync
// of an earlier start can have failed, and what it wrote is read all the same.
func (s *Store) writeBack(lines []byte) error {
	if len(lines) > 0 {
		if s.needsNL {
			lines = append([]byte{'\n'}, lines...)
		}
		if _, err := s.f.Write(lines); err != nil {
			return err
		}
		s.needsNL = false
	}
	return syncFile(s.f)
}

// writeWhole makes a file that is missing under another name and renames it. So
// after a loss of power it is missing or whole, and never a part that would pass
// for all of it.
func writeWhole(path string, text []byte) error {
	f, err := os.OpenFile(path+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if err == nil {
		err = syncFile(f)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncFolder(filepath.Dir(path))
}

// syncFolder puts the names in a folder on the disk, where it can. It does nothing
// on Windows, since os.Open opens a folder for reading alone and Windows syncs
// nothing that is open so; on a file system that syncs no folder; and, on every
// system, where the folder may not be listed.
func syncFolder(dir string) error {
	f, err := os.Open(dir)
	if err == nil {
		err = syncFile(f)
		f.Close()
	}
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EINVAL) || errors.Is(err, errors.ErrUnsupported) {
		return nil
	}
	return err
}

// Notice says in one line what OpenStore made good or could not read, or "" for a
// clean pair of files. It holds no key.
func (s *Store) Notice() string { return s.notice }

// Close closes the underlying file of a durable store. On an in-memory store it
// is a no-op.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return nil
	}
	err := s.f.Close()
	s.f = nil
	return err
}

// Reserve attempts to claim key for the given intent ID. It returns ok=true on a
// fresh key (now reserved), and ok=false on collision (key already reserved, by any
// intent). Empty key => ok=false (absent key is unevaluable). Reserve is
// mutex-guarded: the boot-time store is shared across concurrent requests.
//
// On a durable store, a successful Reserve appends {"key":..,"id":..} and
// fsyncs BEFORE returning ok=true. A collision or empty key never writes to
// disk. A durable write/fsync failure is fail-closed: Reserve returns ok=false,
// and the key is not reserved in this process. If the key's whole text stands in
// the file at the next start, with or without the rest of the line, it is reserved
// from then on.
func (s *Store) Reserve(id string, key intent.IdempotencyKey) (ok bool) {
	if key == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.reserved[key]; exists {
		return false
	}
	if s.f != nil {
		line, err := json.Marshal(reservation{Key: string(key), ID: id})
		if err != nil {
			return false
		}
		buf := make([]byte, 0, len(line)+2)
		if s.needsNL {
			buf = append(buf, '\n')
		}
		buf = append(buf, line...)
		buf = append(buf, '\n')
		s.needsNL = true // until it is synced: a later key that joined a piece of this line would be lost at a restart
		if _, err := s.f.Write(buf); err != nil {
			return false
		}
		if err := s.f.Sync(); err != nil {
			return false
		}
		s.needsNL = false
	}
	s.reserved[key] = id
	return true
}
