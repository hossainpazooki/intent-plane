package plane_test

import (
	"path/filepath"
	"syscall"
	"testing"
)

// The case it was found by: a second handle, here of the test's own process, is
// open on the tombstone's file and shares no access to it. The tombstone counts
// again once the file reads.
func TestATombstoneHeldByAnotherProgramRevokes(t *testing.T) {
	key := newKeys(t, 1)[0]
	dir := t.TempDir()
	s := openAt(t, dir, key)
	hash := publish(t, s, specText("plain", `}`), key)
	env, err := key.RevocationTombstone(hash, "policy superseded")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revoke(env); err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(filepath.Join(dir, hash+".revoked.json"))
	if err != nil {
		t.Fatal(err)
	}
	held, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	ref, revoked := s.RevokedRef(hash)
	_, resolves := s.Resolve(hash, nil)
	if err := syscall.CloseHandle(held); err != nil {
		t.Fatal(err)
	}
	if !revoked || ref != unreadable || resolves == nil {
		t.Errorf("while it is held: RevokedRef = %q, %v; Resolve: %v", ref, revoked, resolves)
	}
	if ref, revoked := s.RevokedRef(hash); !revoked || ref != "policy superseded" {
		t.Errorf("afterwards: RevokedRef = %q, %v", ref, revoked)
	}
}
