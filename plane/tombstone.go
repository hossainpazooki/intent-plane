package plane

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Two kinds of file hold tombstones for a hash (§2.6): one for each key that
// signed one, which no other key's command touches, and one that all keys
// share, which is all that a gate of v0.1.1 or earlier reads.

// TombstoneState is what a file at a tombstone's name says of its hash.
type TombstoneState int

const (
	TombstoneAbsent     TombstoneState = iota // no file is there
	TombstoneCounts                           // a tombstone that counts
	TombstoneUnreadable                       // something is there that cannot be read, or is no envelope
	TombstoneOther                            // an envelope that is no tombstone that counts
)

func (s *Store) sharedPath(hash string) string { return s.path(hash, ".revoked.json") }

// ownPath is the name of the file for the tombstone that pub's key signed for
// hash. It rests on the key alone, not on what a trust root calls it, and on
// all of the digest.
func (s *Store) ownPath(hash string, pub ed25519.PublicKey) string {
	d := sha256.Sum256(pub)
	return s.path(hash, ".revoked."+hex.EncodeToString(d[:])+".json")
}

// keysInOrder lists the names of the trust root's keys in the order of the
// keys' sha256, so that what is answered over several files is always the same.
func (s *Store) keysInOrder() []string {
	digest := func(name string) string { d := sha256.Sum256(s.root.Keys[name]); return string(d[:]) }
	return slices.SortedFunc(maps.Keys(s.root.Keys), func(a, b string) int {
		return strings.Compare(digest(a)+a, digest(b)+b)
	})
}

// readTombstone reads the file at path. made says which tombstones for hash
// count; it is given an envelope and its payload.
func readTombstone(path, hash string, made func(Envelope, []byte) bool) (raw []byte, ref string, state TombstoneState) {
	raw, err := os.ReadFile(path)
	if err != nil {
		// Asked of the name itself, so that a link whose target is gone is a file.
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			return nil, "", TombstoneAbsent
		}
		return nil, "", TombstoneUnreadable
	}
	var tomb Envelope
	if err := json.Unmarshal(raw, &tomb); err != nil {
		return nil, "", TombstoneUnreadable
	}
	payload, err := tomb.PayloadBytes()
	if err != nil || tomb.PayloadType != RevocationPayloadType || !made(tomb, payload) {
		return nil, "", TombstoneOther
	}
	rp, err := ParseRevocationPayload(payload)
	if err != nil || rp.Revoke != hash {
		return nil, "", TombstoneOther
	}
	return raw, rp.Ref, TombstoneCounts
}

// madeBy says whether one of e's signatures over payload is by pub's key,
// whatever key id it states.
func madeBy(pub ed25519.PublicKey) func(e Envelope, payload []byte) bool {
	return func(e Envelope, payload []byte) bool {
		pae := PAE(e.PayloadType, payload)
		return slices.ContainsFunc(e.Signatures, func(one Signature) bool {
			sig, err := base64.StdEncoding.DecodeString(one.Sig)
			return err == nil && ed25519.Verify(pub, pae, sig)
		})
	}
}

func (s *Store) readOwn(hash string, pub ed25519.PublicKey) (raw []byte, ref string, state TombstoneState) {
	return readTombstone(s.ownPath(hash, pub), hash, madeBy(pub))
}

// readShared reads the shared file. A tombstone counts there by the first of
// its signatures that verifies under the key id it states, and keyid is that id.
func (s *Store) readShared(hash string) (ref, keyid string, state TombstoneState) {
	_, ref, state = readTombstone(s.sharedPath(hash), hash, func(e Envelope, _ []byte) bool {
		_, first, err := e.Verify(s.root, RevocationPayloadType)
		keyid = first
		return err == nil
	})
	if state != TombstoneCounts {
		keyid = ""
	}
	return ref, keyid, state
}

// OwnTombstone says what stands in the own file of the key that the trust root
// holds as keyid, and reads no other file.
func (s *Store) OwnTombstone(hash, keyid string) (ref string, state TombstoneState) {
	pub, known := s.root.Keys[keyid]
	if !known || !hashRe.MatchString(hash) {
		return "", TombstoneAbsent
	}
	_, ref, state = s.readOwn(hash, pub)
	return ref, state
}

// SharedTombstoneBy says what stands in the shared file, where only a tombstone
// counts that the key which the trust root holds as keyid signed, whatever key id
// its signature states. It reads no other file.
func (s *Store) SharedTombstoneBy(hash, keyid string) (ref string, state TombstoneState) {
	pub, known := s.root.Keys[keyid]
	if !hashRe.MatchString(hash) {
		return "", TombstoneAbsent
	}
	_, ref, state = readTombstone(s.sharedPath(hash), hash, func(e Envelope, payload []byte) bool {
		return known && madeBy(pub)(e, payload)
	})
	return ref, state
}

