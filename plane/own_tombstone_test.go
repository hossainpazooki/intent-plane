package plane_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hossainpazooki/intent-plane/plane"
)

// digest is all of the public key's SHA-256, which names the key's own file.
func digest(k testKeyFile) string {
	d := sha256.Sum256(k.public)
	return hex.EncodeToString(d[:])
}

func ownFile(dir, hash string, k testKeyFile) string {
	return filepath.Join(dir, hash+".revoked."+digest(k)+".json")
}

func sharedFile(dir, hash string) string { return filepath.Join(dir, hash+".revoked.json") }

// revocation is a tombstone for hash with reason ref, signed by each key in order.
func revocation(t *testing.T, hash, ref string, keys ...testKeyFile) plane.Envelope {
	t.Helper()
	payload, err := json.Marshal(plane.RevocationPayload{Revoke: hash, Ref: ref})
	if err != nil {
		t.Fatal(err)
	}
	return signedBy(plane.RevocationPayloadType, payload, keys...)
}

func bytesOf(t *testing.T, env plane.Envelope) []byte {
	t.Helper()
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// oldCommand writes a tombstone as a command of v0.1.1 does: over the shared
// file, in place.
func oldCommand(t *testing.T, dir, hash, ref string, k testKeyFile) []byte {
	t.Helper()
	raw := bytesOf(t, revocation(t, hash, ref, k))
	put(t, sharedFile(dir, hash), raw)
	return raw
}

func put(t *testing.T, file string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(file, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// have reads a file; one that is not there is the empty text.
func have(file string) string {
	raw, _ := os.ReadFile(file)
	return string(raw)
}

func remove(t *testing.T, file string) {
	t.Helper()
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
}

func revoke(t *testing.T, s *plane.Store, env plane.Envelope) plane.RevocationPayload {
	t.Helper()
	rp, err := s.Revoke(env)
	if err != nil {
		t.Fatal(err)
	}
	return rp
}

// A specification that two keys revoked stays revoked at a gate that holds only
// one of them, whichever came last, by today's commands and by an older one.
func TestAKeysRevocationOutlivesAnothers(t *testing.T) {
	keys := newKeys(t, 3)
	ap, a, b := keys[0], keys[1], keys[2]
	for name, second := range map[string]func(t *testing.T, dir string, s *plane.Store, hash string){
		"b revokes with today's command": func(t *testing.T, _ string, s *plane.Store, hash string) {
			revoke(t, s, revocation(t, hash, "by b", b))
		},
		"b revokes with an older command": func(t *testing.T, dir string, _ *plane.Store, hash string) {
			oldCommand(t, dir, hash, "by b", b)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, ap, a, b)
			hash := publish(t, s, specText("plain", `}`), ap)
			revoke(t, s, revocation(t, hash, "by a", a))
			own := have(ownFile(dir, hash, a))
			second(t, dir, s, hash)
			if got := answer(openAt(t, dir, ap, a), hash, nil); got != "revoked:by a" {
				t.Errorf("a gate that does not hold b answers %q, want revoked by a", got)
			}
			if got := answer(openAt(t, dir, ap, b), hash, nil); got != "revoked:by b" {
				t.Errorf("a gate that does not hold a answers %q, want revoked by b", got)
			}
			if own == "" || have(ownFile(dir, hash, a)) != own {
				t.Error("a's own file is not there, or b's command changed it")
			}
		})
	}
}

// A tombstone that two keys signed counts for each of them, also where a third
// key's stands in the shared file already.
func TestARevocationIsFiledForEveryKeyThatSignedIt(t *testing.T) {
	keys := newKeys(t, 5)
	ap, a, b, c, stranger := keys[0], keys[1], keys[2], keys[3], keys[4]
	dir := t.TempDir()
	s := openAt(t, dir, ap, a, b, c)
	hash := publish(t, s, specText("plain", `}`), ap)
	revoke(t, s, revocation(t, hash, "by c", c))
	both := revocation(t, hash, "by a and b", stranger, a, b)
	both.Signatures[2].KeyID = "some other name" // b's: who signed is asked of the key, not of the id
	revoke(t, s, both)
	for name, k := range map[string]testKeyFile{"a": a, "b": b} {
		if got := answer(openAt(t, dir, ap, k), hash, nil); got != "revoked:by a and b" {
			t.Errorf("a gate that holds %s alone of the three answers %q", name, got)
		}
		if have(ownFile(dir, hash, k)) != string(bytesOf(t, both)) {
			t.Errorf("%s's own file is not the tombstone as it was signed", name)
		}
	}
	if have(ownFile(dir, hash, stranger)) != "" {
		t.Error("a file was written for a key that the trust root does not hold")
	}
	if got := answer(s, hash, nil); got != "revoked:by c" {
		t.Errorf("the shared file's reference comes first: got %q", got)
	}
}

// Two keys sign one tombstone, and one of them had revoked before. The other
// got the new one, so the shared file gets it too; and Revoke returns what
// stands for the first signer in the order of the keys' sha256.
func TestATombstoneOfTwoSignersOneOfWhomRevokedBefore(t *testing.T) {
	keys := newKeys(t, 3)
	ap, first, second := keys[0], keys[1], keys[2]
	if digest(first) > digest(second) {
		first, second = second, first
	}
	for name, tc := range map[string]struct {
		before testKeyFile
		ref    string
	}{"the first in order": {first, "earlier"}, "the second": {second, "both"}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, ap, first, second)
			hash := publish(t, s, specText("plain", `}`), ap)
			revoke(t, s, revocation(t, hash, "earlier", tc.before))
			remove(t, sharedFile(dir, hash))
			both := revocation(t, hash, "both", second, first)
			if rp := revoke(t, s, both); rp.Ref != tc.ref {
				t.Errorf("Revoke returns %q, want %q", rp.Ref, tc.ref)
			}
			if have(sharedFile(dir, hash)) != string(bytesOf(t, both)) {
				t.Error("the shared file does not hold the new tombstone")
			}
		})
	}
}

