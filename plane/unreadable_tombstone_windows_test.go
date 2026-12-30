package plane_test

import (
	"syscall"
	"testing"
)

// The case it was found by: a second handle, here of the test's own process, is
// open on a tombstone's file and shares no access to it. With one of the two
// files held the other says why; with both held the hash is revoked all the
// same, and the reason is there again once a file reads.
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
	hold := func(file string) (release func()) {
		name, err := syscall.UTF16PtrFromString(file)
		if err != nil {
			t.Fatal(err)
		}
		held, err := syscall.CreateFile(name, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return func() {
			if err := syscall.CloseHandle(held); err != nil {
				t.Fatal(err)
			}
		}
	}
	says := func(when, want string) {
		t.Helper()
		if got := answer(s, hash, nil); got != "revoked:"+want {
			t.Errorf("%s: %q, want revoked:%s", when, got, want)
		}
	}
	letShared := hold(sharedFile(dir, hash))
	says("while the shared file is held", "policy superseded")
	letOwn := hold(ownFile(dir, hash, key))
	says("while both are held", unreadable)
	letShared()
	says("while the key's own file is held", "policy superseded")
	letOwn()
	says("afterwards", "policy superseded")
}
