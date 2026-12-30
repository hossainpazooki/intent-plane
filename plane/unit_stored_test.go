package plane_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// StoredUnit and Resolve's store path each read the store's envelope. Over
// every form that file can take they must agree on whether a specification is
// there. The record that would let a unit specification resolve is filed in
// every case, so a refusal below is about the envelope and nothing else.
func TestStoredUnitReadsWhatResolveReads(t *testing.T) {
	keys := newKeys(t, 2)
	key, stranger := keys[0], keys[1]
	desk := plane.UnitRef{Name: "desk-1", Version: 1}
	plain, unit := specText("plain", `}`), specText("unit", unitTail("desk-1", "1"))
	malformed := specText("malformed", `,"unit":null}`)
	envelope := func(payloadType string, payload []byte, k ...testKeyFile) []byte {
		raw, err := json.Marshal(signedBy(payloadType, payload, k...))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	good := envelope(plane.PayloadType, unit, key)

	for _, tc := range []struct {
		name  string
		hash  string
		file  []byte // nil: no file
		isDir bool   // the name is there and cannot be read
		there bool
		unit  plane.UnitRef // the zero value: none
	}{
		{name: "absent", hash: plane.SpecHash(unit)},
		{name: "unreadable", hash: plane.SpecHash(unit), isDir: true},
		{name: "torn", hash: plane.SpecHash(unit), file: good[:len(good)/2]},
		{name: "not verifying: signed by a key outside the root", hash: plane.SpecHash(unit), file: envelope(plane.PayloadType, unit, stranger)},
		{name: "not verifying: unsigned", hash: plane.SpecHash(unit), file: envelope(plane.PayloadType, unit)},
		{name: "not verifying: another payload type", hash: plane.SpecHash(unit), file: envelope(plane.RevocationPayloadType, unit, key)},
		{name: "hashing to another name", hash: plane.SpecHash(plain), file: good},
		{name: "not parsing", hash: plane.SpecHash(malformed), file: envelope(plane.PayloadType, malformed, key)},
		{name: "a plain specification", hash: plane.SpecHash(plain), file: envelope(plane.PayloadType, plain, key), there: true},
		{name: "a unit specification", hash: plane.SpecHash(unit), file: good, there: true, unit: desk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, key)
			path := filepath.Join(dir, tc.hash+".env.json")
			var err error
			switch {
			case tc.isDir:
				err = os.Mkdir(path, 0o755)
			case tc.file != nil:
				err = os.WriteFile(path, tc.file, 0o644)
			}
			if err != nil {
				t.Fatal(err)
			}
			putRecord(t, dir, "desk-1", 1, signedBy(plane.UnitRecordPayloadType, recordText("desk-1", 1, key.KeyID, tc.hash), key))

			check := func(when, resolves string) {
				t.Helper()
				if got := answer(s, tc.hash, nil); got != resolves {
					t.Errorf("%s: Resolve: %s, want %s", when, got, resolves)
				}
				unit, named, err := s.StoredUnit(tc.hash)
				if (err == nil) != tc.there {
					t.Errorf("%s: StoredUnit: err = %v, want a specification there = %v", when, err, tc.there)
				}
				if unit != tc.unit || named != (tc.unit != plane.UnitRef{}) {
					t.Errorf("%s: StoredUnit = %+v, %v; want %+v", when, unit, named, tc.unit)
				}
			}
			if !tc.there {
				check("under a record that lists it", "unattested")
				return
			}
			check("under a record that lists it", "resolves from store")

			// What is stored does not change with what resolves.
			tomb, _ := key.RevocationTombstone(tc.hash, "r")
			if _, err := s.Revoke(tomb); err != nil {
				t.Fatal(err)
			}
			check("revoked", "revoked:r")
			for _, gone := range []string{sharedFile(dir, tc.hash), ownFile(dir, tc.hash, key), recordFile(dir, "desk-1", 1)} {
				if err := os.Remove(gone); err != nil {
					t.Fatal(err)
				}
			}
			without := "resolves from store"
			if tc.unit != (plane.UnitRef{}) {
				without = "unattested"
			}
			check("with no record", without)
		})
	}

	s := openAt(t, t.TempDir(), key)
	if _, _, err := s.StoredUnit("../" + plane.SpecHash(unit)); err == nil {
		t.Error("StoredUnit read a name that is not a hash")
	}
}

// With the store's envelope gone and its pin left, Resolve looks to the wire.
// StoredUnit does not: there is nothing stored to speak of, and that is an
// error, not "names no unit".
func TestStoredUnitNeverAnswersFromTheWire(t *testing.T) {
	key := newKeys(t, 1)[0]
	s := openAt(t, t.TempDir(), key)
	for _, tc := range []struct {
		name, tail, resolves string
	}{
		{"a plain specification", `}`, "resolves from wire"},
		{"a unit specification", unitTail("desk-1", "1"), "unattested"},
	} {
		payload := specText("one", tc.tail)
		hash := publish(t, s, payload, key)
		plane.RemoveEnvFileForTest(t, s, hash)
		wire, _ := json.Marshal(signedBy(plane.PayloadType, payload, key))
		if got := answer(s, hash, wire); got != tc.resolves {
			t.Errorf("%s: Resolve with the wire: %s, want %s", tc.name, got, tc.resolves)
		}
		if unit, named, err := s.StoredUnit(hash); err == nil {
			t.Errorf("%s: StoredUnit = %+v, %v with nothing stored", tc.name, unit, named)
		}
	}
}
