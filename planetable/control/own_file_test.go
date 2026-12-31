package main_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/authority"
)

// ownFile is the name of key's own file for a revocation of hash.
func (d desk) ownFile(hash string, key authority.KeyFile) string {
	d.t.Helper()
	pub, err := base64.StdEncoding.DecodeString(key.Public)
	if err != nil {
		d.t.Fatal(err)
	}
	sum := sha256.Sum256(pub)
	return filepath.Join("store", hash+".revoked."+hex.EncodeToString(sum[:])+".json")
}

// there reads a file of the desk; one that is not there is the empty text.
func (d desk) there(name string) string {
	raw, _ := os.ReadFile(d.path(name))
	return string(raw)
}

func (d desk) gone(name string) (raw []byte) {
	d.t.Helper()
	raw = []byte(d.read(name))
	if err := os.Remove(d.path(name)); err != nil {
		d.t.Fatal(err)
	}
	return raw
}

func envelopeFile(hash string) string { return filepath.Join("store", hash+".env.json") }

func (d desk) revokeArgs(key, hash, ref string) []string {
	return []string{"revoke", "-key", d.path(key), "-root", d.path("root.json"), "-store", d.path("store"), "-hash", hash, "-ref", ref}
}

func (d desk) revoke(key, hash, ref string) (string, bool) {
	d.t.Helper()
	return d.run(d.revokeArgs(key, hash, ref)...)
}

func (d desk) answers(store *plane.Store, hash, want string) {
	d.t.Helper()
	got := "resolves"
	if _, err := store.Resolve(hash, nil); err != nil {
		got = err.Error()
	}
	if got != want {
		d.t.Errorf("the gate answers %q, want %q", got, want)
	}
}

const (
	revokeFirst = "revoke this hash with the owner's key (control revoke) and repeat the stop; do not put the specification back first"
	olderGate   = "a gate of v0.1.1 or earlier reads that file alone"
	keeps       = `its own file keeps the earlier revocation (ref "the first reason"), and the new one was not filed`
	sharedAlone = "the owner's tombstone stands in the shared file alone, where an older command can replace it"
)

// The fault this is for: another key revokes after the owner's stop, and a gate
// that does not hold that key goes on refusing.
func TestAStopOutlivesAnotherKeysRevocation(t *testing.T) {
	for name, byB := range map[string]func(d desk, hash string){
		"by today's command": func(d desk, hash string) {
			if out, ok := d.revoke("b.json", hash, "b's reason"); !ok {
				d.t.Fatal(out)
			}
		},
		"by an older command": func(d desk, hash string) { d.revokedEarlier(d.b, hash, "b's reason") },
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			withoutB := d.under("owner.root", d.owner)
			hash := d.publish(d.spec("one", 1))
			address := d.file(hash)
			if out, ok := d.stop("owner.json"); !ok {
				t.Fatal(out)
			}
			byB(d, hash)
			d.answers(withoutB, hash, "plane: spec revoked: "+address)
			if out, ok := d.stop("owner.json"); !ok || !strings.Contains(out, "already revoked by the owner "+hash) {
				t.Errorf("a second stop: ok = %v\n%s", ok, out)
			}
			d.answers(withoutB, hash, "plane: spec revoked: "+address)
		})
	}
}

// The specification is gone from the store. Where the owner's signed revocation
// stands in the shared file, the stop puts it into the owner's own file as it
// is and signs nothing; and that file alone then holds.
func TestStopKeepsTheOwnersEarlierRevocationWhereTheSpecificationIsGone(t *testing.T) {
	d := newDesk(t)
	hash := d.publish(d.spec("one", 1))
	d.file(hash)
	signed := d.revokedEarlier(d.owner, hash, "limit too high, call of 3 December")
	envelope := d.gone(envelopeFile(hash))

	out, ok := d.stop("owner.json")
	if !ok || !strings.Contains(out, "kept the owner's earlier revocation of "+hash+` in its own file (ref "limit too high, call of 3 December")`) {
		t.Errorf("ok = %v:\n%s", ok, out)
	}
	if d.there(d.ownFile(hash, d.owner)) != signed || d.there(tombstoneFile(hash)) != signed {
		t.Error("the owner's own file and the shared one do not both hold the earlier signed bytes")
	}
	d.gone(tombstoneFile(hash))
	d.write(envelopeFile(hash), envelope)
	d.answers(d.store, hash, "plane: spec revoked: limit too high, call of 3 December")
}

