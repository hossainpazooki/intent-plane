package main_test

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// The lines that end a stop's output on the unit's own specifications.
const (
	allOwn  = "every listed specification shown to be of unit desk-1 version 1 carries a tombstone by the record's owner\n"
	someOwn = "listed specifications shown to be of unit desk-1 version 1 that carry no tombstone by the record's owner: "
	noOwn   = "no listed hash is shown to be a specification of unit desk-1 version 1\n"
)

// specUnder is a draft of action class name under unit, or a plain one.
func (d desk) specUnder(name string, unit *plane.UnitRef) []byte {
	d.t.Helper()
	raw, err := json.Marshal(plane.SpecPayload{SpecVersion: 1, ActionClass: name, Posture: plane.PostureShadow, Unit: unit,
		Criteria: []plane.CriterionSpec{{Name: "alpha", Threshold: 1, Volatility: "stable"}}})
	if err != nil {
		d.t.Fatal(err)
	}
	return raw
}

// putByHand writes the record of desk-1 version 1 that lists specs, signed by
// its owner, at its name, as whoever can write the store's folder could.
func (d desk) putByHand(specs ...string) (address string) {
	d.t.Helper()
	draft := d.draftRecord(specs...)
	env, err := d.owner.Sign(plane.UnitRecordPayloadType, draft)
	if err != nil {
		d.t.Fatal(err)
	}
	raw, err := json.Marshal(env)
	if err != nil {
		d.t.Fatal(err)
	}
	d.write(filepath.Join("store", "unit.desk-1.1.record.json"), raw)
	return plane.SpecHash(draft)
}

// unwritten returns the kinds of listed hash on which a stop of desk-1 version
// 1 writes nothing, and for each what the stop says of it: three published ones
// whose payload names no unit, another unit or another version, and one with no
// envelope in the store, of which the stop cannot say what it names.
func (d desk) unwritten() (hashes []string, says map[string]string) {
	d.t.Helper()
	plain := d.publish(d.specUnder("plain", nil))
	otherUnit := d.publish(d.specUnder("one", &plane.UnitRef{Name: "desk-2", Version: 1}))
	otherVersion := d.publish(d.specUnder("one", &plane.UnitRef{Name: "desk-1", Version: 2}))
	noEnvelope := plane.SpecHash(d.specUnder("never published", nil))
	const stops = ", and this stop is for unit desk-1 version 1\n"
	return []string{plain, otherUnit, otherVersion, noEnvelope}, map[string]string{
		plain:        "nothing written for " + plain + ": its payload names no unit" + stops,
		otherUnit:    "nothing written for " + otherUnit + ": its payload names unit desk-2 version 1" + stops,
		otherVersion: "nothing written for " + otherVersion + ": its payload names unit desk-1 version 2" + stops,
		noEnvelope:   "nothing written for " + noEnvelope + ": the store cannot show that it is a specification of unit desk-1 version 1\n",
	}
}

