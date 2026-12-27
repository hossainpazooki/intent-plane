package plane_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// Helpers shared by the unit tests of this package. Keys and envelopes are
// test-local, like testKeyFile: the plane verifies what applications sign.

func rootOf(keys ...testKeyFile) plane.TrustRoot {
	root := plane.TrustRoot{Keys: map[string]ed25519.PublicKey{}}
	for _, k := range keys {
		root.Keys[k.KeyID] = k.public
	}
	return root
}

func newKeys(t *testing.T, n int) []testKeyFile {
	t.Helper()
	keys := make([]testKeyFile, n)
	for i := range keys {
		keys[i], _ = testKey(t)
	}
	return keys
}

func openAt(t *testing.T, dir string, keys ...testKeyFile) *plane.Store {
	t.Helper()
	s, err := plane.OpenStore(dir, rootOf(keys...))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// signedBy wraps payload in an envelope signed by each key, in order.
func signedBy(payloadType string, payload []byte, keys ...testKeyFile) plane.Envelope {
	env := plane.Envelope{PayloadType: payloadType, Payload: base64.StdEncoding.EncodeToString(payload)}
	for _, k := range keys {
		one, _ := k.sign(payloadType, payload)
		env.Signatures = append(env.Signatures, one.Signatures...)
	}
	return env
}

// specText is a valid spec payload whose object ends with the text tail, which
// starts with "," or "}". The action class makes its bytes, and so its hash,
// distinct.
func specText(actionClass, tail string) []byte {
	return []byte(`{"spec_version":1,"action_class":"` + actionClass + `","enforcement_posture":"enforce",` +
		`"criteria":[{"name":"alpha","threshold":1,"volatility":"stable"}]` + tail)
}

func publish(t *testing.T, s *plane.Store, payload []byte, key testKeyFile) string {
	t.Helper()
	hash, err := s.Publish(signedBy(plane.PayloadType, payload, key))
	if err != nil {
		t.Fatalf("publish %s: %v", payload, err)
	}
	return hash
}

// answer renders what Resolve answers as one word a table can compare.
func answer(s *plane.Store, hash string, wire []byte) string {
	res, err := s.Resolve(hash, wire)
	var revoked plane.RevokedError
	switch {
	case err == nil:
		return "resolves from " + res.Source
	case errors.As(err, &revoked):
		return "revoked:" + revoked.Ref
	case errors.Is(err, plane.ErrUnattested):
		return "unattested"
	}
	return "error: " + err.Error()
}

func TestUnitMemberRows(t *testing.T) {
	const unit = `"unit":{"name":"desk-1","version":1}`
	cases := []struct {
		row, name string
		payload   []byte
	}{
		{"P1", "no such member", specText("a", `}`)},
		{"P1", "no such member, then another object that holds one", specText("a", `}{`+unit+`}`)},
		{"P1", "no such member, then text that is not JSON", specText("a", `} x`)},
		{"P1", "a payload that is the literal null", []byte(`null`)},
		{"P2", "the one form", specText("a", `,`+unit+`}`)},
		{"P2", "the one form, then white space", specText("a", `,`+unit+"} \n")},
		{"P2", "the same name through a JSON escape", specText("a", `,"\u0075nit":{"name":"desk-1","version":1}}`)},
		{"P2", "the longest name", specText("a", `,"unit":{"name":"`+strings.Repeat("a", 63)+`","version":1}}`)},
		{"P3", "null", specText("a", `,"unit":null}`)},
		{"P3", "repeated, a null last", specText("a", `,`+unit+`,"unit":null}`)},
		{"P3", "repeated, a null first", specText("a", `,"unit":null,`+unit+`}`)},
		{"P3", "repeated, two objects", specText("a", `,`+unit+`,`+unit+`}`)},
		{"P3", "upper case", specText("a", `,"UNIT":{"name":"desk-1","version":1}}`)},
		{"P3", "mixed case", specText("a", `,"Unit":{"name":"desk-1","version":1}}`)},
		{"P3", "both spellings", specText("a", `,`+unit+`,"Unit":{"name":"desk-2","version":1}}`)},
		{"P3", "followed by another object", specText("a", `,`+unit+`}{}`)},
		{"P3", "followed by text that is not JSON", specText("a", `,`+unit+`} x`)},
		{"P3", "a string", specText("a", `,"unit":"desk-1"}`)},
		{"P3", "an array", specText("a", `,"unit":[{"name":"desk-1","version":1}]}`)},
		{"P3", "an empty object", specText("a", `,"unit":{}}`)},
		{"P3", "no version", specText("a", `,"unit":{"name":"desk-1"}}`)},
		{"P3", "no name", specText("a", `,"unit":{"version":1}}`)},
		{"P3", "an extra inner member", specText("a", `,"unit":{"name":"desk-1","version":1,"x":1}}`)},
		{"P3", "a repeated inner member", specText("a", `,"unit":{"name":"desk-1","name":"desk-2","version":1}}`)},
		{"P3", "a mis-cased inner member", specText("a", `,"unit":{"Name":"desk-1","version":1}}`)},
		{"P3", "a null inner member", specText("a", `,"unit":{"name":"desk-1","version":1,"version":null}}`)},
		{"P3", "an inner member that is only null", specText("a", `,"unit":{"name":null,"version":1}}`)},
		{"P3", "version zero", specText("a", `,"unit":{"name":"desk-1","version":0}}`)},
		{"P3", "a fractional version", specText("a", `,"unit":{"name":"desk-1","version":1.5}}`)},
		{"P3", "a version in quotes", specText("a", `,"unit":{"name":"desk-1","version":"1"}}`)},
		{"P3", "an empty name", specText("a", `,"unit":{"name":"","version":1}}`)},
		{"P3", "an upper-case name", specText("a", `,"unit":{"name":"Desk","version":1}}`)},
		{"P3", "a name that starts with '-'", specText("a", `,"unit":{"name":"-desk","version":1}}`)},
		{"P3", "a name that holds a path", specText("a", `,"unit":{"name":"../desk","version":1}}`)},
		{"P3", "a name of 64 characters", specText("a", `,"unit":{"name":"`+strings.Repeat("a", 64)+`","version":1}}`)},
	}
	for _, c := range cases {
		t.Run(c.row+" "+c.name, func(t *testing.T) {
			p, err := plane.ParseSpecPayload(c.payload)
			switch c.row {
			case "P1":
				if err != nil || p.Unit != nil {
					t.Fatalf("err = %v, unit = %+v; want it to parse with no unit", err, p.Unit)
				}
			case "P2":
				if err != nil || p.Unit == nil || p.Unit.Version != 1 {
					t.Fatalf("err = %v, unit = %+v; want a unit specification", err, p.Unit)
				}
			case "P3":
				if err == nil {
					t.Fatalf("parsed with unit = %+v; want a refusal", p.Unit)
				}
			}
		})
	}
}

// Row P2 decides the member only: every other rule of the payload still holds.
func TestUnitMemberLeavesTheOtherRules(t *testing.T) {
	const unit = `"unit":{"name":"desk-1","version":1}`
	for name, payload := range map[string]string{
		"an unknown member":           `{"spec_version":1,"bogus":1,` + unit + `}`,
		"a colon in a criterion name": `{"spec_version":1,"criteria":[{"name":"a:b"}],` + unit + `}`,
		"a repeated criterion name":   `{"spec_version":1,"criteria":[{"name":"a"},{"name":"a"}],` + unit + `}`,
		"a wrong-typed spec_version":  `{"spec_version":"one",` + unit + `}`,
	} {
		if _, err := plane.ParseSpecPayload([]byte(payload)); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

// The plane does not read what follows a payload's object: a plain payload
// followed by an object that carries a unit member is row P1, and resolves as
// it did before the amendment.
func TestPlainPayloadFollowedByAUnitObjectIsRowP1(t *testing.T) {
	key := newKeys(t, 1)[0]
	s := openAt(t, t.TempDir(), key)
	payload := specText("a", `}{"unit":{"name":"desk-1","version":1}}`)
	hash := publish(t, s, payload, key)
	if got := answer(s, hash, nil); got != "resolves from store" {
		t.Errorf("store path: %s", got)
	}
	plane.RemoveEnvFileForTest(t, s, hash)
	wire, _ := json.Marshal(signedBy(plane.PayloadType, payload, key))
	if got := answer(s, hash, wire); got != "resolves from wire" {
		t.Errorf("wire path: %s", got)
	}
}

// A unit specification with no record is row C3 by the store path and row C4
// by the wire path, with its pin in place.
func TestUnitSpecificationWithoutARecordIsUnattested(t *testing.T) {
	key := newKeys(t, 1)[0]
	s := openAt(t, t.TempDir(), key)
	payload := specText("a", `,"unit":{"name":"desk-1","version":1}}`)
	hash := publish(t, s, payload, key)
	wire, _ := json.Marshal(signedBy(plane.PayloadType, payload, key))
	if got := answer(s, hash, wire); got != "unattested" {
		t.Errorf("C3, store path: %s", got)
	}
	plane.RemoveEnvFileForTest(t, s, hash)
	if !s.Pinned(hash) {
		t.Fatal("the pin must be in place, or this does not test row C4")
	}
	if got := answer(s, hash, wire); got != "unattested" {
		t.Errorf("C4, wire path: %s", got)
	}
}