// The specification is gone and so is the owner's revocation: another key's
// older command took its place. The stop ends with an error and says what to
// do, and in that order the specification never resolves again.
func TestStopSaysWhatToDoWhereNothingByTheOwnerIsLeft(t *testing.T) {
	d := newDesk(t)
	withoutB := d.under("owner.root", d.owner)
	hash, kept, torn := d.publish(d.spec("one", 1)), d.publish(d.spec("two", 1)), d.publish(d.spec("three", 1))
	d.file(hash, kept, torn)
	d.revokedEarlier(d.owner, kept, "by the owner")
	byB := d.revokedEarlier(d.b, hash, "b's reason")
	envelope := d.gone(envelopeFile(hash))
	d.gone(envelopeFile(kept))
	d.gone(envelopeFile(torn))
	d.write(d.ownFile(torn, d.owner), []byte("{"))

	out, ok := d.stop("owner.json")
	if ok || !strings.Contains(out, "not secured: "+hash+": no tombstone by the record's owner is found; "+revokeFirst) ||
		!strings.Contains(out, "not secured: "+torn+": what stands in the owner's own file cannot be read; "+revokeFirst) ||
		!strings.Contains(out, "control: stop: not secured: "+hash+", "+torn+"\n") {
		t.Errorf("ok = %v:\n%s", ok, out)
	}
	if d.there(d.ownFile(hash, d.owner)) != "" || d.there(tombstoneFile(hash)) != byB || d.there(tombstoneFile(torn)) != "" {
		t.Error("the stop wrote something for a hash that the store cannot show")
	}
	if d.there(d.ownFile(kept, d.owner)) == "" {
		t.Error("the other hash's revocation was not kept in the owner's own file")
	}

	for _, h := range []string{hash, torn} {
		if out, ok := d.revoke("owner.json", h, "by its hash"); !ok {
			t.Fatal(out)
		}
	}
	if out, ok := d.stop("owner.json"); !ok {
		t.Errorf("the stop after the revocation:\n%s", out)
	}
	d.write(envelopeFile(hash), envelope)
	d.answers(withoutB, hash, "plane: spec revoked: by its hash")
}