// A write that says it went well and left nothing is an error: what counts is
// what the own file holds afterwards.
func TestARevocationThatDoesNotReadBackIsAnError(t *testing.T) {
	keys := newKeys(t, 2)
	ap, a := keys[0], keys[1]
	dir := t.TempDir()
	s := openAt(t, dir, ap, a)
	hash := publish(t, s, specText("plain", `}`), ap)
	plane.LinkForTest(t, func(string, string) error { return nil })
	if rp, err := s.Revoke(revocation(t, hash, "why", a)); err == nil {
		t.Errorf("Revoke = %+v with nothing in the own file", rp)
	}
}

// One file that cannot be written is an error, and the others are written all
// the same. When the obstacle is gone, the same command mends it.
func TestAFailedWriteIsAnErrorAndTheOthersAreTried(t *testing.T) {
	keys := newKeys(t, 3)
	ap, a, b := keys[0], keys[1], keys[2]
	dir := t.TempDir()
	s := openAt(t, dir, ap, a, b)
	hash := publish(t, s, specText("plain", `}`), ap)
	if err := os.Mkdir(ownFile(dir, hash, a), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(ownFile(dir, hash, a), "x"), nil)
	both := revocation(t, hash, "why", a, b)
	if _, err := s.Revoke(both); err == nil || !strings.Contains(err.Error(), digest(a)) {
		t.Fatalf("err = %v, want one that names a's own file", err)
	}
	want := string(bytesOf(t, both))
	if have(ownFile(dir, hash, b)) != want || have(sharedFile(dir, hash)) != want {
		t.Error("b's own file or the shared one was not written")
	}
	remove(t, filepath.Join(ownFile(dir, hash, a), "x"))
	remove(t, ownFile(dir, hash, a))
	if rp := revoke(t, s, both); rp.Ref != "why" || have(ownFile(dir, hash, a)) != want {
		t.Errorf("the second try: %+v, and a's own file holds %q", rp, have(ownFile(dir, hash, a)))
	}
	noStray(t, dir)
}

