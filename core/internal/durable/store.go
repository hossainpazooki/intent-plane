// Package durable is the durable, append-only event feed (CONTRACT.md §2.3).
//
// One physical file <dir>/events.jsonl mirrors every gate event for every
// intent, carrying a global monotonic GlobalSeq alongside the preserved
// per-intent Seq. GlobalSeq starts at 1 and never enters the per-intent
// TrajectoryHash.
//
// Encoding: one JSON object per line, json.Marshal(Record) + '\n'. Every
// Append fsyncs before returning success. Open full-scans the file to recover
// the max GlobalSeq and all prior records; a torn/blank trailing line is
// tolerated and ignored, and recovery never rewrites or re-fsyncs existing
// lines. Because a torn tail is left in place, the first Append after
// recovering one writes a leading '\n' so new records never glue onto it.
//
// An intent is declared once: Append refuses a DECLARED record for an intent
// id that the feed already holds (ErrDeclaredBefore) and writes nothing.
package durable

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// typeDeclared is the type of the first record of every intent.
const typeDeclared = "DECLARED"

// ErrDeclaredBefore is Append's answer to a DECLARED record whose intent id the
// feed already holds, in this process or from before it. Nothing is written.
var ErrDeclaredBefore = errors.New("this episode seed was declared before; declare again with a new one")

// Record is one durable, append-only event line (JSONL). Field order below IS the
// on-wire and on-disk order. GlobalSeq (json "seq") is monotonic across ALL
// intents; IntentSeq (json "intent_seq") is the per-intent logical clock, copied
// UNCHANGED from audit.Event.Seq. The three provenance fields ride ONLY on
// SHADOW_RECORDED + ACHIEVED; TrajectoryHash rides on the terminal-position
// record of EVERY completed authorization (CONTRACT.md §2.3 refusal-hash
// commitment). "seq" is always >=1; "intent_seq" may be 0 (the DECLARED
// event), so it is NOT omitempty.
type Record struct {
	GlobalSeq int    `json:"seq"`
	IntentSeq int    `json:"intent_seq"`
	IntentID  string `json:"intent_id"`
	Type      string `json:"type"`
	Detail    string `json:"detail,omitempty"`
	// ScorerID witnesses WHICH scoring authority answered a SCORED/RECHECK
	// event, so a forced grant is distinguishable from a live-scored one in
	// the feed. Feed-level only: like GlobalSeq it never enters the
	// TrajectoryHash (CONTRACT.md §6).
	ScorerID         string `json:"scorer_id,omitempty"`          // SCORED/RECHECK only
	IdempotencyKey   string `json:"idempotency_key,omitempty"`    // SHADOW_RECORDED + ACHIEVED only
	RuleArtifactHash string `json:"rule_artifact_hash,omitempty"` // SHADOW_RECORDED + ACHIEVED only
	IntentSpecHash   string `json:"intent_spec_hash,omitempty"`   // SHADOW_RECORDED + ACHIEVED only
	TrajectoryHash   string `json:"trajectory_hash,omitempty"`    // terminal-position record of every completed authorization
}

// Store is the durable, append-only JSONL feed. Single-process, mutex-guarded
// single writer; reads take the same lock. GlobalSeq is persisted and recovered
// by full-scan on Open (recovered max + 1, then monotonic; first ever = 1).
type Store struct {
	mu        sync.Mutex
	f         *os.File
	globalSeq int
	records   []Record
	known     map[string]bool // every intent id the feed holds a record of
	notRead   []string        // see NotReadInFull; written by Open alone
	// needNewline is true when the recovered file ends in a torn line (no
	// trailing '\n'), or can end in one after a failed write or sync; the next
	// Append writes a leading '\n' so the new record starts on its own line.
	// Recovery itself never writes.
	needNewline bool
}

// readLine reads a line by the exact names of its members, as the verifiers do,
// and of two with one name the last, where they refute the line; encoding/json
// alone takes a member in any letter case. ok is false for a line that is passed
// over. why says what was not read, or is "".
func readLine(line []byte) (rec Record, ok bool, why string) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(line, &members); err != nil || members == nil || tooDeep(line) {
		return Record{}, false, "does not parse"
	}
	fields := map[string]any{
		"seq": &rec.GlobalSeq, "intent_seq": &rec.IntentSeq, "intent_id": &rec.IntentID,
		"type": &rec.Type, "detail": &rec.Detail, "scorer_id": &rec.ScorerID,
		"idempotency_key": &rec.IdempotencyKey, "rule_artifact_hash": &rec.RuleArtifactHash,
		"intent_spec_hash": &rec.IntentSpecHash, "trajectory_hash": &rec.TrajectoryHash,
	}
	for name, field := range fields {
		raw, there := members[name]
		if there && (string(raw) == "null" || json.Unmarshal(raw, field) != nil) {
			return Record{}, false, "a value of the wrong kind"
		}
		delete(members, name)
	}
	for other := range members {
		for name := range fields {
			if strings.EqualFold(other, name) {
				why = "a known name in other letters"
			}
		}
	}
	return rec, true, why
}

