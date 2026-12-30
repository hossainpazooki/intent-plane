package main_test

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// What the stop leaves does not rest on the trust root it was given. Under a
// root that holds only the owner's key B's tombstones do not verify, and they
// are left all the same; and nothing is written where none stands.
func TestStopLeavesOtherHashesUnderARootWithoutTheirSigner(t *testing.T) {
	d := newDesk(t)
	d.under("owner.root", d.owner)
	onlyB := d.under("b.root", d.b)
	revoked, says := d.unwritten()
	before := map[string]string{}
	for _, hash := range revoked {
		before[hash] = d.revokedEarlier(d.b, hash, "b's reason")
	}
	bare := []string{
		d.publish(d.specUnder("two", nil)),
		d.publish(d.specUnder("two", &plane.UnitRef{Name: "desk-2", Version: 1})),
		d.publish(d.specUnder("two", &plane.UnitRef{Name: "desk-1", Version: 2})),
		plane.SpecHash(d.specUnder("never published either", nil)),
	}
	own := d.publish(d.spec("own", 1))
	address := d.putByHand(append(append(append([]string{}, revoked...), bare...), own)...)

	out, ok := d.stopUnder("owner.json", "owner.root")
	if ok {
		t.Error("stop exited zero with listed hashes that carry no tombstone by the owner")
	}
	for _, hash := range revoked {
		if d.read(tombstoneFile(hash)) != before[hash] {
			t.Errorf("the stop changed B's tombstone on %s", hash)
		}
		if _, err := onlyB.Resolve(hash, nil); err != (plane.RevokedError{Ref: "b's reason"}) {
			t.Errorf("a gate that holds only B answers %v for %s, want revoked by B as before", err, hash)
		}
		if !strings.Contains(out, says[hash]) {
			t.Errorf("the output does not say %q", says[hash])
		}
	}
	for _, hash := range bare {
		if _, err := os.Stat(d.path(tombstoneFile(hash))); !os.IsNotExist(err) {
			t.Errorf("a file stands at the tombstone's name of %s, where none stood (%v)", hash, err)
		}
		if !strings.Contains(out, "nothing written for "+hash+": ") {
			t.Errorf("the output does not name %s as left", hash)
		}
	}
	if ref, found := d.store.TombstoneBy(own, d.owner.KeyID); !found || ref != address {
		t.Errorf("the unit's own specification: tombstone by the owner %v, ref %q, want %q", found, ref, address)
	}
	if !strings.Contains(out, allOwn) {
		t.Error("the output does not say that the unit's own specifications are stopped")
	}
	if t.Failed() {
		t.Logf("the output:\n%s", out)
	}
}

// The line on the unit's own specifications is read back from the store, not
// kept from the writes: the first hash is revoked by this very stop, and its
// tombstone in the owner's own file is lost while the stop goes on.
func TestStopNamesAnOwnSpecificationThatLostItsTombstone(t *testing.T) {
	d := newDesk(t)
	h1, listed := d.many()
	d.file(listed...)
	out, ok := d.stopAndLose("revoked "+h1+" ", d.ownFile(h1, d.owner))
	if ok || !strings.Contains(out, someOwn+h1+"\n") || strings.Contains(out, allOwn) {
		t.Errorf("ok = %v, want the line to name %s alone:\n%s", ok, h1, out)
	}
}

// many publishes specifications of the unit, enough that a stop is still at
// work on the later ones when a test acts on the line about the first.
func (d desk) many() (first string, listed []string) {
	d.t.Helper()
	for i := range 40 {
		listed = append(listed, d.publish(d.spec("one of many "+strconv.Itoa(i), 1)))
	}
	return listed[0], listed
}

// stopAndLose runs a stop with the owner's key and removes file as soon as the
// stop prints a line that starts with line.
func (d desk) stopAndLose(line, file string) (string, bool) {
	d.t.Helper()
	cmd := exec.Command(controlBin, "stop", "-key", d.path("owner.json"), "-root", d.path("root.json"), "-store", d.path("store"), "-unit", "desk-1", "-version", "1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		d.t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		d.t.Fatal(err)
	}
	var out strings.Builder
	lost := false
	for lines := bufio.NewScanner(stdout); lines.Scan(); {
		out.WriteString(lines.Text() + "\n")
		if !lost && strings.HasPrefix(lines.Text(), line) {
			lost = true
			if err := os.Remove(d.path(file)); err != nil {
				d.t.Error(err)
			}
		}
	}
	err = cmd.Wait()
	if !lost {
		d.t.Errorf("no line starts with %q, so this tests nothing", line)
	}
	return out.String(), err == nil
}

// The line names no hash that is not shown to be of the unit, also when such a
// hash and one of the unit's own lack the owner's tombstone together. The key
// file states the owner's id and holds B's key, so the write on the unit's own
// specification is refused.
func TestStopNamesOnlyItsOwnSpecificationsAsLacking(t *testing.T) {
	d := newDesk(t)
	others, _ := d.unwritten()
	own := d.publish(d.spec("own", 1))
	listed := append(append([]string{}, others...), own)
	d.putByHand(listed...)
	mixed := d.b
	mixed.KeyID = d.owner.KeyID
	raw, _ := json.Marshal(mixed)
	d.write("mixed.json", raw)

	out, ok := d.stop("mixed.json")
	if ok || !strings.Contains(out, lacks+strings.Join(listed, ", ")+"\n") {
		t.Fatalf("ok = %v, want every listed hash without the owner's tombstone, or this tests nothing:\n%s", ok, out)
	}
	if !strings.Contains(out, someOwn+own+"\n") {
		t.Errorf("the line on the unit's own specifications does not name %s alone:\n%s", own, out)
	}
}

// A listed hash the store cannot show may be the unit's own specification. The
// stop writes nothing for it, and that is not final: when the envelope is back
// the specification is live until the stop is run again.
func TestStopIsRunAgainOnceTheStoreShowsTheSpecification(t *testing.T) {
	d := newDesk(t)
	own := d.publish(d.spec("own", 1))
	address := d.file(own)
	name := filepath.Join("store", own+".env.json")
	envelope := d.read(name)
	if err := os.Remove(d.path(name)); err != nil {
		t.Fatal(err)
	}

	out, ok := d.stop("owner.json")
	if ok || !strings.Contains(out, "nothing written for "+own+": the store cannot show that it is a specification of unit desk-1 version 1\n") ||
		!strings.Contains(out, noOwn) {
		t.Errorf("the first stop: ok = %v, want one that says it cannot show the hash:\n%s", ok, out)
	}
	if _, err := os.Stat(d.path(tombstoneFile(own))); !os.IsNotExist(err) {
		t.Errorf("the first stop wrote a tombstone (%v)", err)
	}
	for path, wire := range map[string][]byte{"the store": nil, "the removed envelope on the wire": []byte(envelope)} {
		if _, err := d.store.Resolve(own, wire); err != plane.ErrUnattested {
			t.Errorf("while the envelope is absent, by %s: %v, want unattested", path, err)
		}
	}

	d.write(name, []byte(envelope))
	if _, err := d.store.Resolve(own, nil); err != nil {
		t.Errorf("with the envelope back: %v, want it to resolve", err)
	}
	out, ok = d.stop("owner.json")
	if !ok || !strings.Contains(out, allOwn) {
		t.Errorf("the second stop: ok = %v, want exit zero:\n%s", ok, out)
	}
	if _, err := d.store.Resolve(own, nil); err != (plane.RevokedError{Ref: address}) {
		t.Errorf("after the second stop: %v, want revoked with the record's address", err)
	}
}
