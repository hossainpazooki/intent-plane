package plane_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// The trust root's file: one reading, and a digest of its bytes, which every
// grant names (CONTRACT.md §2.3, §2.5).

func digestOf(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

// publicText is a key as the trust root's file has it.
func publicText(k testKeyFile) string {
	return `"` + base64.StdEncoding.EncodeToString(k.public) + `"`
}

func TestATrustRootHoldsTheDigestOfItsBytes(t *testing.T) {
	a, _ := testKey(t)
	key := `"` + a.KeyID + `":` + publicText(a)
	seen := map[string]bool{}
	for _, text := range []string{
		`{"keys":{` + key + `}}`,
		`{"keys":{` + key + `}}` + "\n",
		`{"keys":{` + key + `}}` + "\r\n",
		"\t{ \"keys\": {\n  " + key + "\n} }",
		`{"\u006beys":{` + key + `}}`,
		`{"keys":{}}`,
	} {
		raw := []byte(text)
		root, err := plane.ParseTrustRoot(raw)
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if want := digestOf(raw); root.SHA256 != want {
			t.Errorf("%q: the digest is %q, want %s", text, root.SHA256, want)
		}
		seen[root.SHA256] = true
	}
	if len(seen) != 6 {
		t.Errorf("six files have %d digests", len(seen))
	}
}

func TestATrustRootHasOneReading(t *testing.T) {
	first, _ := testKey(t)
	second, _ := testKey(t)
	a, b := publicText(first), publicText(second)
	for name, text := range map[string]string{
		"keys twice":                     `{"keys":{"a":` + a + `},"keys":{"b":` + b + `}}`,
		"keys twice, the same":           `{"keys":{"a":` + a + `},"keys":{"a":` + a + `}}`,
		"keys twice, one by an escape":   `{"keys":{"a":` + a + `},"\u006beys":{"b":` + b + `}}`,
		"keys, then null":                `{"keys":{"a":` + a + `},"keys":null}`,
		"beside it in capitals":          `{"keys":{"a":` + a + `},"KEYS":{"b":` + b + `}}`,
		"beside it, the capitals first":  `{"KEYS":{"b":` + b + `},"keys":{"a":` + a + `}}`,
		"beside it with one capital":     `{"keys":{"a":` + a + `},"Keys":{}}`,
		"beside it with a Kelvin sign":   `{"keys":{"a":` + a + `},"\u212aeys":{"b":` + b + `}}`,
		"beside it with a long s":        `{"keys":{"a":` + a + `},"key\u017f":{"b":` + b + `}}`,
		"in capitals alone":              `{"KEYS":{"a":` + a + `}}`,
		"with a long s alone":            `{"key` + "\u017f" + `":{"a":` + a + `}}`,
		"one key id twice":               `{"keys":{"a":` + a + `,"a":` + b + `}}`,
		"one key id twice, by an escape": `{"keys":{"a":` + a + `,"\u0061":` + b + `}}`,
		"one key id twice, the same key": `{"keys":{"a":` + a + `,"a":` + a + `}}`,
		"another member twice":           `{"note":"x","keys":{"a":` + a + `},"note":"y"}`,
		"another one, in capitals too":   `{"note":"x","keys":{"a":` + a + `},"NOTE":"y"}`,
		"a key id that is no UTF-8":      `{"keys":{"a":` + a + `,"b` + "\xff" + `":` + b + `}}`,
		"another text that is no UTF-8":  `{"note":"` + "\xff" + `","keys":{"a":` + a + `}}`,
		"a key id with half a pair":      `{"keys":{"a":` + a + `,"b\ud83d":` + b + `}}`,
		"the other half alone":           `{"keys":{"\udd11":` + b + `}}`,
		"a key id with U+FFFD":           `{"keys":{"a":` + a + `,"b` + "\ufffd" + `":` + b + `}}`,
	} {
		if root, err := plane.ParseTrustRoot([]byte(text)); err == nil {
			t.Errorf("%s: %s is read as %+v", name, text, root)
		}
	}

	// A key id is any text (§2.3, §2.6): it is a name in this file and no member
	// that the contract spells.
	for _, id := range []string{"", "a", "Approver-1", "THE DESK", "Zoë", "keys", "KEYS", "a\nb", "\U0001F511", "\u017f"} {
		quoted, err := json.Marshal(id)
		if err != nil {
			t.Fatal(err)
		}
		text := `{"keys":{` + string(quoted) + `:` + a + `,"another":` + b + `}}`
		root, err := plane.ParseTrustRoot([]byte(text))
		if err != nil || len(root.Keys) != 2 || !root.Keys[id].Equal(first.public) || !root.Keys["another"].Equal(second.public) {
			t.Errorf("the key id %q: %+v, %v", id, root, err)
		}
	}
	for name, text := range map[string]string{
		"one key under two ids": `{"keys":{"a":` + a + `,"b":` + a + `}}`,
		"a member of its own":   `{"note":"kept by the desk","keys":{"a":` + a + `}}`,
		"a whole pair":          `{"keys":{"a":` + a + `,"\ud83d\udd11":` + b + `}}`,
	} {
		if root, err := plane.ParseTrustRoot([]byte(text)); err != nil || !root.Keys["a"].Equal(first.public) {
			t.Errorf("%s: %+v, %v", name, root, err)
		}
	}
	two := `{"keys":{"a":` + a + `,"A":` + b + `}}`
	if root, err := plane.ParseTrustRoot([]byte(two)); err != nil || !root.Keys["a"].Equal(first.public) || !root.Keys["A"].Equal(second.public) {
		t.Errorf("two key ids that differ in letter case: %+v, %v", root, err)
	}
}

// The digest that a grant names comes with the resolution, by each of its ways.
func TestBindingsTrustRootComesWithTheResolution(t *testing.T) {
	keys := newKeys(t, 2)
	owner, attester := keys[0], keys[1]
	dir := t.TempDir()
	raw := []byte("{ \"keys\": {\n\"" + owner.KeyID + `":` + publicText(owner) + `,"` + attester.KeyID + `":` + publicText(attester) + "} }\n\n")
	root, err := plane.ParseTrustRoot(raw)
	if err != nil {
		t.Fatal(err)
	}
	s, err := plane.OpenStore(dir, root)
	if err != nil {
		t.Fatal(err)
	}
	stored := publish(t, s, specText("stored", `}`), attester)
	sent := publish(t, s, specText("sent", `}`), attester)
	inUnit, _, _ := filedUnit(t, s, attester, owner, owner)
	plane.RemoveEnvFileForTest(t, s, sent)
	wire, err := json.Marshal(signedBy(plane.PayloadType, specText("sent", `}`), attester))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, hash, source string
		wire               []byte
	}{{"a stored policy", stored, "store", nil}, {"a pinned one from the wire", sent, "wire", wire}, {"one of a unit", inUnit, "store", nil}} {
		res, err := s.Resolve(c.hash, c.wire)
		if err != nil || res.Source != c.source || res.TrustRoot != digestOf(raw) {
			t.Errorf("%s: from %q under the trust root %q, %v; want %q and %s", c.name, res.Source, res.TrustRoot, err, c.source, digestOf(raw))
		}
	}
}
