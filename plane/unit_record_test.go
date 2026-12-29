package plane_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// recordText is a unit record payload with an empty statement.
func recordText(unit string, version int, owner string, specs ...string) []byte {
	list, _ := json.Marshal(specs)
	return []byte(fmt.Sprintf(`{"record_version":1,"unit":%q,"version":%d,"owner_keyid":%q,"specs":%s,"statement":{}}`,
		unit, version, owner, list))
}

func recordFile(dir, unit string, version int) string {
	return filepath.Join(dir, fmt.Sprintf("unit.%s.%d.record.json", unit, version))
}

// putRecord writes env at the record's name by hand, as whoever can write the
// store's folder could.
func putRecord(t *testing.T, dir, unit string, version int, env plane.Envelope) {
	t.Helper()
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recordFile(dir, unit, version), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseUnitRecordPayloadForms(t *testing.T) {
	h := strings.Repeat("a", 64)
	good := string(recordText("desk-1", 1, "k", h))
	p, err := plane.ParseUnitRecordPayload([]byte(good))
	if err != nil {
		t.Fatalf("the well-formed payload: %v", err)
	}
	if p.Unit != "desk-1" || p.Version != 1 || p.OwnerKeyID != "k" || !reflect.DeepEqual(p.Specs, []string{h}) || string(p.Statement) != "{}" {
		t.Fatalf("parsed as %+v", p)
	}
	swap := func(old, new string) string {
		if strings.Count(good, old) != 1 {
			t.Fatalf("%q is not once in the well-formed payload", old)
		}
		return strings.Replace(good, old, new, 1)
	}
	for name, raw := range map[string]string{
		"another record_version":       swap(`"record_version":1`, `"record_version":2`),
		"no record_version":            swap(`"record_version":1,`, ``),
		"no statement":                 swap(`,"statement":{}`, ``),
		"a null statement":             swap(`"statement":{}`, `"statement":null`),
		"a statement that is a string": swap(`"statement":{}`, `"statement":"x"`),
		"a statement that is an array": swap(`"statement":{}`, `"statement":[]`),
		"a repeated owner_keyid":       swap(`"owner_keyid":"k"`, `"owner_keyid":"k","owner_keyid":"j"`),
		"an empty owner_keyid":         swap(`"owner_keyid":"k"`, `"owner_keyid":""`),
		"a mis-cased member":           swap(`"unit"`, `"Unit"`),
		"an unknown member":            swap(`"statement":{}`, `"statement":{},"x":1`),
		"another value after it":       good + `{}`,
		"text after it":                good + ` x`,
		"no specs":                     swap(`["`+h+`"]`, `[]`),
		"a spec that is not a hash":    swap(h, "abc"),
		"a repeated spec":              swap(`["`+h+`"]`, `["`+h+`","`+h+`"]`),
		"a bad unit name":              swap(`"desk-1"`, `"Desk"`),
		"version zero":                 swap(`"version":1,"owner`, `"version":0,"owner`),
		"an array":                     `[` + good + `]`,
		"null":                         `null`,
	} {
		if _, err := plane.ParseUnitRecordPayload([]byte(raw)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	// A null member also leaves a zero value that a later test refuses, so what
	// the null test itself decides is the reason given.
	null := swap(`"owner_keyid":"k"`, `"owner_keyid":null`)
	if _, err := plane.ParseUnitRecordPayload([]byte(null)); err == nil || !strings.Contains(err.Error(), `member "owner_keyid" is null`) {
		t.Errorf("a null owner_keyid: err = %v, want it refused as null", err)
	}
}

// The record's version is "as in the member" (§2.6): the same forms, the same
// answers.
func TestUnitRecordVersionBound(t *testing.T) {
	good := string(recordText("desk-1", 1, "k", strings.Repeat("a", 64)))
	const version = `"version":1,"owner_keyid"`
	if strings.Count(good, version) != 1 {
		t.Fatalf("%s is not once in %s", version, good)
	}
	for _, f := range versionForms {
		p, err := plane.ParseUnitRecordPayload([]byte(strings.Replace(good, version, `"version":`+f.text+`,"owner_keyid"`, 1)))
		if (err == nil) != f.want {
			t.Errorf("version %s: err = %v, want accepted = %v", f.text, err, f.want)
		}
		if err == nil && strconv.Itoa(p.Version) != f.text {
			t.Errorf("version %s: parsed as %d", f.text, p.Version)
		}
	}
}

// "Honored", in each part of the test the contract states.
func TestRecordIsHonored(t *testing.T) {
	keys := newKeys(t, 3)
	owner, b, c := keys[0], keys[1], keys[2]
	h := strings.Repeat("a", 64)
	payload := recordText("desk-1", 1, owner.KeyID, h)
	rt := plane.UnitRecordPayloadType

	badThenGood := signedBy(rt, payload, owner, owner)
	badThenGood.Signatures[0].Sig = signedBy(rt, []byte("other bytes"), owner).Signatures[0].Sig
	mislabelled := signedBy(rt, payload, owner)
	mislabelled.Signatures[0].KeyID = b.KeyID

	for _, tc := range []struct {
		name string
		env  plane.Envelope
		root []testKeyFile
		want bool
	}{
		{"signed by the owner", signedBy(rt, payload, owner), []testKeyFile{owner}, true},
		{"signed by B then the owner, B not in the root", signedBy(rt, payload, b, owner), []testKeyFile{owner}, true},
		{"signed by B then the owner, B in the root", signedBy(rt, payload, b, owner), []testKeyFile{owner, b}, true},
		{"signed by the owner then B, B in the root", signedBy(rt, payload, owner, b), []testKeyFile{owner, b}, true},
		{"the root gains a key that signed nothing", signedBy(rt, payload, owner), []testKeyFile{owner, b, c}, true},
		{"a bad owner signature before a good one", badThenGood, []testKeyFile{owner}, true},
		{"the root lacks the owner's key", signedBy(rt, payload, owner), []testKeyFile{b}, false},
		{"the root lacks the owner's key, B signed too", signedBy(rt, payload, owner, b), []testKeyFile{b}, false},
		{"signed by B alone, naming the owner", signedBy(rt, payload, b), []testKeyFile{owner, b}, false},
		{"the owner's signature under B's key id", mislabelled, []testKeyFile{owner, b}, false},
		{"no signature", signedBy(rt, payload), []testKeyFile{owner}, false},
		{"the spec payload type", signedBy(plane.PayloadType, payload, owner), []testKeyFile{owner}, false},
		{"names another version", signedBy(rt, recordText("desk-1", 2, owner.KeyID, h), owner), []testKeyFile{owner}, false},
		{"names another unit", signedBy(rt, recordText("desk-2", 1, owner.KeyID, h), owner), []testKeyFile{owner}, false},
		{"a payload that does not parse", signedBy(rt, append(payload, '{', '}'), owner), []testKeyFile{owner}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			putRecord(t, dir, "desk-1", 1, tc.env)
			rec, err := openAt(t, dir, tc.root...).Record("desk-1", 1)
			if (err == nil) != tc.want {
				t.Fatalf("err = %v, want honored = %v", err, tc.want)
			}
			if tc.want && (rec.Address != plane.SpecHash(payload) || rec.Payload.OwnerKeyID != owner.KeyID) {
				t.Fatalf("record = %+v", rec)
			}
		})
	}
}

func TestRecordReadsOnlyItsOwnName(t *testing.T) {
	owner := newKeys(t, 1)[0]
	dir := t.TempDir()
	s := openAt(t, dir, owner)
	env := signedBy(plane.UnitRecordPayloadType, recordText("desk-1", 1, owner.KeyID, strings.Repeat("a", 64)), owner)
	raw, _ := json.Marshal(env)
	for _, name := range []string{"unit.desk-1.01.record.json", "unit.desk-1.1.record.json.bak", "desk-1.1.record.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Record("desk-1", 1); err == nil {
		t.Error("a record was read from a file that is not at its name")
	}
	if err := os.WriteFile(recordFile(dir, "desk-1", 1), raw[:len(raw)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Record("desk-1", 1); err == nil {
		t.Error("a half-written record was honored")
	}
	for _, name := range []string{"", "../desk-1", "Desk-1", "desk/1"} {
		if _, err := s.Record(name, 1); err == nil || !strings.Contains(err.Error(), "unit name") {
			t.Errorf("Record(%q): err = %v, want the name refused before any file is read", name, err)
		}
	}
}

func TestUnitsListsRecordNamesInOrder(t *testing.T) {
	dir := t.TempDir()
	s := openAt(t, dir, newKeys(t, 1)...)
	for _, name := range []string{
		"unit.desk-2.1.record.json", "unit.desk-1.10.record.json", "unit.desk-1.2.record.json",
		"unit.desk-1.02.record.json", "unit.desk-1.0.record.json", "unit.Desk.x.record.json",
		"unit.desk-1.2147483647.record.json", "unit.desk-1.2147483648.record.json",
		"unit.desk-1.99999999999999999999.record.json", ".tmp-1", strings.Repeat("a", 64) + ".env.json",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Units()
	want := []plane.UnitRef{{Name: "desk-1", Version: 2}, {Name: "desk-1", Version: 10},
		{Name: "desk-1", Version: plane.MaxUnitVersion}, {Name: "desk-2", Version: 1}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Units() = %+v, %v; want %+v", got, err, want)
	}
}

// TombstoneOf adds the signer and nothing else: it finds a tombstone exactly
// when RevokedRef finds a verified one, with the same reference. Over a file
// that says nothing readable RevokedRef answers revoked, and there is no signer.
func TestTombstoneOfNamesASignerOfWhatRevokedRefVerified(t *testing.T) {
	keys := newKeys(t, 2)
	key, stranger := keys[0], keys[1]
	h, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	tomb := func(k testKeyFile, hash, ref string) []byte {
		env, _ := k.RevocationTombstone(hash, ref)
		raw, _ := json.Marshal(env)
		return raw
	}
	specType, _ := json.Marshal(signedBy(plane.PayloadType, []byte(`{"revoke":"`+h+`","ref":"r"}`), key))
	for _, tc := range []struct {
		name string
		raw  []byte
		want bool
		ref  string
	}{
		{"a verified tombstone", tomb(key, h, "r"), true, "r"},
		{"a verified tombstone with an empty reference", tomb(key, h, ""), true, "no-reason-given"},
		{"a verified tombstone with a blank reference", tomb(key, h, " \t"), true, "no-reason-given"},
		{"signed by a key outside the root", tomb(stranger, h, "r"), false, ""},
		{"naming another hash", tomb(key, other, "r"), false, ""},
		{"another payload type", specType, false, ""},
		{"torn", tomb(key, h, "r")[:40], false, unreadable},
		{"empty", nil, false, unreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, key)
			if err := os.WriteFile(filepath.Join(dir, h+".revoked.json"), tc.raw, 0o644); err != nil {
				t.Fatal(err)
			}
			ref, keyid, ok := s.TombstoneOf(h)
			wasRef, was := s.RevokedRef(h)
			if was != (tc.want || tc.ref == unreadable) || wasRef != tc.ref {
				t.Fatalf("RevokedRef = %q, %v; want the reference %q", wasRef, was, tc.ref)
			}
			if ok != tc.want || ok && ref != wasRef || !ok && ref != "" {
				t.Fatalf("TombstoneOf = %q, %v; RevokedRef = %q, %v; want found %v", ref, ok, wasRef, was, tc.want)
			}
			if ok && keyid != key.KeyID {
				t.Fatalf("signer = %s, want %s", keyid, key.KeyID)
			}
		})
	}
	s := openAt(t, t.TempDir(), key)
	if _, _, ok := s.TombstoneOf(h); ok {
		t.Error("a tombstone was found where there is no file")
	}
	if _, _, ok := s.TombstoneOf("../" + h); ok {
		t.Error("a tombstone was found for text that is not a hash")
	}
}
