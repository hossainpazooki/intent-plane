package plane_test

import (
	"strconv"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// versionForms are forms of a unit version as written in a payload (§2.6): an
// integer from 1 to 2147483647, in digits only. They are text because the
// first refused value does not fit an int on every build. A 64-bit build's
// decoder accepts it, so there only the plane's own check can refuse it.
var versionForms = []struct {
	text string
	want bool
}{
	{"1", true},
	{"2147483647", true},
	{"2147483648", false},
	{"9223372036854775808", false},
	{"0", false},
	{"-1", false},
	{"1.0", false},
	{"1e0", false},
}

func TestUnitMemberVersionBound(t *testing.T) {
	for _, f := range versionForms {
		p, err := plane.ParseSpecPayload(specText("a", `,"unit":{"name":"desk-1","version":`+f.text+`}}`))
		if (err == nil) != f.want {
			t.Errorf("version %s: err = %v, want accepted = %v", f.text, err, f.want)
		}
		if err == nil && (p.Unit == nil || strconv.Itoa(p.Unit.Version) != f.text) {
			t.Errorf("version %s: parsed as %+v", f.text, p.Unit)
		}
	}
}