// The owner's own file cannot be written: a folder stands at its name. The stop
// goes on with the rest, does not exit zero, and mends it when the folder is
// gone.
func TestStopFailsWhereTheOwnersOwnFileCannotBeWritten(t *testing.T) {
	d := newDesk(t)
	h1, h2 := d.publish(d.spec("one", 1)), d.publish(d.spec("two", 1))
	address := d.file(h1, h2)
	signed := d.revokedEarlier(d.owner, h1, "earlier")
	folder := d.path(d.ownFile(h1, d.owner))
	if err := os.MkdirAll(filepath.Join(folder, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, ok := d.stop("owner.json")
	if ok || !strings.Contains(out, "control: stop: "+h1+": ") || !strings.Contains(out, "control: stop: not secured: "+h1+"\n") ||
		!strings.Contains(out, "what stands in the owner's own file cannot be read") || !strings.Contains(out, someOwn+h1+"\n") {
		t.Errorf("ok = %v:\n%s", ok, out)
	}
	if ref, _ := d.store.RevokedRef(h2); ref != address {
		t.Errorf("the other specification: ref %q, want revoked by this stop", ref)
	}
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if out, ok := d.stop("owner.json"); !ok || d.there(d.ownFile(h1, d.owner)) != signed {
		t.Errorf("the second stop: ok = %v:\n%s", ok, out)
	}
}

// A stop that was cut off between its two files leaves the shared name empty,
// which is all that an older gate reads. The next stop fills it.
func TestStopFillsTheSharedFileWhereNothingStands(t *testing.T) {
	d := newDesk(t)
	shown, away := d.publish(d.spec("one", 1)), d.publish(d.spec("two", 1))
	d.file(shown, away)
	if out, ok := d.stop("owner.json"); !ok {
		t.Fatal(out)
	}
	d.gone(envelopeFile(away))
	first := map[string]string{}
	for _, hash := range []string{shown, away} {
		first[hash] = string(d.gone(tombstoneFile(hash)))
	}
	out, ok := d.stop("owner.json")
	if !ok {
		t.Errorf("the stop:\n%s", out)
	}
	for hash, want := range first {
		if d.there(tombstoneFile(hash)) != want || d.there(d.ownFile(hash, d.owner)) != want {
			t.Errorf("%s: the two files do not hold the first tombstone", hash)
		}
	}
}

// A specification known to be of another unit, another version or none. The
// owner's revocation in the shared file is left there alone, nothing is
// written, and the exit is not zero; nor is it where the owner's own file
// stands and the shared one was never written. Revoking by the hash mends both.
func TestStopWritesNothingForAnotherUnitsSpecification(t *testing.T) {
	units := map[string]*plane.UnitRef{"no unit": nil, "another unit": {Name: "desk-2", Version: 1}, "another version": {Name: "desk-1", Version: 2}}
	for name, unit := range units {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			inShared, inOwn := d.publish(d.specUnder("one", unit)), d.publish(d.specUnder("two", unit))
			d.putByHand(inShared, inOwn)
			d.revokedEarlier(d.owner, inShared, "the first reason")
			d.revokedEarlier(d.owner, inOwn, "the first reason")
			own := d.gone(tombstoneFile(inOwn))
			d.write(d.ownFile(inOwn, d.owner), own)
			before := d.there(tombstoneFile(inShared))

			out, ok := d.stop("owner.json")
			if ok || !strings.Contains(out, "control: stop: not secured: "+inShared+", "+inOwn+"\n") ||
				strings.Count(out, "it is not of this unit and version: revoke it by its hash with the owner's key") != 2 ||
				!strings.Contains(out, "not secured: "+inShared+": "+sharedAlone) ||
				!strings.Contains(out, "not secured: "+inOwn+": no file is at the shared name, which is all that a gate of v0.1.1 or earlier reads") {
				t.Errorf("ok = %v:\n%s", ok, out)
			}
			if d.there(d.ownFile(inShared, d.owner)) != "" || d.there(tombstoneFile(inShared)) != before {
				t.Error("something was written for the hash whose revocation stands in the shared file")
			}
			if d.there(tombstoneFile(inOwn)) != "" || d.there(d.ownFile(inOwn, d.owner)) != string(own) {
				t.Error("something was written for the hash whose revocation stands in the owner's own file")
			}

			for _, hash := range []string{inShared, inOwn} {
				out, ok := d.revoke("owner.json", hash, "a second reason")
				if !ok || !strings.Contains(out, keeps) {
					t.Errorf("the revocation by its hash: ok = %v:\n%s", ok, out)
				}
				if d.there(tombstoneFile(hash)) == "" || d.there(tombstoneFile(hash)) != d.there(d.ownFile(hash, d.owner)) {
					t.Error("the two files do not hold the first revocation")
				}
			}
			if out, ok := d.stop("owner.json"); !ok {
				t.Errorf("the stop after that:\n%s", out)
			}
		})
	}
}