// A key's own file keeps the tombstone that it has, and Revoke says which one
// that is. The shared file is an older command's to change, with the reason that
// the gate gives.
func TestALaterRevocationKeepsTheOneInTheOwnFile(t *testing.T) {
	keys := newKeys(t, 2)
	ap, a := keys[0], keys[1]
	for name, first := range map[string]func(t *testing.T, dir string, s *plane.Store, hash string) string{
		"given with today's command": func(t *testing.T, dir string, s *plane.Store, hash string) string {
			revoke(t, s, revocation(t, hash, "the first reason", a))
			return string(bytesOf(t, revocation(t, hash, "the first reason", a)))
		},
		"given with an older command, in the shared file alone": func(t *testing.T, dir string, _ *plane.Store, hash string) string {
			return string(oldCommand(t, dir, hash, "the first reason", a))
		},
		"in the shared file alone, and its signature states another key id": func(t *testing.T, dir string, _ *plane.Store, hash string) string {
			renamed := a
			renamed.KeyID = "some other name"
			return string(oldCommand(t, dir, hash, "the first reason", renamed))
		},
		"in the shared file, and the own file is torn": func(t *testing.T, dir string, _ *plane.Store, hash string) string {
			put(t, ownFile(dir, hash, a), []byte(`{"payl`))
			return string(oldCommand(t, dir, hash, "the first reason", a))
		},
		"in the shared file, and the own file names another hash": func(t *testing.T, dir string, _ *plane.Store, hash string) string {
			put(t, ownFile(dir, hash, a), bytesOf(t, revocation(t, strings.Repeat("e", 64), "why", a)))
			return string(oldCommand(t, dir, hash, "the first reason", a))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, ap, a)
			hash := publish(t, s, specText("plain", `}`), ap)
			want := first(t, dir, s, hash)
			if rp := revoke(t, s, revocation(t, hash, "a second reason", a)); rp.Ref != "the first reason" || rp.Revoke != hash {
				t.Errorf("Revoke = %+v, want the reason that stands", rp)
			}
			if have(ownFile(dir, hash, a)) != want || have(sharedFile(dir, hash)) != want {
				t.Error("a file does not hold the first tombstone, byte for byte")
			}
			older := oldCommand(t, dir, hash, "by an older command", a)
			if rp := revoke(t, s, revocation(t, hash, "a third reason", a)); rp.Ref != "the first reason" {
				t.Errorf("after an older command: Revoke = %+v, want the reason in the own file", rp)
			}
			if have(ownFile(dir, hash, a)) != want || have(sharedFile(dir, hash)) != string(older) {
				t.Error("after an older command: a file was changed")
			}
			if got := answer(s, hash, nil); got != "revoked:by an older command" {
				t.Errorf("the shared file's reference comes first: got %q", got)
			}
			remove(t, sharedFile(dir, hash))
			if got := answer(s, hash, nil); got != "revoked:the first reason" {
				t.Errorf("by the own file alone: %q", got)
			}
		})
	}
}

// The reference given does not change from one question to the next: the shared
// file's, then the first own file's in the order of the keys' sha256. The trust
// root names the keys in the opposite order.
func TestTheReferenceGivenIsAlwaysTheSame(t *testing.T) {
	keys := newKeys(t, 9)
	ap, signers := keys[0], keys[1:]
	slices.SortFunc(signers, func(x, y testKeyFile) int { return strings.Compare(digest(x), digest(y)) })
	for i := range signers {
		signers[i].KeyID = string(rune('z' - i))
	}
	dir := t.TempDir()
	s := openAt(t, dir, keys...)
	hash := publish(t, s, specText("plain", `}`), ap)
	for _, k := range slices.Backward(signers) {
		revoke(t, s, revocation(t, hash, "by "+digest(k), k))
	}
	say := func(want string) {
		t.Helper()
		for range 100 {
			if ref, _ := s.RevokedRef(hash); ref != want {
				t.Fatalf("RevokedRef = %q, want %q", ref, want)
			}
			if ref, _, ok := s.TombstoneOf(hash); !ok || ref != want {
				t.Fatalf("TombstoneOf = %q, %v; want %q", ref, ok, want)
			}
		}
	}
	say("by " + digest(signers[len(signers)-1]))
	remove(t, sharedFile(dir, hash))
	say("by " + digest(signers[0]))
	remove(t, ownFile(dir, hash, signers[0]))
	say("by " + digest(signers[1]))
}

