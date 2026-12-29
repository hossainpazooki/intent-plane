package plane_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// filedUnit publishes two unit specifications of desk-1 version 1 signed by
// attester and files the record that lists both, signed by recordKeys.
func filedUnit(t *testing.T, s *plane.Store, attester, owner testKeyFile, recordKeys ...testKeyFile) (h1, h2, addr string) {
	t.Helper()
	h1 = publish(t, s, specText("one", unitTail("desk-1", "1")), attester)
	h2 = publish(t, s, specText("two", unitTail("desk-1", "1")), attester)
	addr, err := fileRecord(s, recordText("desk-1", 1, owner.KeyID, h1, h2), recordKeys...)
	if err != nil {
		t.Fatalf("file the record: %v", err)
	}
	return h1, h2, addr
}

func expect(t *testing.T, s *plane.Store, row, hash string, wire []byte, want string) {
	t.Helper()
	if got := answer(s, hash, wire); got != want {
		t.Errorf("%s: %s, want %s", row, got, want)
	}
}

func TestResolutionRowsByTheStorePath(t *testing.T) {
	keys := newKeys(t, 2)
	owner, b := keys[0], keys[1]
	dir := t.TempDir()
	s := openAt(t, dir, owner, b)
	plain := publish(t, s, specText("plain", `}`), b)
	expect(t, s, "C1, before any record", plain, nil, "resolves from store")

	h1, h2, addr := filedUnit(t, s, b, owner, owner)
	unlisted := publish(t, s, specText("three", unitTail("desk-1", "1")), b)
	nextVersion := publish(t, s, specText("one", unitTail("desk-1", "2")), b)
	otherUnit := publish(t, s, specText("one", unitTail("desk-2", "1")), b)

	expect(t, s, "C1", plain, nil, "resolves from store")
	expect(t, s, "C2, first listed", h1, nil, "resolves from store")
	expect(t, s, "C2, second listed", h2, nil, "resolves from store")
	expect(t, s, "C2, with text on the wire", h1, []byte(`{`), "resolves from store")
	expect(t, s, "C3, not listed", unlisted, nil, "unattested")
	expect(t, s, "C3, its version has no record", nextVersion, nil, "unattested")
	expect(t, s, "C3, its unit has no record", otherUnit, nil, "unattested")

	// The record's file, taken away or replaced by whoever can write the folder.
	file := recordFile(dir, "desk-1", 1)
	filed, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	payload := recordText("desk-1", 1, owner.KeyID, h1, h2)
	putRecord(t, dir, "desk-1", 1, signedBy(plane.UnitRecordPayloadType, payload, b))
	expect(t, s, "C3, the record is signed by B and names the owner", h1, nil, "unattested")
	if err := os.WriteFile(file, filed[:len(filed)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	expect(t, s, "C3, the record is half-written", h1, nil, "unattested")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	expect(t, s, "C3, the record is absent", h1, nil, "unattested")
	if err := os.Mkdir(file, 0o755); err != nil {
		t.Fatal(err)
	}
	expect(t, s, "C3, the record cannot be read", h1, nil, "unattested")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, filed, 0o644); err != nil {
		t.Fatal(err)
	}
	expect(t, s, "C2, the record is back", h1, nil, "resolves from store")

	// Step (1) is unchanged: a verified tombstone comes first, for every
	// specification, and only for the hash it names.
	tomb, _ := b.RevocationTombstone(h1, addr)
	if _, err := s.Revoke(tomb); err != nil {
		t.Fatal(err)
	}
	expect(t, s, "revoked", h1, nil, "revoked:"+addr)
	expect(t, s, "its sibling", h2, nil, "resolves from store")
}

func TestResolutionRowsByTheWirePath(t *testing.T) {
	keys := newKeys(t, 2)
	owner, b := keys[0], keys[1]
	dir := t.TempDir()
	s := openAt(t, dir, owner, b)
	plain := publish(t, s, specText("plain", `}`), b)
	h1, _, _ := filedUnit(t, s, b, owner, owner)
	wire := func(payload []byte) []byte {
		raw, _ := json.Marshal(signedBy(plane.PayloadType, payload, b))
		return raw
	}

	plane.RemoveEnvFileForTest(t, s, plain)
	expect(t, s, "C1", plain, wire(specText("plain", `}`)), "resolves from wire")

	unitWire := wire(specText("one", unitTail("desk-1", "1")))
	expect(t, s, "C2, the store's envelope is there", h1, unitWire, "resolves from store")
	if err := os.WriteFile(filepath.Join(dir, h1+".env.json"), []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	expect(t, s, "the store's envelope is torn", h1, unitWire, "unattested")
	plane.RemoveEnvFileForTest(t, s, h1)
	if _, err := s.Record("desk-1", 1); err != nil || !s.Pinned(h1) {
		t.Fatalf("the record (%v) and the pin must be in place, or this does not test row C4", err)
	}
	expect(t, s, "C4, pinned, verified and listed", h1, unitWire, "unattested")
}

// The trust root a store is opened under decides whether its records are
// honored. The specifications here are signed by B, so they verify under
// every root that holds B and only the record's answer changes.
func TestTheTrustRootDecidesWhetherARecordIsHonored(t *testing.T) {
	keys := newKeys(t, 3)
	owner, b, c := keys[0], keys[1], keys[2]
	for name, recordKeys := range map[string][]testKeyFile{
		"signed by the owner":                   {owner},
		"signed by C, then the owner":           {c, owner},
		"signed by the owner, then C":           {owner, c},
		"signed by B and C, then the owner":     {b, c, owner},
		"signed by the owner, then by B, twice": {owner, b, b},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			h1, _, _ := filedUnit(t, openAt(t, dir, owner, b), b, owner, recordKeys...)
			expect(t, openAt(t, dir, owner, b), "C2, the root it was filed under", h1, nil, "resolves from store")
			expect(t, openAt(t, dir, owner, b, c), "C2, the root gains C", h1, nil, "resolves from store")
			expect(t, openAt(t, dir, b, c), "C3, the root lacks the owner's key", h1, nil, "unattested")
		})
	}
}

// A grant is bound to the record it resolved under (§2.3), so the answer
// carries the record that was read, and none where none was needed.
func TestResolutionCarriesTheRecordItRead(t *testing.T) {
	keys := newKeys(t, 2)
	owner, attester := keys[0], keys[1]
	s := openAt(t, t.TempDir(), owner, attester)
	plain := publish(t, s, specText("plain", `}`), attester)
	listed, _, addr := filedUnit(t, s, attester, owner, owner)

	res, err := s.Resolve(plain, nil)
	if err != nil || res.Record != nil {
		t.Errorf("a plain specification: record %+v, error %v, want neither", res.Record, err)
	}
	res, err = s.Resolve(listed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.KeyID != attester.KeyID {
		t.Errorf("approving key %s, want %s", res.KeyID, attester.KeyID)
	}
	if r := res.Record; r == nil || r.Address != addr || r.Payload.OwnerKeyID != owner.KeyID || r.Payload.Unit != "desk-1" || r.Payload.Version != 1 {
		t.Errorf("a unit specification: record %+v, want the one at %s", r, addr)
	}
}
