package plane

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

// Store is the content-addressed spec store the control role publishes into
// and the gate resolves from. Layout under dir:
//
//	<hash>.env.json      published spec envelope (content-addressed)
//	<hash>.pin           pin marker: {"pin": "<hash>", "keyid": "<attester>"}
//	<hash>.revoked.<sha256 of the public key>.json  a key's own SIGNED revocation tombstone
//	<hash>.revoked.json  the SIGNED tombstone in the file that all keys share (tombstone.go)
//	unit.<name>.<version>.record.json  SIGNED unit record envelope (unit.go)
//
// The store carries no wallclock anywhere, matching the plane's no-wallclock
// determinism rule. Publish is attest-then-write: only verified envelopes
// whose payload hashes to their own name enter the store.
type Store struct {
	dir  string
	root TrustRoot
}

var hashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// OpenStore opens (creating if needed) a spec store rooted at dir, verified
// against root.
func OpenStore(dir string, root TrustRoot) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("plane: open store: %w", err)
	}
	return &Store{dir: dir, root: root}, nil
}

func (s *Store) path(hash, suffix string) string { return filepath.Join(s.dir, hash+suffix) }

// Publish verifies env against the trust root, checks the payload's content
// address, and writes it as <hash>.env.json plus its pin marker. It returns
// the hash. Fail-closed: an unverifiable envelope never enters the store.
func (s *Store) Publish(env Envelope) (string, error) {
	payload, keyid, err := env.Verify(s.root, PayloadType)
	if err != nil {
		return "", err
	}
	if _, err := ParseSpecPayload(payload); err != nil {
		return "", err
	}
	hash := SpecHash(payload)
	raw, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(s.path(hash, ".env.json"), raw, 0o644); err != nil {
		return "", err
	}
	pin, _ := json.Marshal(map[string]string{"pin": hash, "keyid": keyid})
	if err := os.WriteFile(s.path(hash, ".pin"), pin, 0o644); err != nil {
		return "", err
	}
	return hash, nil
}

// Pinned reports whether hash has a pin marker (the hybrid rule's store-side
// authority for wire-supplied envelopes).
func (s *Store) Pinned(hash string) bool {
	if !hashRe.MatchString(hash) {
		return false
	}
	_, err := os.Stat(s.path(hash, ".pin"))
	return err == nil
}

// Hashes lists every hash of which the store has a file at an envelope's or a
// pin's name, once each and in order. It does not say that any of them resolves:
// Resolve does.
func (s *Store) Hashes() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var hashes []string
	for _, e := range entries {
		hash, kind, _ := strings.Cut(strings.ToLower(e.Name()), ".")
		if !hashRe.MatchString(hash) || kind != "env.json" && kind != "pin" {
			continue
		}
		// Whether a name in capitals is the store's own is for the file system to
		// say, as it is where Resolve opens the file.
		if _, err := os.Lstat(s.path(hash, "."+kind)); errors.Is(err, os.ErrNotExist) {
			continue
		}
		hashes = append(hashes, hash)
	}
	slices.Sort(hashes)
	return slices.Compact(hashes), nil
}

// Revoke verifies a revocation tombstone envelope and files it beside the spec
// it revokes: in the own file of every trust-root key that signed it, and at the
// shared name if no file is there (§2.6). The tombstone itself is a signed
// artifact of the plane. A key's own file keeps the tombstone that it has. The
// payload returned has the reference in that file, which is not tomb's where the
// key had revoked the hash before.
func (s *Store) Revoke(tomb Envelope) (RevocationPayload, error) {
	payload, _, err := tomb.Verify(s.root, RevocationPayloadType)
	if err != nil {
		return RevocationPayload{}, err
	}
	rp, err := ParseRevocationPayload(payload)
	if err != nil {
		return RevocationPayload{}, err
	}
	if !hashRe.MatchString(rp.Revoke) {
		return RevocationPayload{}, fmt.Errorf("plane: revoke target %q is not a spec hash", rp.Revoke)
	}
	raw, err := json.Marshal(tomb)
	if err != nil {
		return RevocationPayload{}, err
	}
	return s.file(tomb, payload, rp, raw)
}

// unreadableTombstone is the reference RevokedRef gives where a file stands at
// a tombstone's name, what it says cannot be read, and no other file revokes.
const unreadableTombstone = "unreadable-tombstone"

// RevokedRef returns (ref, true) if a verified revocation tombstone exists for
// hash, in the shared file or in the own file of a key of the trust root, and
// (unreadableTombstone, true) if none does and a file is at one of those names
// that cannot be read or does not parse as an envelope: locked, not permitted,
// or torn while it is written. What such a file says is unknown, and unknown
// never authorizes. An envelope that parses and does not verify is ignored (it
// is not a revocation; it is litter) — but the spec it fails to revoke still
// only authorizes if its own envelope verifies. The shared file's reference
// comes first, and then the keys' own in the order of their sha256.
func (s *Store) RevokedRef(hash string) (string, bool) {
	ref, _, state := s.firstTombstone(hash)
	if state == TombstoneUnreadable {
		return unreadableTombstone, true
	}
	return ref, state == TombstoneCounts
}