// What a file at a key's own name says to a gate that holds the key, and to one
// that does not.
func TestWhatStandsAtAKeysOwnName(t *testing.T) {
	keys := newKeys(t, 3)
	ap, a, b := keys[0], keys[1], keys[2]
	other := strings.Repeat("e", 64)
	underAnotherName := func(t *testing.T, hash string) []byte {
		env := revocation(t, hash, "why", a)
		env.Signatures[0].KeyID = "some other name"
		return bytesOf(t, env)
	}
	for _, tc := range []struct {
		name string
		make func(t *testing.T, hash string) []byte // nil makes a folder
		want string
	}{
		{"a's tombstone", func(t *testing.T, hash string) []byte { return bytesOf(t, revocation(t, hash, "why", a)) }, "revoked:why"},
		{"a's tombstone, its signature states another key id", underAnotherName, "revoked:why"},
		{"signed by b, then a", func(t *testing.T, hash string) []byte { return bytesOf(t, revocation(t, hash, "why", b, a)) }, "revoked:why"},
		{"a folder", nil, "revoked:" + unreadable},
		{"an empty file", func(*testing.T, string) []byte { return []byte{} }, "revoked:" + unreadable},
		{"half a tombstone", func(t *testing.T, hash string) []byte {
			raw := bytesOf(t, revocation(t, hash, "why", a))
			return raw[:len(raw)/2]
		}, "revoked:" + unreadable},
		{"b's tombstone", func(t *testing.T, hash string) []byte { return bytesOf(t, revocation(t, hash, "why", b)) }, "resolves from store"},
		{"b's tombstone that states a's key id", func(t *testing.T, hash string) []byte {
			env := revocation(t, hash, "why", b)
			env.Signatures[0].KeyID = a.KeyID
			return bytesOf(t, env)
		}, "resolves from store"},
		{"a's tombstone for another hash", func(t *testing.T, _ string) []byte { return bytesOf(t, revocation(t, other, "why", a)) }, "resolves from store"},
		{"a's signature on another payload type", func(t *testing.T, hash string) []byte {
			return bytesOf(t, signedBy(plane.PayloadType, []byte(`{"revoke":"`+hash+`","ref":"why"}`), a))
		}, "resolves from store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, ap, a, b)
			hash := publish(t, s, specText("plain", `}`), ap)
			if tc.make == nil {
				if err := os.Mkdir(ownFile(dir, hash, a), 0o755); err != nil {
					t.Fatal(err)
				}
			} else {
				put(t, ownFile(dir, hash, a), tc.make(t, hash))
			}
			if got := answer(s, hash, nil); got != tc.want {
				t.Errorf("a gate that holds a: %q, want %q", got, tc.want)
			}
			if got := answer(openAt(t, dir, ap, b), hash, nil); got != "resolves from store" {
				t.Errorf("a gate that does not hold a: %q", got)
			}
			if _, _, found := s.TombstoneOf(hash); found != (tc.want == "revoked:why") {
				t.Errorf("TombstoneOf finds one: %v", found)
			}
			if _, found := s.TombstoneBy(hash, a.KeyID); found != (tc.want == "revoked:why") {
				t.Errorf("TombstoneBy a finds one: %v", found)
			}
			// a revokes: what stood there and is no tombstone of a's is replaced, but for a folder.
			if tc.make == nil {
				return
			}
			revoke(t, s, revocation(t, hash, "now", a))
			want := "revoked:now"
			if tc.want == "revoked:why" {
				want = tc.want
			}
			remove(t, sharedFile(dir, hash))
			if got := answer(s, hash, nil); got != want {
				t.Errorf("after a revoked, by its own file: %q, want %q", got, want)
			}
		})
	}
}

