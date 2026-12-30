package plane_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// unitTail is the end of a unit specification's payload for specText.
func unitTail(unit, version string) string {
	return `,"unit":{"name":"` + unit + `","version":` + version + `}}`
}

func fileRecord(s *plane.Store, payload []byte, keys ...testKeyFile) (string, error) {
	return s.PublishRecord(signedBy(plane.UnitRecordPayloadType, payload, keys...))
}

var ownTombstoneRe = regexp.MustCompile(`^[0-9a-f]{64}\.revoked\.[0-9a-f]{64}\.json$`)

// noStray fails if the folder holds a file outside the store's five patterns.
func noStray(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".env.json") && !strings.HasSuffix(n, ".pin") &&
			!strings.HasSuffix(n, ".revoked.json") && !ownTombstoneRe.MatchString(n) && !strings.HasSuffix(n, ".record.json") {
			t.Errorf("left in the store: %s", n)
		}
	}
}

func TestPublishRecordRefuses(t *testing.T) {
	keys := newKeys(t, 3)
	owner, b, stranger := keys[0], keys[1], keys[2]
	dir := t.TempDir()
	s := openAt(t, dir, owner, b)

	h1 := publish(t, s, specText("one", unitTail("desk-1", "1")), b)
	revoked := publish(t, s, specText("revoked", unitTail("desk-1", "1")), b)
	tomb, _ := b.RevocationTombstone(revoked, "")
	if _, err := s.Revoke(tomb); err != nil {
		t.Fatal(err)
	}
	plain := publish(t, s, specText("plain", `}`), b)
	otherUnit := publish(t, s, specText("one", unitTail("desk-2", "1")), b)
	otherVersion := publish(t, s, specText("one", unitTail("desk-1", "2")), b)
	torn := publish(t, s, specText("torn", unitTail("desk-1", "1")), b)
	renamed := strings.Repeat("c", 64)
	unknown := strings.Repeat("d", 64)

	body, err := os.ReadFile(filepath.Join(dir, h1+".env.json"))
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{torn: body[:20], renamed: body} {
		if err := os.WriteFile(filepath.Join(dir, name+".env.json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A valid unit specification whose only signer is outside the root.
	foreignDir := t.TempDir()
	foreign := publish(t, openAt(t, foreignDir, stranger), specText("foreign", unitTail("desk-1", "1")), stranger)
	raw, err := os.ReadFile(filepath.Join(foreignDir, foreign+".env.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, foreign+".env.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	list := func(specs ...string) []byte { return recordText("desk-1", 1, owner.KeyID, specs...) }
	for _, tc := range []struct {
		name    string
		payload []byte
		keys    []testKeyFile
	}{
		{"not signed by its owner", list(h1), []testKeyFile{b}},
		{"an owner outside the root", recordText("desk-1", 1, stranger.KeyID, h1), []testKeyFile{stranger}},
		{"a payload that does not parse", append(list(h1), '{', '}'), []testKeyFile{owner}},
		{"lists a hash with no envelope", list(h1, unknown), []testKeyFile{owner}},
		{"lists a torn envelope", list(h1, torn), []testKeyFile{owner}},
		{"lists an envelope no root key signed", list(h1, foreign), []testKeyFile{owner}},
		{"lists a name whose envelope hashes to another", list(h1, renamed), []testKeyFile{owner}},
		{"lists a specification with no unit", list(h1, plain), []testKeyFile{owner}},
		{"lists another unit's specification", list(h1, otherUnit), []testKeyFile{owner}},
		{"lists another version's specification", list(h1, otherVersion), []testKeyFile{owner}},
		{"lists a revoked specification", list(h1, revoked), []testKeyFile{owner}},
	} {
		if addr, err := fileRecord(s, tc.payload, tc.keys...); err == nil {
			t.Errorf("%s: filed as %s", tc.name, addr)
		}
		if _, err := os.Stat(recordFile(dir, "desk-1", 1)); err == nil {
			t.Fatalf("%s: a record file appeared", tc.name)
		}
	}
	noStray(t, dir)

	// The control: the same store files the record that lists only h1.
	if _, err := fileRecord(s, list(h1), owner); err != nil {
		t.Fatalf("the well-formed record: %v", err)
	}
}

func TestPublishRecordFilesOnce(t *testing.T) {
	keys := newKeys(t, 2)
	owner, b := keys[0], keys[1]
	dir := t.TempDir()
	s := openAt(t, dir, owner, b)
	h := publish(t, s, specText("one", unitTail("desk-1", "1")), b)
	payload := recordText("desk-1", 1, owner.KeyID, h)

	addr, err := fileRecord(s, payload, owner)
	if err != nil || addr != plane.SpecHash(payload) {
		t.Fatalf("PublishRecord = %s, %v; want the payload's address", addr, err)
	}
	noStray(t, dir)
	before, err := os.ReadFile(recordFile(dir, "desk-1", 1))
	if err != nil {
		t.Fatal(err)
	}
	// The gate may run as another user: a record is as readable as a spec.
	record, _ := os.Stat(recordFile(dir, "desk-1", 1))
	spec, _ := os.Stat(filepath.Join(dir, h+".env.json"))
	if record.Mode() != spec.Mode() {
		t.Errorf("record mode %v, spec envelope mode %v", record.Mode(), spec.Mode())
	}

	for name, again := range map[string]struct {
		payload []byte
		key     testKeyFile
	}{
		"the same record":         {payload, owner},
		"a record by another key": {recordText("desk-1", 1, b.KeyID, h), b},
	} {
		if _, err := fileRecord(s, again.payload, again.key); !errors.Is(err, plane.ErrExists) {
			t.Errorf("%s: err = %v, want ErrExists", name, err)
		}
		after, err := os.ReadFile(recordFile(dir, "desk-1", 1))
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("%s changed the filed record (%v)", name, err)
		}
	}
	noStray(t, dir)
}

// A file that is not a record still holds its name: filing never replaces.
func TestPublishRecordDoesNotReplaceAnyFile(t *testing.T) {
	owner := newKeys(t, 1)[0]
	dir := t.TempDir()
	s := openAt(t, dir, owner)
	h := publish(t, s, specText("one", unitTail("desk-1", "1")), owner)
	if err := os.WriteFile(recordFile(dir, "desk-1", 1), []byte("not a record"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := fileRecord(s, recordText("desk-1", 1, owner.KeyID, h), owner); !errors.Is(err, plane.ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
	if raw, _ := os.ReadFile(recordFile(dir, "desk-1", 1)); string(raw) != "not a record" {
		t.Fatalf("the file became %q", raw)
	}
}

// A filing interrupted between its link and its cleanup leaves a temporary
// name that is a second link to the filed record. Written again, it would
// change the record. So each filing uses a name no other used.
func TestLeftoverTemporaryFileCannotChangeAFiledRecord(t *testing.T) {
	keys := newKeys(t, 2)
	owner, b := keys[0], keys[1]
	dir := t.TempDir()
	s := openAt(t, dir, owner, b)
	h := publish(t, s, specText("one", unitTail("desk-1", "1")), b)
	addr, err := fileRecord(s, recordText("desk-1", 1, owner.KeyID, h), owner)
	if err != nil {
		t.Fatal(err)
	}
	leftover, err := plane.TempRecordNameForTest()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Link(recordFile(dir, "desk-1", 1), filepath.Join(dir, leftover)); err != nil {
		t.Fatal(err)
	}
	if _, err := fileRecord(s, recordText("desk-1", 1, b.KeyID, h), b); !errors.Is(err, plane.ErrExists) {
		t.Errorf("second filing: err = %v, want ErrExists", err)
	}
	rec, err := s.Record("desk-1", 1)
	if err != nil || rec.Address != addr || rec.Payload.OwnerKeyID != owner.KeyID {
		t.Fatalf("the filed record is now %+v (%v), want %s owned by %s", rec, err, addr, owner.KeyID)
	}
	// Nor does the leftover keep another record from being filed.
	h2 := publish(t, s, specText("one", unitTail("desk-1", "2")), b)
	if _, err := fileRecord(s, recordText("desk-1", 2, owner.KeyID, h2), owner); err != nil {
		t.Errorf("filing version 2 beside a leftover file: %v", err)
	}
	if next, _ := plane.TempRecordNameForTest(); next == leftover {
		t.Errorf("the temporary name repeats: %s", next)
	}
}
