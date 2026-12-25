package plane_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// TombstoneBy asks for one signer (§2.6, the seats): other signatures and their
// order do not change its answer. revoked is what RevokedRef answers for the
// same file, to show that the two questions differ.
func TestTombstoneByAsksForOneSigner(t *testing.T) {
	keys := newKeys(t, 3)
	owner, b, stranger := keys[0], keys[1], keys[2]
	h, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	names := func(hash string) []byte { return []byte(`{"revoke":"` + hash + `","ref":"why"}`) }
	tomb := func(signers ...testKeyFile) plane.Envelope {
		return signedBy(plane.RevocationPayloadType, names(h), signers...)
	}
	claimed := tomb(b)
	claimed.Signatures[0].KeyID = owner.KeyID
	for _, tc := range []struct {
		name          string
		env           plane.Envelope
		want, revoked bool
	}{
		{"signed by the owner", tomb(owner), true, true},
		{"signed by the owner, then B", tomb(owner, b), true, true},
		{"signed by B, then the owner", tomb(b, owner), true, true},
		{"signed by a key outside the root, then the owner", tomb(stranger, owner), true, true},
		{"signed only by B, another root key", tomb(b), false, true},
		{"signed by a key outside the root", tomb(stranger), false, false},
		{"signed by B under the owner's id", claimed, false, false},
		{"signed by nobody", tomb(), false, false},
		{"naming another hash", signedBy(plane.RevocationPayloadType, names(other), owner), false, false},
		{"another payload type", signedBy(plane.PayloadType, names(h), owner), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, owner, b)
			raw, err := json.Marshal(tc.env)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, h+".revoked.json")
			if err := os.WriteFile(file, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			wantRef := ""
			if tc.want {
				wantRef = "why"
			}
			if ref, ok := s.TombstoneBy(h, owner.KeyID); ok != tc.want || ref != wantRef {
				t.Errorf("TombstoneBy the owner = %q, %v; want %q, %v", ref, ok, wantRef, tc.want)
			}
			if _, revoked := s.RevokedRef(h); revoked != tc.revoked {
				t.Errorf("RevokedRef = %v, want %v", revoked, tc.revoked)
			}
			if _, ok := s.TombstoneBy(h, stranger.KeyID); ok {
				t.Error("found by a key the root does not hold")
			}
			if err := os.WriteFile(file, raw[:len(raw)/2], 0o644); err != nil {
				t.Fatal(err)
			}
			if _, ok := s.TombstoneBy(h, owner.KeyID); ok {
				t.Error("found in a torn file")
			}
		})
	}
	s := openAt(t, t.TempDir(), owner, b)
	if _, ok := s.TombstoneBy(h, owner.KeyID); ok {
		t.Error("found where there is no file")
	}
	if _, ok := s.TombstoneBy("../"+h, owner.KeyID); ok {
		t.Error("found for text that is not a hash")
	}
}
