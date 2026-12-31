package plane_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hossainpazooki/intent-plane/plane"
)

// The file that all keys share (§2.6): when it is written, and whose tombstone
// it is said to hold.

// Where every file stands already nothing is written, not even a temporary
// file, whatever it is that stands at the shared name. The folder's own time
// says so on every system.
func TestNothingIsWrittenWhereEveryFileStands(t *testing.T) {
	keys := newKeys(t, 3)
	ap, a, b := keys[0], keys[1], keys[2]
	for name, stands := range map[string]func(t *testing.T, dir, hash string){
		"the key's own tombstone": func(*testing.T, string, string) {},
		"another key's tombstone": func(t *testing.T, dir, hash string) { oldCommand(t, dir, hash, "by b", b) },
		"a torn file":             func(t *testing.T, dir, hash string) { put(t, sharedFile(dir, hash), []byte(`{"payl`)) },
		"an empty file":           func(t *testing.T, dir, hash string) { put(t, sharedFile(dir, hash), nil) },
		"a folder": func(t *testing.T, dir, hash string) {
			remove(t, sharedFile(dir, hash))
			if err := os.Mkdir(sharedFile(dir, hash), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, ap, a, b)
			hash := publish(t, s, specText("plain", `}`), ap)
			revoke(t, s, revocation(t, hash, "the first reason", a))
			stands(t, dir, hash)
			own, shared := have(ownFile(dir, hash, a)), have(sharedFile(dir, hash))
			for command, run := range map[string]func() (ref string, err error){
				"Revoke": func() (string, error) {
					rp, err := s.Revoke(revocation(t, hash, "a second reason", a))
					return rp.Ref, err
				},
				"KeepTombstone": func() (string, error) {
					ref, _, err := s.KeepTombstone(hash, a.KeyID)
					return ref, err
				},
			} {
				before := time.Unix(1_000_000_000, 0)
				if err := os.Chtimes(dir, before, before); err != nil {
					t.Fatal(err)
				}
				if ref, err := run(); err != nil || ref != "the first reason" {
					t.Errorf("%s = %q, %v; want the reason that stands", command, ref, err)
				}
				info, err := os.Stat(dir)
				if err != nil {
					t.Fatal(err)
				}
				if !info.ModTime().Equal(before) {
					t.Errorf("%s made or took away a file in the store", command)
				}
			}
			if have(ownFile(dir, hash, a)) != own || have(sharedFile(dir, hash)) != shared {
				t.Error("a file was changed")
			}
		})
	}
}

// Another key's command takes the shared name after this one looked at it and
// found nothing. The write decides then, not the look: the other's stays.
func TestTheSharedNameIsTakenAfterTheLook(t *testing.T) {
	keys := newKeys(t, 3)
	ap, a, b := keys[0], keys[1], keys[2]
	for name, link := range map[string]func(from, to string) error{
		"with hard links": os.Link,
		"without":         func(string, string) error { return errors.New("operation not supported") },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, ap, a, b)
			hash := publish(t, s, specText("plain", `}`), ap)
			var byB string
			plane.LinkForTest(t, func(from, to string) error {
				if to == sharedFile(dir, hash) {
					byB = string(oldCommand(t, dir, hash, "by b", b))
				}
				return link(from, to)
			})
			revoke(t, s, revocation(t, hash, "by a", a))
			if byB == "" || have(sharedFile(dir, hash)) != byB {
				t.Error("the shared file was not filled by a link that fails where the name is taken")
			}
			if got := answer(openAt(t, dir, ap, a), hash, nil); got != "revoked:by a" {
				t.Errorf("a gate that holds a alone answers %q", got)
			}
			noStray(t, dir)
		})
	}
}

// A shared file that cannot be written is an error, on every system: the store
// is out of reach when its turn comes. The own file stands by then.
func TestASharedFileThatCannotBeWrittenIsAnError(t *testing.T) {
	keys := newKeys(t, 2)
	ap, a := keys[0], keys[1]
	for name, run := range map[string]func(s *plane.Store, hash string) error{
		"Revoke": func(s *plane.Store, hash string) error {
			_, err := s.Revoke(revocation(t, hash, "again", a))
			return err
		},
		"KeepTombstone": func(s *plane.Store, hash string) error {
			_, _, err := s.KeepTombstone(hash, a.KeyID)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			// The store is opened by a path from the folder that the test is in, and
			// is not there from another one.
			here, elsewhere := t.TempDir(), t.TempDir()
			t.Chdir(here)
			s := openAt(t, "store", ap, a)
			hash := publish(t, s, specText("plain", `}`), ap)
			put(t, ownFile("store", hash, a), bytesOf(t, revocation(t, hash, "why", a)))
			plane.LinkForTest(t, func(_, to string) error {
				if to == sharedFile("store", hash) {
					t.Chdir(elsewhere)
				}
				return errors.New("out of reach")
			})
			if err := run(s, hash); err == nil || !strings.Contains(err.Error(), sharedFile("store", hash)) {
				t.Errorf("err = %v, want one that names the shared file", err)
			}
			t.Chdir(here)
			if have(sharedFile("store", hash)) != "" || have(ownFile("store", hash, a)) == "" {
				t.Error("the shared file is there, or the own file is not, so this tests nothing")
			}
		})
	}
}

// Whose tombstone the shared file holds is asked of the key that signed, as in
// the keys' own files, and not of the key id that the signature states.
func TestTheSharedFilesSignerIsAskedByTheKey(t *testing.T) {
	keys := newKeys(t, 3)
	a, b, stranger := keys[0], keys[1], keys[2]
	as := func(k testKeyFile, keyid string) testKeyFile {
		k.KeyID = keyid
		return k
	}
	second := as(a, "a's second id")
	hash := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name    string
		signers []testKeyFile
		want    plane.TombstoneState
	}{
		{"a, under one of its ids", []testKeyFile{a}, plane.TombstoneCounts},
		{"a, under the other", []testKeyFile{second}, plane.TombstoneCounts},
		{"a, under an id that the trust root does not hold", []testKeyFile{as(a, "nobody")}, plane.TombstoneCounts},
		{"b, then a under b's id", []testKeyFile{b, as(a, b.KeyID)}, plane.TombstoneCounts},
		{"b", []testKeyFile{b}, plane.TombstoneOther},
		{"b, under a's id", []testKeyFile{as(b, a.KeyID)}, plane.TombstoneOther},
		{"a key that the trust root does not hold", []testKeyFile{stranger}, plane.TombstoneOther},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, a, second, b)
			put(t, sharedFile(dir, hash), bytesOf(t, revocation(t, hash, "why", tc.signers...)))
			for _, keyid := range []string{a.KeyID, second.KeyID} {
				ref, state := s.SharedTombstoneBy(hash, keyid)
				if state != tc.want || (ref == "why") != (tc.want == plane.TombstoneCounts) {
					t.Errorf("SharedTombstoneBy %s = %q, %v; want %v", keyid, ref, state, tc.want)
				}
				if _, ok := s.TombstoneBy(hash, keyid); ok != (tc.want == plane.TombstoneCounts) {
					t.Errorf("TombstoneBy %s finds one: %v; want %v", keyid, ok, !ok)
				}
			}
			if _, state := s.SharedTombstoneBy(hash, stranger.KeyID); state == plane.TombstoneCounts {
				t.Error("found by a key that the trust root does not hold")
			}
		})
	}
}
