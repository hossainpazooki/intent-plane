package plane_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// PayloadUnit answers from the bytes of the store's own envelope (§2.6, the
// seats). The hash fixes the payload, so a signature adds nothing to what the
// payload names, and the trust root is not asked.
func TestPayloadUnitReadsTheBytesAlone(t *testing.T) {
	keys := newKeys(t, 2)
	inRoot, stranger := keys[0], keys[1]
	unit, plain := specText("one", unitTail("desk-1", "3")), specText("one", `}`)
	badName, badVersion := specText("one", unitTail("Desk", "3")), specText("one", unitTail("desk-1", "0"))
	desk1 := plane.UnitRef{Name: "desk-1", Version: 3}
	file := func(env plane.Envelope) []byte {
		raw, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	spec := func(payload []byte, signers ...testKeyFile) []byte {
		return file(signedBy(plane.PayloadType, payload, signers...))
	}
	notBase64 := signedBy(plane.PayloadType, unit, inRoot)
	notBase64.Payload = "*"
	for _, tc := range []struct {
		name         string
		hash         string
		raw          []byte // nil: no file
		want         plane.UnitRef
		named, shown bool
	}{
		{"a unit specification", plane.SpecHash(unit), spec(unit, inRoot), desk1, true, true},
		{"signed by no key of the root", plane.SpecHash(unit), spec(unit, stranger), desk1, true, true},
		{"signed by nobody", plane.SpecHash(unit), spec(unit), desk1, true, true},
		{"a plain specification", plane.SpecHash(plain), spec(plain, inRoot), plane.UnitRef{}, false, true},
		{"a plain specification signed by no key of the root", plane.SpecHash(plain), spec(plain, stranger), plane.UnitRef{}, false, true},
		{"no file", plane.SpecHash(unit), nil, plane.UnitRef{}, false, false},
		{"not an envelope", plane.SpecHash(unit), spec(unit, inRoot)[:40], plane.UnitRef{}, false, false},
		{"a payload that is not base64", plane.SpecHash(unit), file(notBase64), plane.UnitRef{}, false, false},
		{"another payload type", plane.SpecHash(unit), file(signedBy(plane.UnitRecordPayloadType, unit, inRoot)), plane.UnitRef{}, false, false},
		{"a payload that does not hash to the name", plane.SpecHash(plain), spec(unit, inRoot), plane.UnitRef{}, false, false},
		{"a unit name the parser refuses", plane.SpecHash(badName), spec(badName, inRoot), plane.UnitRef{}, false, false},
		{"a unit version the parser refuses", plane.SpecHash(badVersion), spec(badVersion, inRoot), plane.UnitRef{}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, inRoot)
			if tc.raw != nil {
				if err := os.WriteFile(filepath.Join(dir, tc.hash+".env.json"), tc.raw, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got, named, shown := s.PayloadUnit(tc.hash); got != tc.want || named != tc.named || shown != tc.shown {
				t.Errorf("PayloadUnit = %+v, %v, %v; want %+v, %v, %v", got, named, shown, tc.want, tc.named, tc.shown)
			}
		})
	}
	if _, _, shown := openAt(t, t.TempDir(), inRoot).PayloadUnit("../" + strings.Repeat("a", 64)); shown {
		t.Error("shown for text that is not a hash")
	}
}
