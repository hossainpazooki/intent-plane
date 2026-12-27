package plane_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// specVersionForms are the ways a specification can hold spec_version, as text
// because some values do not fit an int on every build. unit says whether a
// unit specification that holds it so is accepted (§2.6, row P2: the digit 1,
// once, spelled so). plain is what a plain specification that holds it so
// parses to, "" when it is refused: the decoder's own answer, which the
// amendment does not change. wide marks a value that only a 64-bit int holds,
// so there the plain answer is the build's.
var specVersionForms = []struct {
	name, members string
	unit          bool
	plain         string
	wide          bool
}{
	{name: "1", members: `"spec_version":1,`, unit: true, plain: "1"},
	{name: "1 with white space around it", members: `"spec_version" : 1 ,`, unit: true, plain: "1"},
	{name: "1 under the same name through a JSON escape", members: `"\u0073pec_version":1,`, unit: true, plain: "1"},
	{name: "2", members: `"spec_version":2,`, plain: "2"},
	{name: "0", members: `"spec_version":0,`, plain: "0"},
	{name: "-1", members: `"spec_version":-1,`, plain: "-1"},
	{name: "no such member", members: ``, plain: "0"},
	{name: "null", members: `"spec_version":null,`, plain: "0"},
	{name: "1.0", members: `"spec_version":1.0,`},
	{name: "1e0", members: `"spec_version":1e0,`},
	{name: "2147483648", members: `"spec_version":2147483648,`, plain: "2147483648", wide: true},
	{name: "-2147483649", members: `"spec_version":-2147483649,`, plain: "-2147483649", wide: true},
	{name: "repeated, 1 twice", members: `"spec_version":1,"spec_version":1,`, plain: "1"},
	{name: "repeated, 1 first", members: `"spec_version":1,"spec_version":2,`, plain: "2"},
	{name: "repeated, 1 last", members: `"spec_version":2,"spec_version":1,`, plain: "1"},
	{name: "another letter case", members: `"Spec_Version":1,`, plain: "1"},
	{name: "both letter cases", members: `"spec_version":1,"SPEC_VERSION":2,`, plain: "2"},
	// The decoder also reads U+017F, the long s, as an s.
	{name: "1, then a long s", members: `"spec_version":1,"\u017fpec_version":2147483648,`, plain: "2147483648", wide: true},
}

// withSpecVersion is specText with members in the place of its spec_version.
func withSpecVersion(t *testing.T, members, tail string) []byte {
	t.Helper()
	const one = `"spec_version":1,`
	payload := string(specText("a", tail))
	if strings.Count(payload, one) != 1 {
		t.Fatalf("%s is not once in %s", one, payload)
	}
	return []byte(strings.Replace(payload, one, members, 1))
}

func TestUnitSpecificationSpecVersion(t *testing.T) {
	for _, f := range specVersionForms {
		p, err := plane.ParseSpecPayload(withSpecVersion(t, f.members, unitTail("desk-1", "1")))
		if (err == nil) != f.unit {
			t.Errorf("spec_version %s: err = %v, want accepted = %v", f.name, err, f.unit)
		}
		if err == nil && (p.Unit == nil || f.unit && p.SpecVersion != 1) {
			t.Errorf("spec_version %s: parsed as %+v", f.name, p)
		}
	}
}

// Row P1: a plain specification answers for spec_version as it did before the
// amendment, whatever the value.
func TestPlainSpecificationSpecVersionIsAsBefore(t *testing.T) {
	for _, f := range specVersionForms {
		want := f.plain
		if f.wide && strconv.IntSize == 32 {
			want = ""
		}
		got := ""
		p, err := plane.ParseSpecPayload(withSpecVersion(t, f.members, `}`))
		if err == nil {
			got = strconv.Itoa(p.SpecVersion)
		}
		if got != want {
			t.Errorf("spec_version %s: parsed to %q (err = %v), want %q", f.name, got, err, want)
		}
	}
}

// A record's member names follow the member's rule (§2.6): a JSON escape that
// denotes the same characters is the same name.
func TestUnitRecordMemberNameThroughAnEscape(t *testing.T) {
	good := string(recordText("desk-1", 1, "k", strings.Repeat("a", 64)))
	escaped := strings.Replace(good, `"owner_keyid"`, `"owner\u005fkeyid"`, 1)
	if escaped == good {
		t.Fatalf("no owner_keyid in %s", good)
	}
	p, err := plane.ParseUnitRecordPayload([]byte(escaped))
	if err != nil || p.OwnerKeyID != "k" {
		t.Errorf("parsed as %+v, %v; want it accepted, owned by k", p, err)
	}
}
