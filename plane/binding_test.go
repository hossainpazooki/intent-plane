package plane_test

import (
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

func fullBinding() plane.Binding {
	return plane.Binding{IntentSpecHash: strings.Repeat("11", 32), RuleArtifactHash: "rule", ApprovingKeyID: "approver",
		Unit: "desk-one", UnitVersion: 2, UnitRecord: strings.Repeat("22", 32), OwnerKeyID: "owner", ActionDigest: strings.Repeat("ab", 32)}
}

// A key id is any text that the trust root's file holds, and each has one text.
func TestBindingWritesEveryKeyIDInOneForm(t *testing.T) {
	for _, c := range []struct{ id, want string }{
		{"", ""},
		{`a"b\c`, `a\"b\\c`},
		{"<&>/", "<&>/"},
		{"\n\t\x00\x7f", `\u000a\u0009\u0000\u007f`},
		{"Zoë", `Zo\u00eb`},
		{"\u2028", `\u2028`},
		{"\U0001F511", `\ud83d\udd11`},
	} {
		b := fullBinding()
		b.ApprovingKeyID = c.id
		text := b.Text()
		if !strings.Contains(text, `"approving_keyid":"`+c.want+`",`) {
			t.Errorf("key id %q is written as\n%s\nwant %s in it", c.id, text, c.want)
		}
		if back, err := plane.ParseBinding(text); err != nil || back != b {
			t.Errorf("key id %q reads back as %+v, %v", c.id, back, err)
		}
	}
}

func TestParseBindingTakesOneFormOnly(t *testing.T) {
	good := fullBinding().Text()
	plain := plane.Binding{IntentSpecHash: "h", ApprovingKeyID: "k"}
	if b, err := plane.ParseBinding(plain.Text()); err != nil || b != plain {
		t.Errorf("no unit and no digest: %+v, %v", b, err)
	}
	for name, c := range map[string][2]string{
		"a space":              {`,"unit"`, `, "unit"`},
		"another version":      {`_version":1,`, `_version":2,`},
		"version 0":            {`_version":1,`, `_version":0,`},
		"a member left out":    {`,"rule_artifact_hash":"rule"`, ""},
		"a member more":        {`"}`, `","more":""}`},
		"a member twice":       {`,"unit_version":2`, `,"unit_version":1,"unit_version":2`},
		"another order":        {`"unit":"desk-one","unit_version":2`, `"unit_version":2,"unit":"desk-one"`},
		"other letters":        {`"unit_record"`, `"Unit_Record"`},
		"null":                 {`"rule"`, "null"},
		"another escape":       {`"rule"`, `"\u0072ule"`},
		"a brace after it":     {`"}`, `"}}`},
		"a text after it":      {`"}`, `"}x`},
		"a line end after it":  {`"}`, "\"}\n"},
		"a short digest":       {strings.Repeat("ab", 32), "abab"},
		"a digest in capitals": {strings.Repeat("ab", 32), strings.Repeat("AB", 32)},
		"a short record":       {strings.Repeat("22", 32), "2222"},
		"no record":            {strings.Repeat("22", 32), ""},
		"no owner":             {`"owner"`, `""`},
		"no unit":              {`"desk-one"`, `""`},
		"no unit version":      {`"unit_version":2`, `"unit_version":0`},
		"a unit's bad name":    {`"desk-one"`, `"-one"`},
		"too great a version":  {`"unit_version":2`, `"unit_version":2147483648`},
	} {
		if strings.Count(good, c[0]) != 1 {
			t.Fatalf("%s: %s does not stand once in %s", name, c[0], good)
		}
		text := strings.Replace(good, c[0], c[1], 1)
		if b, err := plane.ParseBinding(text); err == nil {
			t.Errorf("%s: %s reads as %+v", name, text, b)
		}
	}
	for _, b := range []plane.Binding{{UnitVersion: 2}, {UnitRecord: strings.Repeat("22", 32)}, {OwnerKeyID: "owner"}} {
		if got, err := plane.ParseBinding(b.Text()); err == nil {
			t.Errorf("a part of a unit, and no name: %s reads as %+v", b.Text(), got)
		}
	}
	for _, text := range []string{"", "{}", "null", "[]"} {
		if b, err := plane.ParseBinding(text); err == nil {
			t.Errorf("%q reads as %+v", text, b)
		}
	}
}