// A verified reason is given before "unreadable", whichever file it is in.
func TestAReadableReasonComesBeforeAnUnreadableFile(t *testing.T) {
	keys := newKeys(t, 3)
	ap, a, b := keys[0], keys[1], keys[2]
	dir := t.TempDir()
	s := openAt(t, dir, ap, a, b)
	hash := publish(t, s, specText("plain", `}`), ap)
	put(t, sharedFile(dir, hash), []byte(`{`))
	put(t, ownFile(dir, hash, a), []byte(`{`))
	if got := answer(s, hash, nil); got != "revoked:"+unreadable {
		t.Errorf("two torn files: %q", got)
	}
	// Either key's file is torn once, so once it is the first that is read.
	for _, torn := range [][2]testKeyFile{{a, b}, {b, a}} {
		put(t, ownFile(dir, hash, torn[0]), []byte(`{`))
		put(t, ownFile(dir, hash, torn[1]), bytesOf(t, revocation(t, hash, "by one of them", torn[1])))
		if got := answer(s, hash, nil); got != "revoked:by one of them" {
			t.Errorf("with one own file whole: %q", got)
		}
	}
}

// Whatever stands in the shared file stays; where nothing does, a command that
// finds the key's own file whole puts the same bytes there, for older gates.
func TestTheSharedFileIsFilledOnlyWhereNothingStands(t *testing.T) {
	keys := newKeys(t, 4)
	ap, a, b, stranger := keys[0], keys[1], keys[2], keys[3]
	dir := t.TempDir()
	s := openAt(t, dir, ap, a, b)
	for name, raw := range map[string]func(hash string) []byte{
		"b's tombstone":               func(hash string) []byte { return bytesOf(t, revocation(t, hash, "by b", b)) },
		"one by a key it cannot know": func(hash string) []byte { return bytesOf(t, revocation(t, hash, "not yours", stranger)) },
		"half a file":                 func(string) []byte { return []byte(`{"payl`) },
		"an empty file":               func(string) []byte { return []byte{} },
	} {
		hash := publish(t, s, specText(strings.ReplaceAll(name, "'", ""), `}`), ap)
		before := raw(hash)
		put(t, sharedFile(dir, hash), before)
		revoke(t, s, revocation(t, hash, "by a", a))
		if have(sharedFile(dir, hash)) != string(before) {
			t.Errorf("%s: the shared file was changed", name)
		}
		if got := answer(openAt(t, dir, ap, a), hash, nil); got != "revoked:by a" {
			t.Errorf("%s: a gate that holds a alone answers %q", name, got)
		}
	}

	hash := publish(t, s, specText("cut off", `}`), ap)
	first := bytesOf(t, revocation(t, hash, "the first reason", a))
	put(t, ownFile(dir, hash, a), first)
	revoke(t, s, revocation(t, hash, "a second reason", a))
	if have(sharedFile(dir, hash)) != string(first) {
		t.Errorf("the shared file holds %q, want what stands in the own file", have(sharedFile(dir, hash)))
	}
}

// The two files are two files: an older command writes the shared one in place,
// and a second name of the own file would take that along.
func TestTheOwnFileIsNoSecondNameOfTheSharedOne(t *testing.T) {
	keys := newKeys(t, 2)
	ap, a := keys[0], keys[1]
	dir := t.TempDir()
	s := openAt(t, dir, ap, a)
	hash := publish(t, s, specText("plain", `}`), ap)
	revoke(t, s, revocation(t, hash, "why", a))
	own, err := os.Stat(ownFile(dir, hash, a))
	if err != nil {
		t.Fatal(err)
	}
	shared, err := os.Stat(sharedFile(dir, hash))
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(own, shared) {
		t.Error("both names are one file")
	}
	put(t, sharedFile(dir, hash), nil)
	if got := answer(s, hash, nil); got != "revoked:why" {
		t.Errorf("with the shared file emptied: %q", got)
	}
}