// A stop acts for one unit. A listed hash that is not a specification of the
// record's unit and version does not need this record to resolve, so the
// owner's tombstone in the place of another key's could lift a revocation at a
// gate that does not hold the owner's key.
func TestStopWritesOnlyOnItsOwnUnitsSpecifications(t *testing.T) {
	t.Run("revoked by another key, or not at all", func(t *testing.T) {
		d := newDesk(t)
		onlyB := d.under("b.root", d.b)
		four, says := d.unwritten()
		fifth := d.publish(d.specUnder("plain, not revoked", nil))
		says[fifth] = "nothing written for " + fifth + ": its payload names no unit, and this stop is for unit desk-1 version 1\n"
		own := d.publish(d.spec("own", 1))
		before := map[string]string{}
		for _, hash := range four {
			before[hash] = d.revokedEarlier(d.b, hash, "b's reason")
		}
		d.revokedEarlier(d.b, own, "b's reason")
		// The unit's own specification stands last: the stop goes on to it.
		listed := append(append([]string{}, four...), fifth, own)
		address := d.putByHand(listed...)
		answersAsBefore := func(when string) {
			t.Helper()
			for _, hash := range four {
				if _, err := onlyB.Resolve(hash, nil); err != (plane.RevokedError{Ref: "b's reason"}) {
					t.Errorf("%s the stop a gate that holds only B answers %v for %s, want revoked by B", when, err, hash)
				}
			}
		}
		answersAsBefore("before")

		out, ok := d.stop("owner.json")
		if ok {
			t.Errorf("stop exited zero with listed hashes that carry no tombstone by the owner:\n%s", out)
		}
		answersAsBefore("after")
		for _, hash := range four {
			if d.read(tombstoneFile(hash)) != before[hash] {
				t.Errorf("the stop changed B's tombstone on %s", hash)
			}
		}
		if names, err := filepath.Glob(d.path(tombstoneFile(fifth))); err != nil || len(names) != 0 {
			t.Errorf("the stop wrote a tombstone on a plain specification: %v, %v", names, err)
		}
		if ref, ok := d.store.TombstoneBy(own, d.owner.KeyID); !ok || ref != address {
			t.Errorf("the unit's own specification: tombstone by the owner %v, ref %q, want %q", ok, ref, address)
		}
		for hash, line := range says {
			if strings.Count(out, line) != 1 {
				t.Errorf("the output does not say once %q", line)
			}
			if strings.Contains(out, "replacing the tombstone on "+hash) {
				t.Errorf("the output says that the tombstone on %s is replaced", hash)
			}
		}
		if !strings.Contains(out, "replacing the tombstone on "+own) || !strings.Contains(out, allOwn) {
			t.Errorf("the output does not say that the unit's own specifications are stopped")
		}
		if !strings.Contains(out, "no tombstone by the record's owner on "+strings.Join(append(append([]string{}, four...), fifth), ", ")+"\n") {
			t.Errorf("the output does not name the five that keep the exit from zero")
		}
		if word := regexp.MustCompile(`\brevoke\b`).FindString(out); word != "" {
			t.Errorf("the output sends the reader to %q", word)
		}
		if t.Failed() {
			t.Logf("the output:\n%s", out)
		}
	})

	t.Run("each revoked by the owner before", func(t *testing.T) {
		d := newDesk(t)
		listed, _ := d.unwritten()
		listed = append(listed, d.publish(d.spec("own", 1)))
		before := map[string]string{}
		for _, hash := range listed {
			before[hash] = d.revokedEarlier(d.owner, hash, "the owner's earlier reason")
		}
		d.putByHand(listed...)
		out, ok := d.stop("owner.json")
		if !ok || !strings.Contains(out, allOwn) || strings.Contains(out, "nothing written") {
			t.Errorf("ok = %v, want a stop with nothing left to do:\n%s", ok, out)
		}
		for hash, text := range before {
			if d.read(tombstoneFile(hash)) != text {
				t.Errorf("the stop rewrote the owner's own tombstone on %s", hash)
			}
		}
	})

	t.Run("none of its own unit", func(t *testing.T) {
		d := newDesk(t)
		d.putByHand(d.publish(d.specUnder("plain", nil)))
		out, ok := d.stop("owner.json")
		if ok || !strings.Contains(out, noOwn) || strings.Contains(out, allOwn) {
			t.Errorf("ok = %v, want a stop that says it found nothing of its unit:\n%s", ok, out)
		}
	})
}

// A tombstone may carry several signatures. The stop asks whether the owner
// signed, not who signed first.
func TestStopLeavesATombstoneTheOwnerAlsoSigned(t *testing.T) {
	d := newDesk(t)
	hash := d.publish(d.spec("one", 1))
	d.file(hash)
	tomb, err := d.b.RevocationTombstone(hash, "agreed")
	if err != nil {
		t.Fatal(err)
	}
	byOwner, err := d.owner.RevocationTombstone(hash, "agreed")
	if err != nil {
		t.Fatal(err)
	}
	tomb.Signatures = append(tomb.Signatures, byOwner.Signatures...)
	raw, err := json.Marshal(tomb)
	if err != nil {
		t.Fatal(err)
	}
	d.write(tombstoneFile(hash), raw)
	if _, first, ok := d.store.TombstoneOf(hash); !ok || first != d.b.KeyID {
		t.Fatalf("the first signer is %q (%v), want b, or this tests nothing", first, ok)
	}
	out, ok := d.stop("owner.json")
	if !ok || d.read(tombstoneFile(hash)) != string(raw) {
		t.Errorf("ok = %v, want the tombstone left as it was and exit zero:\n%s", ok, out)
	}
}

// The line on a tombstone that is replaced does not wait for the write. Here
// the key file states the owner's id and holds B's key, so each write is
// refused after the line is due.
func TestStopPrintsTheTombstoneAlsoWhenTheWriteFails(t *testing.T) {
	d := newDesk(t)
	h1, h2 := d.publish(d.spec("one", 1)), d.publish(d.spec("two", 1))
	d.file(h1, h2)
	d.revokedEarlier(d.b, h1, "earlier")
	d.revokedEarlier(d.b, h2, "earlier")
	mixed := d.b
	mixed.KeyID = d.owner.KeyID
	raw, _ := json.Marshal(mixed)
	d.write("mixed.json", raw)

	out, ok := d.stop("mixed.json")
	if ok || strings.Contains(out, "\nrevoked ") {
		t.Fatalf("ok = %v, want every write refused, or this tests nothing:\n%s", ok, out)
	}
	for _, hash := range []string{h1, h2} {
		printed := strings.Index(out, "replacing the tombstone on "+hash+" signed by "+d.b.KeyID+` (ref "earlier")`)
		refused := strings.Index(out, "control: stop: "+hash)
		if printed < 0 || refused < printed {
			t.Errorf("the line on %s does not come before its refused write:\n%s", hash, out)
		}
	}
	if !strings.Contains(out, someOwn+h1+", "+h2+"\n") || strings.Contains(out, allOwn) {
		t.Errorf("the output does not name the unit's own specifications that are not stopped:\n%s", out)
	}
}