// firstTombstone answers for RevokedRef and TombstoneOf: the first verified
// tombstone and one signer of it, or whether a file could not be read.
func (s *Store) firstTombstone(hash string) (ref, keyid string, state TombstoneState) {
	if !hashRe.MatchString(hash) {
		return "", "", TombstoneAbsent
	}
	ref, keyid, state = s.readShared(hash)
	if state == TombstoneCounts {
		return ref, keyid, state
	}
	for _, name := range s.keysInOrder() {
		switch _, ref, own := s.readOwn(hash, s.root.Keys[name]); own {
		case TombstoneCounts:
			return ref, name, own
		case TombstoneUnreadable:
			state = own
		}
	}
	return "", "", state
}

// Resolution is what the gate receives for a declared intent: the verified
// payload, where it came from, and which key attested it. Record is the unit
// record that a unit specification resolved under, as it was read for that, and
// nil for a specification of no unit. TrustRoot is the digest of the trust root
// that the store was opened with.
type Resolution struct {
	Payload   SpecPayload
	Source    string // "store" | "wire"
	KeyID     string
	Record    *RecordView
	TrustRoot string
}

// ErrUnattested means no verified, pinned spec exists for the claimed hash:
// not in the store, and no wire envelope that verifies AND is pinned, or a unit
// specification with no honored record that lists it. The gate maps this to
// `unevaluable:unattested-spec` — unevaluable never passes. Where the store has
// the envelope or the pin, the signature and the hash are good and
// ParseSpecPayload refuses the payload, Resolve wraps it with that reason, and in no
// other case: so compare with errors.Is. A hash that is revoked gives a RevokedError first.
var ErrUnattested = errors.New("plane: unattested spec")

// RevokedError carries the ref that RevokedRef gave: a verified tombstone's, or
// unreadableTombstone.
type RevokedError struct{ Ref string }

func (e RevokedError) Error() string { return "plane: spec revoked: " + e.Ref }

// Resolve turns a claimed intent_spec_hash (plus an optional wire envelope)
// into verified criteria bytes, hybrid rule: the store is authoritative; a
// wire envelope is accepted ONLY if it verifies against the same trust root,
// its payload hashes to the claimed hash, AND that hash is pinned in the
// store. Bare criteria cannot arrive here at all — the wire DTO has no such
// field (P1 closed at the type level). A unit specification is held to more:
// it resolves from the store alone, under the honored record that lists it
// (§2.6, rows C1 to C4).
func (s *Store) Resolve(hash string, wireEnv []byte) (Resolution, error) {
	if !hashRe.MatchString(hash) {
		return Resolution{}, ErrUnattested
	}
	if ref, ok := s.RevokedRef(hash); ok {
		return Resolution{}, RevokedError{Ref: ref}
	}
	// Store path.
	if raw, err := os.ReadFile(s.path(hash, ".env.json")); err == nil {
		var env Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return Resolution{}, ErrUnattested
		}
		payload, keyid, err := env.Verify(s.root, PayloadType)
		if err != nil || SpecHash(payload) != hash {
			return Resolution{}, ErrUnattested
		}
		p, err := ParseSpecPayload(payload)
		if err != nil {
			return Resolution{}, fmt.Errorf("%w: %w", ErrUnattested, err)
		}
		var record *RecordView
		if p.Unit != nil {
			// Rows C2 and C3 (§2.6): a unit specification resolves only under
			// the honored record of its unit and version, and only if that
			// record lists it.
			rec, err := s.Record(p.Unit.Name, p.Unit.Version)
			if err != nil || !slices.Contains(rec.Payload.Specs, hash) {
				return Resolution{}, ErrUnattested
			}
			record = &rec
		}
		return Resolution{Payload: p, Source: "store", KeyID: keyid, Record: record, TrustRoot: s.root.SHA256}, nil
	}
	// Wire path (hybrid): verified AND pinned, else unattested.
	if len(wireEnv) > 0 && s.Pinned(hash) {
		var env Envelope
		if err := json.Unmarshal(wireEnv, &env); err != nil {
			return Resolution{}, ErrUnattested
		}
		payload, keyid, err := env.Verify(s.root, PayloadType)
		if err != nil || SpecHash(payload) != hash {
			return Resolution{}, ErrUnattested
		}
		p, err := ParseSpecPayload(payload)
		if err != nil {
			return Resolution{}, fmt.Errorf("%w: %w", ErrUnattested, err)
		}
		if p.Unit != nil {
			// Row C4 (§2.6): a unit specification never resolves from the wire.
			return Resolution{}, ErrUnattested
		}
		return Resolution{Payload: p, Source: "wire", KeyID: keyid, TrustRoot: s.root.SHA256}, nil
	}
	return Resolution{}, ErrUnattested
}