// KeepTombstone secures the tombstone for hash that keyid's key has signed
// already: it puts one that stands in the shared file into the key's own file,
// byte for byte, and one that stands in its own file at the shared name if no
// file is there. It signs nothing. found is false, and nothing is written, where
// the key has signed none that stands in either.
func (s *Store) KeepTombstone(hash, keyid string) (ref string, found bool, err error) {
	pub, known := s.root.Keys[keyid]
	if !known || !hashRe.MatchString(hash) {
		return "", false, nil
	}
	raw, ref, err := s.secure(hash, pub, nil)
	if err != nil || raw == nil {
		return "", false, err
	}
	return ref, true, s.fillShared(hash, raw)
}

// secure makes the own file of pub's key hold a tombstone for hash that the key
// signed, and returns the one that stands there then: the one that stood there
// (row T1 of §2.6), or the shared file's (T2), or fresh (T3). With no fresh it
// returns no bytes where the key has signed none.
func (s *Store) secure(hash string, pub ed25519.PublicKey, fresh []byte) (raw []byte, ref string, err error) {
	if raw, ref, state := s.readOwn(hash, pub); state == TombstoneCounts {
		return raw, ref, nil
	}
	want := fresh
	if raw, _, state := readTombstone(s.sharedPath(hash), hash, madeBy(pub)); state == TombstoneCounts {
		want = raw
	}
	if want == nil {
		return nil, "", nil
	}
	own := s.ownPath(hash, pub)
	err = s.place(own, want)
	if errors.Is(err, fs.ErrExist) {
		if s.settled(hash, pub) != TombstoneCounts {
			err = s.replace(own, want)
		}
	}
	// What counts is what stands there now: another command with this key can
	// have been first, and then a write that failed is no failure.
	raw, ref, state := s.readOwn(hash, pub)
	if state == TombstoneCounts {
		return raw, ref, nil
	}
	if err == nil {
		err = fmt.Errorf("plane: no tombstone reads back from %s", own)
	}
	return nil, "", err
}

// settled says what stands in the own file of pub's key, and asks again for up
// to half a second while that cannot be read: without hard links another
// command with this key may be writing it.
func (s *Store) settled(hash string, pub ed25519.PublicKey) TombstoneState {
	for tries := 25; ; tries-- {
		_, _, state := s.readOwn(hash, pub)
		if state != TombstoneUnreadable || tries == 0 {
			return state
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// fillShared puts raw into the shared file where no file is at its name.
func (s *Store) fillShared(hash string, raw []byte) error {
	if err := s.place(s.sharedPath(hash), raw); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// file puts a verified tombstone for rp.Revoke, whose bytes are raw, into the
// store, and returns the payload that stands for the first of its signers.
func (s *Store) file(tomb Envelope, payload []byte, rp RevocationPayload, raw []byte) (RevocationPayload, error) {
	var errs []error
	var shared []byte
	for _, name := range s.keysInOrder() {
		pub := s.root.Keys[name]
		if !madeBy(pub)(tomb, payload) {
			continue
		}
		stands, ref, err := s.secure(rp.Revoke, pub, raw)
		switch {
		case err != nil:
			errs = append(errs, err)
			shared = raw
		case shared == nil:
			shared, rp.Ref = stands, ref
		case bytes.Equal(stands, raw):
			shared = raw
		}
	}
	if err := s.fillShared(rp.Revoke, shared); err != nil {
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return RevocationPayload{}, err
	}
	return rp, nil
}

// link is os.Link. A test takes it away.
var link = os.Link

// place puts raw at path, whole, if no file is at that name, and returns an
// fs.ErrExist otherwise. It looks at the name first, so that where a file stands
// the folder needs no room for a temporary one. Of two commands that both find
// none the link decides. On a file system without hard links the file is made
// under its name. One that is cut off there, or read before it is whole, is an
// unreadable tombstone, and a gate refuses on it.
func (s *Store) place(path string, raw []byte) error {
	if _, err := os.Lstat(path); err == nil {
		return fs.ErrExist
	}
	return s.byTemporary(raw, func(tmp string) error {
		if err := link(tmp, path); err == nil || errors.Is(err, fs.ErrExist) {
			return err
		}
		return writeSynced(path, raw)
	})
}

// replace puts raw at path, whole, in place of any file there.
func (s *Store) replace(path string, raw []byte) error {
	return s.byTemporary(raw, func(tmp string) error { return os.Rename(tmp, path) })
}

func (s *Store) byTemporary(raw []byte, put func(tmp string) error) error {
	name, err := tempRecordName()
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.dir, name)
	defer os.Remove(tmp)
	if err := writeSynced(tmp, raw); err != nil {
		return err
	}
	return put(tmp)
}