// Many commands with one key at the same moment, each with a reason of its own:
// one reason stands, and every command that ended well says that one.
func TestOneKeyAtTheSameMoment(t *testing.T) {
	t.Run("with hard links", oneKeyAtTheSameMoment)
	t.Run("without", func(t *testing.T) {
		plane.WithoutHardLinksForTest(t)
		oneKeyAtTheSameMoment(t)
	})
}

func oneKeyAtTheSameMoment(t *testing.T) {
	keys := newKeys(t, 2)
	ap, a := keys[0], keys[1]
	dir := t.TempDir()
	s := openAt(t, dir, ap, a)
	for round := range 20 {
		hash := publish(t, s, specText("round"+strings.Repeat("x", round), `}`), ap)
		said := make([]string, 8)
		var start, done sync.WaitGroup
		start.Add(1)
		for i := range said {
			env := revocation(t, hash, "reason "+string(rune('a'+i)), a)
			done.Add(1)
			go func() {
				defer done.Done()
				start.Wait()
				rp, err := s.Revoke(env)
				if err != nil {
					t.Errorf("round %d: %v", round, err)
				}
				said[i] = rp.Ref
			}()
		}
		start.Done()
		done.Wait()
		remove(t, sharedFile(dir, hash))
		stands, revoked := s.RevokedRef(hash)
		if !revoked || slices.ContainsFunc(said, func(ref string) bool { return ref != stands }) {
			t.Fatalf("round %d: %q stands (%v), and the commands said %q", round, stands, revoked, said)
		}
	}
	noStray(t, dir)
}

// Without hard links an own file can be seen half written. A command that meets
// one waits for it, and what the other command wrote stands.
func TestAHalfWrittenOwnFileIsWaitedFor(t *testing.T) {
	keys := newKeys(t, 2)
	ap, a := keys[0], keys[1]
	dir := t.TempDir()
	s := openAt(t, dir, ap, a)
	hash := publish(t, s, specText("plain", `}`), ap)
	whole := bytesOf(t, revocation(t, hash, "the first reason", a))
	other, err := os.Create(ownFile(dir, hash, a))
	if err != nil {
		t.Fatal(err)
	}
	other.Write(whole[:len(whole)/2])
	done := make(chan error)
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, err := other.Write(whole[len(whole)/2:])
		done <- errors.Join(err, other.Close())
	}()
	rp := revoke(t, s, revocation(t, hash, "a second reason", a))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if rp.Ref != "the first reason" || have(ownFile(dir, hash, a)) != string(whole) || have(sharedFile(dir, hash)) != string(whole) {
		t.Errorf("Revoke = %+v, and the files do not both hold the first tombstone", rp)
	}
}

// On a file system without hard links a tombstone is filed all the same, in
// both files; what stands is not replaced, and a torn own file is.
func TestRevokeOnAFileSystemWithoutHardLinks(t *testing.T) {
	plane.WithoutHardLinksForTest(t)
	keys := newKeys(t, 3)
	ap, a, b := keys[0], keys[1], keys[2]
	dir := t.TempDir()
	s := openAt(t, dir, ap, a, b)
	hash := publish(t, s, specText("plain", `}`), ap)
	put(t, ownFile(dir, hash, b), []byte(`{"payl`))
	revoke(t, s, revocation(t, hash, "by a", a))
	first := have(sharedFile(dir, hash))
	revoke(t, s, revocation(t, hash, "by b", b))
	if first == "" || have(sharedFile(dir, hash)) != first {
		t.Error("the shared file was not written, or b's took its place")
	}
	if rp := revoke(t, s, revocation(t, hash, "again", a)); rp.Ref != "by a" {
		t.Errorf("a's second revocation: the reason that stands is %q", rp.Ref)
	}
	for name, k := range map[string]testKeyFile{"by a": a, "by b": b} {
		if got := answer(openAt(t, dir, ap, k), hash, nil); got != "revoked:"+name {
			t.Errorf("a gate that holds that key alone answers %q, want %s", got, name)
		}
	}
	noStray(t, dir)
}
