package plane_test

import (
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// Row C3 asks for the record of the unit and version the specification names.
// An honored record of another unit, or of another version, that lists the hash
// does not carry it. PublishRecord refuses to file such a record, so each is
// put there by hand.
func TestAnotherRecordDoesNotCarryASpecification(t *testing.T) {
	keys := newKeys(t, 2)
	owner, b := keys[0], keys[1]
	for _, tc := range []struct {
		name, version string // the version of desk-1 the specification names
		unit          string // the record that lists it
		recordVersion int
	}{
		{"another unit's record", "1", "desk-2", 1},
		{"a later version's record", "1", "desk-1", 2},
		{"an earlier version's record", "2", "desk-1", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, owner, b)
			hash := publish(t, s, specText("one", unitTail("desk-1", tc.version)), b)
			sibling := publish(t, s, specText("two", unitTail("desk-1", tc.version)), b)
			putRecord(t, dir, tc.unit, tc.recordVersion, signedBy(plane.UnitRecordPayloadType,
				recordText(tc.unit, tc.recordVersion, owner.KeyID, hash), owner))
			if rec, err := s.Record(tc.unit, tc.recordVersion); err != nil || rec.Payload.Specs[0] != hash {
				t.Fatalf("the other record must be honored and list the hash, or this tests nothing: %+v, %v", rec, err)
			}
			expect(t, s, "C3, its own version has no record", hash, nil, "unattested")

			own := int(tc.version[0] - '0')
			if _, err := fileRecord(s, recordText("desk-1", own, owner.KeyID, sibling), owner); err != nil {
				t.Fatal(err)
			}
			expect(t, s, "C3, its own record lists only its sibling", hash, nil, "unattested")
			expect(t, s, "C2, the sibling", sibling, nil, "resolves from store")
		})
	}
}

// Row P2 for forms the table in unit_forms_test.go leaves out: a long s whose
// member holds 1, which an int holds on every build, and two numbers that a
// test of the first digit, or of the size alone, would let through. plain says
// whether a plain specification is accepted: with the long s it has two readings.
func TestUnitSpecificationSpecVersionFurtherForms(t *testing.T) {
	for name, f := range map[string]struct {
		members string
		plain   bool
	}{
		"1, then a long s holding 1": {`"spec_version":1,"\u017fpec_version":1,`, false},
		"10":                         {`"spec_version":10,`, true},
		"2147483647":                 {`"spec_version":2147483647,`, true},
	} {
		if _, err := plane.ParseSpecPayload(withSpecVersion(t, f.members, `}`)); (err == nil) != f.plain {
			t.Errorf("spec_version %s: a plain specification: err = %v, want accepted = %v", name, err, f.plain)
		}
		if p, err := plane.ParseSpecPayload(withSpecVersion(t, f.members, unitTail("desk-1", "1"))); err == nil {
			t.Errorf("spec_version %s: a unit specification is accepted as %+v", name, p)
		}
	}
}

// Resolution names the key that attested the specification, not the key that
// owns the record it resolves under.
func TestUnitSpecificationResolvesWithItsAttestersKey(t *testing.T) {
	keys := newKeys(t, 2)
	owner, attester := keys[0], keys[1]
	s := openAt(t, t.TempDir(), owner, attester)
	hash, _, _ := filedUnit(t, s, attester, owner, owner)
	res, err := s.Resolve(hash, nil)
	if err != nil || res.KeyID != attester.KeyID {
		t.Errorf("resolved with key %q (%v), want the attester's %q", res.KeyID, err, attester.KeyID)
	}
}

// A record's payload is valid UTF-8 (§2.6). The rule refuses bytes that are not,
// which a reader would show as U+FFFD. It does not make every two payloads read
// differently: an escape can still make them read alike. The rows differ in the
// statement's last character alone.
func TestUnitRecordPayloadIsValidUTF8(t *testing.T) {
	keys := newKeys(t, 2)
	owner, b := keys[0], keys[1]
	for _, tc := range []struct {
		name, words string
		valid       bool
		want        string
	}{
		{"plain text", "the desk", true, "resolves from store"},
		{"U+FFFD itself, written in UTF-8", "the desk\ufffd", true, "resolves from store"},
		{"the byte 0xFF", "the desk\xff", false, "unattested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, owner, b)
			hash := publish(t, s, specText("one", unitTail("desk-1", "1")), b)
			payload := []byte(strings.Replace(string(recordText("desk-1", 1, owner.KeyID, hash)),
				`"statement":{}`, `"statement":{"words":"`+tc.words+`"}`, 1))
			if !strings.Contains(string(payload), tc.words) {
				t.Fatalf("the statement is not in %q", payload)
			}
			env := signedBy(plane.UnitRecordPayloadType, payload, owner)
			check := func(what string, err error) {
				t.Helper()
				if tc.valid && err != nil {
					t.Errorf("%s: %v, want it accepted", what, err)
				}
				if !tc.valid && (err == nil || !strings.Contains(err.Error(), "not valid UTF-8")) {
					t.Errorf("%s: err = %v, want one that says not valid UTF-8", what, err)
				}
			}

			_, err := plane.ParseUnitRecordPayload(payload)
			check("ParseUnitRecordPayload", err)
			_, err = s.PublishRecord(env)
			check("PublishRecord", err)
			if units, err := s.Units(); err != nil || (len(units) == 1) != tc.valid {
				t.Errorf("filed: %v (%v), want a file = %v", units, err, tc.valid)
			}
			// The same envelope, at the record's name by hand.
			putRecord(t, dir, "desk-1", 1, env)
			_, err = s.Record("desk-1", 1)
			check("Record", err)
			expect(t, s, "the listed specification", hash, nil, tc.want)
		})
	}
}

// The rule holds for the whole payload, not for the statement alone: the
// decoder would read this owner_keyid as another text.
func TestUnitRecordFieldsAreValidUTF8(t *testing.T) {
	hash := strings.Repeat("a", 64)
	if _, err := plane.ParseUnitRecordPayload(recordText("desk-1", 1, "k", hash)); err != nil {
		t.Fatalf("owner_keyid in plain text: %v", err)
	}
	payload := []byte(strings.Replace(string(recordText("desk-1", 1, "k", hash)), `"owner_keyid":"k"`, "\"owner_keyid\":\"k\xff\"", 1))
	if p, err := plane.ParseUnitRecordPayload(payload); err == nil || !strings.Contains(err.Error(), "not valid UTF-8") {
		t.Errorf("owner_keyid holding the byte 0xFF: parsed as %+v, err = %v, want one that says not valid UTF-8", p, err)
	}
}