// tooDeep says whether a line is nested deeper than 100 levels. The verifiers do
// not read such a line (§9.1), so a record in it would be given out unseen.
func tooDeep(line []byte) bool {
	depth, inText := 0, false
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case inText && c == '\\':
			i++
		case c == '"':
			inText = !inText
		case inText:
		case c == '{' || c == '[':
			if depth++; depth > 100 {
				return true
			}
		case c == '}' || c == ']':
			depth--
		}
	}
	return false
}

// Open opens (creating dir and file if absent) <dir>/events.jsonl, full-scans it
// to recover the max GlobalSeq and all prior records, and returns a Store ready
// to append. The file is opened O_APPEND|O_CREATE|O_RDWR. A trailing
// partial/blank line is ignored (torn last write); everything before it is
// authoritative. Recovery does not re-fsync or rewrite existing lines, and checks
// no hash and no number: a line that was plainly edited is taken as it stands.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}

	s := &Store{f: f, known: map[string]bool{}}
	br := bufio.NewReader(f)
	var lastByte byte
	sawContent := false
	for lineno := 1; ; lineno++ {
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			sawContent = true
			lastByte = line[len(line)-1]
			trimmed := bytes.TrimRight(line, "\r\n")
			if len(trimmed) > 0 {
				rec, ok, why := readLine(trimmed)
				if ok {
					s.records = append(s.records, rec)
					s.known[rec.IntentID] = true
					if rec.GlobalSeq > s.globalSeq {
						s.globalSeq = rec.GlobalSeq
					}
				}
				// A write that broke off can leave a line that does not
				// parse: tolerated and noted, never rewritten.
				if why != "" {
					s.notRead = append(s.notRead, fmt.Sprintf("line %d (%s)", lineno, why))
				}
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			f.Close()
			return nil, rerr
		}
	}
	s.needNewline = sawContent && lastByte != '\n'
	return s, nil
}

// NotReadInFull names the lines of the feed that Open did not read in full, in
// their order, each with its number and why. It is a notice and no check: a line
// that was plainly edited is not among them.
func (s *Store) NotReadInFull() []string { return s.notRead }

// Append writes ONE record, assigning the next GlobalSeq (recovered max + 1,
// then monotonic; first ever = 1), fsyncs the file, appends to the in-memory
// index, and returns the stored record with GlobalSeq set. Any caller-set
// GlobalSeq is ignored and overwritten. A DECLARED record for an intent id the
// feed already holds is refused with ErrDeclaredBefore: the check and the write
// stand under one lock, so of two declarations at once exactly one is written.
func (s *Store) Append(r Record) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Type == typeDeclared && s.known[r.IntentID] {
		return Record{}, ErrDeclaredBefore
	}
	r.GlobalSeq = s.globalSeq + 1
	b, err := json.Marshal(r)
	if err != nil {
		return Record{}, err
	}
	buf := make([]byte, 0, len(b)+2)
	if s.needNewline {
		buf = append(buf, '\n')
	}
	buf = append(buf, b...)
	buf = append(buf, '\n')
	s.known[r.IntentID] = true // before the write: a failed one may have reached the file
	s.needNewline = true       // until it is synced: a piece of it may have
	if _, err := s.f.Write(buf); err != nil {
		return Record{}, err
	}
	if err := s.f.Sync(); err != nil {
		return Record{}, err
	}
	s.needNewline = false
	s.globalSeq = r.GlobalSeq
	s.records = append(s.records, r)
	return r, nil
}

// Since returns all records with GlobalSeq > sinceGlobalSeq, in ascending
// GlobalSeq order. If typ != "", only records whose Type == typ are returned.
// The returned slice is a fresh copy.
func (s *Store) Since(sinceGlobalSeq int, typ string) []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0)
	for _, r := range s.records {
		if r.GlobalSeq <= sinceGlobalSeq {
			continue
		}
		if typ != "" && r.Type != typ {
			continue
		}
		out = append(out, r)
	}
	return out
}

// ByIntent returns all records for intentID, in ascending IntentSeq order (the
// per-intent event log). Fresh copy.
func (s *Store) ByIntent(intentID string) []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0)
	for _, r := range s.records {
		if r.IntentID == intentID {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].IntentSeq < out[j].IntentSeq })
	return out
}

// Close closes the underlying file.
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