// A second revocation by one key says which reason the key's own file keeps,
// and does not say that the new one was filed.
func TestASecondRevocationSaysWhichReasonIsKept(t *testing.T) {
	for name, first := range map[string]func(d desk, hash string) string{
		"after today's command": func(d desk, hash string) string {
			out, ok := d.revoke("owner.json", hash, "the first reason")
			if !ok || !strings.Contains(out, "revoked "+hash+" (ref the first reason)") {
				d.t.Fatalf("ok = %v: %s", ok, out)
			}
			return d.there(tombstoneFile(hash))
		},
		"after an older command": func(d desk, hash string) string { return d.revokedEarlier(d.owner, hash, "the first reason") },
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			hash := d.publish(d.spec("plain", 0))
			signed := first(d, hash)
			out, ok := d.revoke("owner.json", hash, "a second reason")
			if !ok || !strings.Contains(out, "already revoked "+hash) || !strings.Contains(out, keeps) ||
				strings.Contains(out, "(ref a second reason)") {
				t.Errorf("ok = %v: %s", ok, out)
			}
			if d.there(d.ownFile(hash, d.owner)) != signed || d.there(tombstoneFile(hash)) != signed {
				t.Error("the first signed file does not stand in both places")
			}
			d.answers(d.store, hash, "plane: spec revoked: the first reason")
		})
	}
}

// What stands in the shared file and is not the owner's is said by both
// commands: an older gate may not see the owner's revocation. The exit is zero.
func TestTheCommandsSayWhereAnOlderGateDoesNotSeeThem(t *testing.T) {
	d := newDesk(t)
	stranger, err := authority.Keygen(d.path("stranger.json"))
	if err != nil {
		t.Fatal(err)
	}
	byB, byStranger, torn, free := d.publish(d.spec("by-b", 1)), d.publish(d.spec("by-stranger", 1)), d.publish(d.spec("torn", 1)), d.publish(d.spec("free", 1))
	d.file(byB, byStranger, torn, free)
	before := map[string]string{byB: d.revokedEarlier(d.b, byB, "b's reason"), byStranger: d.revokedEarlier(stranger, byStranger, "unknown here"), torn: "{"}
	d.write(tombstoneFile(torn), []byte(before[torn]))
	line := func(hash string) string {
		return "the shared file for " + hash + " holds no tombstone by this key, and was left as it is; " + olderGate
	}
	check := func(out string, ok bool) {
		t.Helper()
		// An older gate refuses on a file that it cannot read, so of that one this is not
		// said; what is said of it, shared_file_test.go asks.
		if !ok || strings.Count(out, line(byB)) != 1 || strings.Count(out, line(byStranger)) != 1 || strings.Count(out, olderGate) != 2 {
			t.Errorf("ok = %v:\n%s", ok, out)
		}
	}
	check(d.stop("owner.json"))
	for hash, raw := range before {
		if d.there(tombstoneFile(hash)) != raw {
			t.Errorf("the shared file of %s was changed", hash)
		}
	}
	var all string
	every := true
	for _, hash := range []string{byB, byStranger, torn, free} {
		out, ok := d.revoke("owner.json", hash, "again")
		all, every = all+out, every && ok
	}
	check(all, every)
}

// The shared file cannot be written: the folder takes no new file. The owner's
// own file stands, and neither command exits zero until the shared one does.
func TestTheCommandsFailWhereTheSharedFileCannotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("a folder that takes no new file: not by its mode on Windows, nor for root")
	}
	d := newDesk(t)
	hash := d.publish(d.spec("one", 1))
	d.file(hash)
	if out, ok := d.stop("owner.json"); !ok {
		t.Fatal(out)
	}
	first := string(d.gone(tombstoneFile(hash)))
	if err := os.Chmod(d.path("store"), 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(d.path("store"), 0o755)
	if out, ok := d.stop("owner.json"); ok || !strings.Contains(out, "not secured: "+hash+": no file is at the shared name") || !strings.Contains(out, allOwn) {
		t.Errorf("stop: ok = %v:\n%s", ok, out)
	}
	if out, ok := d.revoke("owner.json", hash, "again"); ok {
		t.Errorf("revoke exited zero:\n%s", out)
	}
	if err := os.Chmod(d.path("store"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, ok := d.stop("owner.json"); !ok || d.there(tombstoneFile(hash)) != first {
		t.Errorf("the stop after that: ok = %v:\n%s", ok, out)
	}
}
