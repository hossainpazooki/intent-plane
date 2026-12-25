// Seat-owned tests for the control seat's unit-record commands. Like the
// authoring seat's tests they build the REAL binary and exec it. The key files
// are the seat's own; fixtures are signed through planetable/authority, which
// this tree's tests may import.
package main_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/authority"
)

var controlBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "control-bin")
	if err != nil {
		panic(err)
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	controlBin = filepath.Join(dir, "control"+exe)
	if out, err := exec.Command("go", "build", "-o", controlBin, ".").CombinedOutput(); err != nil {
		panic("build control: " + err.Error() + "\n" + string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// desk is a store with two keys in its trust root: the record owner's, and B's.
type desk struct {
	t        *testing.T
	dir      string
	store    *plane.Store
	owner, b authority.KeyFile
}

func newDesk(t *testing.T) desk {
	t.Helper()
	d := desk{t: t, dir: t.TempDir()}
	var err error
	if d.owner, err = authority.Keygen(d.path("owner.json")); err != nil {
		t.Fatal(err)
	}
	if d.b, err = authority.Keygen(d.path("b.json")); err != nil {
		t.Fatal(err)
	}
	root, _ := json.Marshal(map[string]any{"keys": map[string]string{d.owner.KeyID: d.owner.Public, d.b.KeyID: d.b.Public}})
	d.write("root.json", root)
	parsed, err := plane.ParseTrustRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if d.store, err = plane.OpenStore(d.path("store"), parsed); err != nil {
		t.Fatal(err)
	}
	return d
}

func (d desk) path(name string) string { return filepath.Join(d.dir, name) }

func (d desk) write(name string, raw []byte) {
	d.t.Helper()
	if err := os.WriteFile(d.path(name), raw, 0o644); err != nil {
		d.t.Fatal(err)
	}
}

func (d desk) read(name string) string {
	d.t.Helper()
	raw, err := os.ReadFile(d.path(name))
	if err != nil {
		d.t.Fatal(err)
	}
	return string(raw)
}

func (d desk) run(args ...string) (string, bool) {
	d.t.Helper()
	out, err := exec.Command(controlBin, args...).CombinedOutput()
	return string(out), err == nil
}

// spec is a shadow draft of action class name, under desk-1 version when
// version is not 0.
func (d desk) spec(name string, version int) []byte {
	d.t.Helper()
	p := plane.SpecPayload{SpecVersion: 1, ActionClass: name, Posture: plane.PostureShadow,
		Criteria: []plane.CriterionSpec{{Name: "alpha", Threshold: 1, Volatility: "stable"}}}
	if version != 0 {
		p.Unit = &plane.UnitRef{Name: "desk-1", Version: version}
	}
	raw, err := json.Marshal(p)
	if err != nil {
		d.t.Fatal(err)
	}
	return raw
}

func (d desk) publish(payload []byte) string {
	d.t.Helper()
	env, _, err := d.b.Attest(payload)
	if err != nil {
		d.t.Fatal(err)
	}
	hash, err := d.store.Publish(env)
	if err != nil {
		d.t.Fatal(err)
	}
	return hash
}

// draftRecord writes a draft of desk-1 version 1's record, owned by owner.
func (d desk) draftRecord(specs ...string) []byte {
	d.t.Helper()
	raw, err := json.Marshal(plane.UnitRecordPayload{RecordVersion: 1, Unit: "desk-1", Version: 1,
		OwnerKeyID: d.owner.KeyID, Specs: specs, Statement: json.RawMessage(`{}`)})
	if err != nil {
		d.t.Fatal(err)
	}
	d.write("record.draft.json", raw)
	return raw
}

// file drafts, attests and publishes the record through the seat's commands.
func (d desk) file(specs ...string) (address string) {
	d.t.Helper()
	draft := d.draftRecord(specs...)
	if out, ok := d.run("attest-record", "-key", d.path("owner.json"), "-draft", d.path("record.draft.json"), "-out", d.path("record.env.json")); !ok {
		d.t.Fatalf("attest-record: %s", out)
	}
	out, ok := d.run("publish-record", "-root", d.path("root.json"), "-store", d.path("store"), "-env", d.path("record.env.json"))
	if !ok || !strings.Contains(out, plane.SpecHash(draft)) {
		d.t.Fatalf("publish-record: %s", out)
	}
	return plane.SpecHash(draft)
}

func (d desk) stop(key string) (string, bool) {
	return d.run("stop", "-key", d.path(key), "-root", d.path("root.json"), "-store", d.path("store"), "-unit", "desk-1", "-version", "1")
}

func TestAttestRecordSignsOnlyForItsOwner(t *testing.T) {
	d := newDesk(t)
	draft := d.draftRecord(d.publish(d.spec("one", 1)))
	out, ok := d.run("attest-record", "-key", d.path("b.json"), "-draft", d.path("record.draft.json"), "-out", d.path("b.env.json"))
	if ok || !strings.Contains(out, "owner_keyid") {
		t.Fatalf("a key that is not the owner's: ok = %v, %s", ok, out)
	}
	if _, err := os.Stat(d.path("b.env.json")); err == nil {
		t.Fatal("a refused attest-record still wrote an envelope")
	}
	if out, ok := d.run("attest-record", "-key", d.path("owner.json"), "-draft", d.path("record.draft.json"), "-out", d.path("env.json")); !ok {
		t.Fatalf("the owner's key: %s", out)
	}
	var env plane.Envelope
	if err := json.Unmarshal([]byte(d.read("env.json")), &env); err != nil {
		t.Fatal(err)
	}
	if payload, err := env.PayloadBytes(); err != nil || string(payload) != string(draft) || env.PayloadType != plane.UnitRecordPayloadType {
		t.Fatalf("the envelope does not carry the draft's bytes as a unit record (%v)", err)
	}
	d.write("record.draft.json", append(draft, '{', '}'))
	if out, ok := d.run("attest-record", "-key", d.path("owner.json"), "-draft", d.path("record.draft.json"), "-out", d.path("env2.json")); ok {
		t.Fatalf("a draft the plane refuses was signed: %s", out)
	}
}

func TestPublishRecordCommandFilesOnce(t *testing.T) {
	d := newDesk(t)
	address := d.file(d.publish(d.spec("one", 1)))
	rec, err := d.store.Record("desk-1", 1)
	if err != nil || rec.Address != address {
		t.Fatalf("Record = %+v, %v; want address %s", rec, err, address)
	}
	if out, ok := d.run("publish-record", "-root", d.path("root.json"), "-store", d.path("store"), "-env", d.path("record.env.json")); ok {
		t.Fatalf("a second publish-record succeeded: %s", out)
	}
}

func TestStopRevokesEveryListedSpecification(t *testing.T) {
	d := newDesk(t)
	specs := []string{d.publish(d.spec("one", 1)), d.publish(d.spec("two", 1)), d.publish(d.spec("three", 1)), d.publish(d.spec("four", 1))}
	plain := d.publish(d.spec("plain", 0))
	// Listed in an order that is not the hashes' own.
	if specs[0] < specs[len(specs)-1] {
		specs[0], specs[len(specs)-1] = specs[len(specs)-1], specs[0]
	}
	address := d.file(specs...)

	// B revoked the second specification earlier, for a reason of its own.
	earlier, err := d.b.RevocationTombstone(specs[1], "earlier")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.store.Revoke(earlier); err != nil {
		t.Fatal(err)
	}
	tombstone := func(hash string) string { return filepath.Join("store", hash+".revoked.json") }
	before := d.read(tombstone(specs[1]))

	out, ok := d.stop("owner.json")
	if !ok {
		t.Fatalf("stop: %s", out)
	}
	last := -1
	for i, hash := range specs {
		at := strings.Index(out, hash)
		if at <= last {
			t.Errorf("specification %d is not reported in listed order:\n%s", i, out)
		}
		last = at
		wantRef, wantKey := address, d.owner.KeyID
		if i == 1 {
			wantRef, wantKey = "earlier", d.b.KeyID
		}
		if ref, key, found := d.store.TombstoneOf(hash); !found || ref != wantRef || key != wantKey {
			t.Errorf("specification %d: tombstone ref %q by %q (%v), want %q by %q", i, ref, key, found, wantRef, wantKey)
		}
	}
	if d.read(tombstone(specs[1])) != before {
		t.Error("stop rewrote the tombstone of a specification that was already revoked")
	}
	if _, err := d.store.Resolve(plain, nil); err != nil {
		t.Errorf("a specification the record does not list: %v", err)
	}

	// Again: nothing is left to revoke, nothing is rewritten, and it is still a success.
	first := d.read(tombstone(specs[0]))
	if out, ok := d.stop("owner.json"); !ok {
		t.Fatalf("second stop: %s", out)
	}
	if d.read(tombstone(specs[0])) != first {
		t.Error("a second stop rewrote a tombstone")
	}
}

func TestStopRefusesWithoutTheRecordOwnersKey(t *testing.T) {
	d := newDesk(t)
	hash := d.publish(d.spec("one", 1))
	if out, ok := d.stop("owner.json"); ok {
		t.Fatalf("stop with no record filed: %s", out)
	}
	d.file(hash)
	out, ok := d.stop("b.json")
	if ok || !strings.Contains(out, "owner_keyid") {
		t.Fatalf("stop with another trust-root key: ok = %v, %s", ok, out)
	}
	if out, ok := d.run("stop", "-key", d.path("owner.json"), "-root", d.path("root.json"), "-store", d.path("store"), "-unit", "desk-1"); ok {
		t.Fatalf("stop with no -version: %s", out)
	}
	if _, revoked := d.store.RevokedRef(hash); revoked {
		t.Fatal("a refused stop revoked something")
	}
}

// One tombstone cannot be written: the command says which hash is not revoked
// and exits non-zero, having revoked the others.
func TestStopFailsWhenAHashDoesNotAnswerRevoked(t *testing.T) {
	d := newDesk(t)
	h1, h2 := d.publish(d.spec("one", 1)), d.publish(d.spec("two", 1))
	d.file(h1, h2)
	if err := os.Mkdir(d.path(filepath.Join("store", h1+".revoked.json")), 0o755); err != nil {
		t.Fatal(err)
	}
	out, ok := d.stop("owner.json")
	if ok {
		t.Fatalf("stop exited zero with %s not revoked:\n%s", h1, out)
	}
	if !strings.Contains(out, "does not answer revoked for "+h1) || strings.Contains(out, "does not answer revoked for "+h2) {
		t.Errorf("the message does not name the one hash that is not revoked:\n%s", out)
	}
	if _, revoked := d.store.RevokedRef(h2); !revoked {
		t.Error("the other specification was not revoked")
	}
}

func TestPromoteReissuesAUnitSpecificationUnderAGreaterVersion(t *testing.T) {
	d := newDesk(t)
	promote := func(draft []byte, more ...string) (string, bool) {
		d.write("draft.json", draft)
		return d.run(append([]string{"promote", "-key", d.path("owner.json"), "-draft", d.path("draft.json"), "-out", d.path("env.json")}, more...)...)
	}
	for name, more := range map[string][]string{
		"no -unit-version": nil,
		"the same version": {"-unit-version", "2"},
		"a lower version":  {"-unit-version", "1"},
		"not a number":     {"-unit-version", "next"},
	} {
		if out, ok := promote(d.spec("one", 2), more...); ok {
			t.Errorf("%s: %s", name, out)
		}
	}
	if out, ok := promote(d.spec("one", 0), "-unit-version", "3"); ok {
		t.Errorf("a draft that names no unit: %s", out)
	}
	if _, err := os.Stat(d.path("env.json")); err == nil {
		t.Fatal("a refused promote still wrote an envelope")
	}
	if out, ok := promote(d.spec("one", 2), "-unit-version", "3"); !ok {
		t.Fatalf("a greater version: %s", out)
	}
	var env plane.Envelope
	if err := json.Unmarshal([]byte(d.read("env.json")), &env); err != nil {
		t.Fatal(err)
	}
	payload, err := env.PayloadBytes()
	if err != nil {
		t.Fatal(err)
	}
	p, err := plane.ParseSpecPayload(payload)
	if err != nil || p.Posture != plane.PostureEnforce || p.Unit == nil || *p.Unit != (plane.UnitRef{Name: "desk-1", Version: 3}) {
		t.Fatalf("promoted to %+v (%v), want enforce under desk-1 version 3", p, err)
	}
}

// A version above the contract's bound is refused by the flag that carries it.
// The message is compared because the plane would refuse the number later too.
func TestVersionFlagsRefuseAboveTheBound(t *testing.T) {
	d := newDesk(t)
	d.file(d.publish(d.spec("one", 1)))
	d.write("draft.json", d.spec("one", 2))
	promote := func(version string) (string, bool) {
		return d.run("promote", "-key", d.path("owner.json"), "-draft", d.path("draft.json"), "-out", d.path("env.json"), "-unit-version", version)
	}
	if out, ok := promote("2147483648"); ok || !strings.Contains(out, `control: -unit-version "2147483648": want a whole number`) {
		t.Errorf("promote: ok = %v, %s", ok, out)
	}
	if _, err := os.Stat(d.path("env.json")); err == nil {
		t.Error("a refused promote still wrote an envelope")
	}
	if out, ok := promote("2147483647"); !ok {
		t.Errorf("promote to the greatest version: %s", out)
	}
	out, ok := d.run("stop", "-key", d.path("owner.json"), "-root", d.path("root.json"), "-store", d.path("store"), "-unit", "desk-1", "-version", "2147483648")
	if ok || !strings.Contains(out, `control: -version "2147483648": want a whole number`) {
		t.Errorf("stop: ok = %v, %s", ok, out)
	}
}
