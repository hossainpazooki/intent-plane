package plane_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

const unreadable = "unreadable-tombstone"

// A revocation the store cannot read is not a missing one. Before 2026-12-27
// every row but the last two resolved: the store took any error for "no
// tombstone", and a gate granted under a revoked specification.
func TestAFileAtTheTombstonesNameThatCannotBeReadRevokes(t *testing.T) {
	keys := newKeys(t, 2)
	key, stranger := keys[0], keys[1]
	put := func(raw string) func(*testing.T, string, string) {
		return func(t *testing.T, file, _ string) {
			if err := os.WriteFile(file, []byte(raw), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name    string
		make    func(t *testing.T, file, hash string)
		revoked bool
	}{
		{"a folder", func(t *testing.T, file, _ string) {
			if err := os.Mkdir(file, 0o755); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"a link without a target", func(t *testing.T, file, _ string) {
			if err := os.Symlink(file+".gone", file); err != nil {
				t.Skipf("this system makes no link here: %v", err)
			}
		}, true},
		{"an empty file", put(""), true},
		{"half an envelope", put(`{"payloadType":"application/vnd.in`), true},
		{"not an envelope", put(`[]`), true},
		{"signed by a key outside the root", func(t *testing.T, file, hash string) {
			env, err := stranger.RevocationTombstone(hash, "not yours")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(env)
			if err != nil {
				t.Fatal(err)
			}
			put(string(raw))(t, file, hash)
		}, false},
		{"no file", func(*testing.T, string, string) {}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, key)
			hash := publish(t, s, specText("plain", `}`), key)
			tc.make(t, filepath.Join(dir, hash+".revoked.json"), hash)
			ref, revoked := s.RevokedRef(hash)
			_, err := s.Resolve(hash, nil)
			var why plane.RevokedError
			if !tc.revoked {
				if revoked || ref != "" || err != nil {
					t.Fatalf("RevokedRef = %q, %v; Resolve: %v; want it to resolve", ref, revoked, err)
				}
				return
			}
			if !revoked || ref != unreadable || !errors.As(err, &why) || why.Ref != unreadable {
				t.Fatalf("RevokedRef = %q, %v; Resolve: %v; want revoked, %s", ref, revoked, err, unreadable)
			}
		})
	}
}

// Text that is not a hash names no file, whatever stands in the folder.
func TestNoTombstoneIsReadForTextThatIsNotAHash(t *testing.T) {
	dir := t.TempDir()
	s := openAt(t, filepath.Join(dir, "store"), newKeys(t, 1)[0])
	if err := os.WriteFile(filepath.Join(dir, "x.revoked.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if ref, revoked := s.RevokedRef("../x"); revoked || ref != "" {
		t.Fatalf("RevokedRef = %q, %v", ref, revoked)
	}
}
