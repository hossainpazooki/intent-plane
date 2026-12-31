package plane_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// fullBinding is a binding of one version in which every member holds something.
func fullBinding(version int) plane.Binding {
	b := plane.Binding{Version: version, IntentSpecHash: strings.Repeat("11", 32), RuleArtifactHash: "rule", ApprovingKeyID: "approver",
		Unit: "desk-one", UnitVersion: 7, UnitRecord: strings.Repeat("22", 32), OwnerKeyID: "owner", ActionDigest: strings.Repeat("ab", 32)}
	if version == 2 {
		b.TrustRoot = strings.Repeat("33", 32)
		b.ScorerSaysGiven = [][3]string{{"zeta", "yes", ""}, {"alpha", "no", "unsaid"}}
	}
	return b
}

// readsBack fails unless ParseBinding reads b's text as b.
func readsBack(t *testing.T, b plane.Binding) {
	t.Helper()
	if back, err := plane.ParseBinding(b.Text()); err != nil || !reflect.DeepEqual(back, b) {
		t.Errorf("%s\nreads back as %+v, %v", b.Text(), back, err)
	}
}

func TestBindingTextOfBothVersions(t *testing.T) {
	members := `"intent_spec_hash":"` + strings.Repeat("11", 32) + `","rule_artifact_hash":"rule","approving_keyid":"approver",` +
		`"unit":"desk-one","unit_version":7,"unit_record":"` + strings.Repeat("22", 32) + `","owner_keyid":"owner","action_digest":"` + strings.Repeat("ab", 32) + `"`
	for version, want := range map[int]string{
		1: `{"binding_version":1,` + members + `}`,
		2: `{"binding_version":2,` + members + `,"trust_root":"` + strings.Repeat("33", 32) + `","scorer_says_given":[["zeta","yes",""],["alpha","no","unsaid"]]}`,
	} {
		b := fullBinding(version)
		if got := b.Text(); got != want {
			t.Errorf("version %d is written as\n%s\nwant\n%s", version, got, want)
		}
		readsBack(t, b)

		b.Unit, b.UnitVersion, b.UnitRecord, b.OwnerKeyID, b.ActionDigest, b.RuleArtifactHash = "", 0, "", "", "", ""
		readsBack(t, b) // no unit, no digest and no rule
	}

	// Who changes what was read of an old record writes the old form again.
	old := fullBinding(2)
	old.Version = 1
	if got, want := old.Text(), fullBinding(1).Text(); got != want {
		t.Errorf("version 1 with the members of version 2 is written as\n%s\nwant\n%s", got, want)
	}
}

// A binding whose version nobody set, or one from another program, is no form.
func TestTextOfAnotherVersionIsNoForm(t *testing.T) {
	for _, version := range []int{0, 3, -1, -2, 12, 20} {
		for _, b := range []plane.Binding{fullBinding(1), fullBinding(2)} {
			b.Version = version
			if got, err := plane.ParseBinding(b.Text()); err == nil {
				t.Errorf("version %d: %s reads as %+v", version, b.Text(), got)
			}
		}
	}
	if got, err := plane.ParseBinding(plane.Binding{}.Text()); err == nil {
		t.Errorf("an empty binding reads as %+v", got)
	}
}

// oddTexts are texts, and the one way to write each.
var oddTexts = []struct{ text, want string }{
	{`a"b\c`, `a\"b\\c`},
	{"a, b],[c", "a, b],[c"},
	{"<&>/", "<&>/"},
	{"\n\t\x00\x7f", `\u000a\u0009\u0000\u007f`},
	{"Zoë", `Zo\u00eb`},
	{"\u2028\ufeff", `\u2028\ufeff`},
	{"\U0001F511", `\ud83d\udd11`},
	{"\U0010FFFF", `\udbff\udfff`},
}

// A key id is any text that the trust root's file holds, and each has one text.
func TestBindingWritesEveryKeyIDInOneForm(t *testing.T) {
	for _, version := range []int{1, 2} {
		for _, c := range append([]struct{ text, want string }{{"", ""}}, oddTexts...) {
			b := fullBinding(version)
			b.ApprovingKeyID = c.text
			if text := b.Text(); !strings.Contains(text, `"approving_keyid":"`+c.want+`",`) {
				t.Errorf("key id %q is written as\n%s\nwant %s in it", c.text, text, c.want)
			}
			readsBack(t, b)
		}
	}
}

// So is a criterion's name, but for an empty one and one with a colon (§2.6).
func TestBindingWritesEveryCriterionsNameInOneForm(t *testing.T) {
	for _, c := range oddTexts {
		b := fullBinding(2)
		b.ScorerSaysGiven = [][3]string{{"first", "no", ""}, {c.text, "yes", "no"}, {"last", "unsaid", ""}}
		if text, want := b.Text(), `"scorer_says_given":[["first","no",""],["`+c.want+`","yes","no"],["last","unsaid",""]]}`; !strings.HasSuffix(text, want) {
			t.Errorf("the name %q is written as\n%s\nwant it to end in\n%s", c.text, text, want)
		}
		readsBack(t, b)
	}
	long := fullBinding(2)
	for n := range 500 {
		long.ScorerSaysGiven = append(long.ScorerSaysGiven, [3]string{fmt.Sprintf("criterion %d", n), "yes", "yes"})
	}
	readsBack(t, long)
}

func TestParseBindingReadsEachWordInItsPlace(t *testing.T) {
	said := []string{"yes", "no", "unsaid"}
	for _, first := range append(slices.Clone(said), "forced", "", "maybe", "YES", "yes ") {
		for _, second := range append(slices.Clone(said), "forced", "", "maybe", "No", " ") {
			b := fullBinding(2)
			b.ScorerSaysGiven = [][3]string{{"alpha", first, second}}
			good := slices.Contains(said, first) && (second == "" || slices.Contains(said, second)) ||
				first == "forced" && (second == "" || second == "forced")
			if good {
				readsBack(t, b)
			} else if got, err := plane.ParseBinding(b.Text()); err == nil {
				t.Errorf("the words %q and %q read as %+v", first, second, got)
			}
		}
	}
	// No scorer was asked for one criterion, so none was for the other.
	for _, two := range [][2][3]string{
		{{"a", "forced", ""}, {"b", "yes", ""}},
		{{"a", "unsaid", ""}, {"b", "forced", ""}},
		{{"a", "no", "no"}, {"b", "forced", "forced"}},
		{{"a", "forced", ""}, {"b", "forced", "no"}},
	} {
		b := fullBinding(2)
		b.ScorerSaysGiven = two[:]
		if got, err := plane.ParseBinding(b.Text()); err == nil {
			t.Errorf("forced beside another word reads as %+v", got)
		}
	}
	forced := fullBinding(2)
	forced.ScorerSaysGiven = [][3]string{{"a", "forced", ""}, {"b", "forced", "forced"}}
	readsBack(t, forced)
}

func TestParseBindingTakesOneFormOnly(t *testing.T) {
	refused := func(name, text string) {
		t.Helper()
		if b, err := plane.ParseBinding(text); err == nil {
			t.Errorf("%s: %s reads as %+v", name, text, b)
		}
	}
	changed := func(good string, rows map[string][2]string) {
		t.Helper()
		for name, c := range rows {
			if strings.Count(good, c[0]) != 1 {
				t.Fatalf("%s: %s does not stand once in %s", name, c[0], good)
			}
			refused(name, strings.Replace(good, c[0], c[1], 1))
		}
	}
	for version, other := range map[int]string{1: "2", 2: "1"} {
		good, of := fullBinding(version).Text(), fmt.Sprintf(`"binding_version":%d,`, version)
		changed(good, map[string][2]string{
			"a space":                   {`,"unit"`, `, "unit"`},
			"the other version":         {of, `"binding_version":` + other + `,`},
			"version 3":                 {of, `"binding_version":3,`},
			"version 0":                 {of, `"binding_version":0,`},
			"a leading zero":            {of, fmt.Sprintf(`"binding_version":0%d,`, version)},
			"a version with a fraction": {of, fmt.Sprintf(`"binding_version":%d.0,`, version)},
			"a version as a text":       {of, fmt.Sprintf(`"binding_version":"%d",`, version)},
			"no version":                {of, ""},
			"a null version":            {of, `"binding_version":null,`},
			"a member left out":         {`,"rule_artifact_hash":"rule"`, ""},
			"a member more":             {`,"unit"`, `,"more":"","unit"`},
			"a member twice":            {`,"unit_version":7`, `,"unit_version":1,"unit_version":7`},
			"another order":             {`"unit":"desk-one","unit_version":7`, `"unit_version":7,"unit":"desk-one"`},
			"other letters":             {`"unit_record"`, `"Unit_Record"`},
			"null":                      {`"rule"`, "null"},
			"another escape":            {`"rule"`, `"\u0072ule"`},
			"half of a pair":            {`"approver"`, `"\ud83d"`},
			"a short digest":            {strings.Repeat("ab", 32), "abab"},
			"a digest in capitals":      {strings.Repeat("ab", 32), strings.Repeat("AB", 32)},
			"a short record":            {strings.Repeat("22", 32), "2222"},
			"no record":                 {strings.Repeat("22", 32), ""},
			"no owner":                  {`"owner"`, `""`},
			"no unit":                   {`"desk-one"`, `""`},
			"no unit version":           {`"unit_version":7`, `"unit_version":0`},
			"a unit's bad name":         {`"desk-one"`, `"-one"`},
			"too great a version":       {`"unit_version":7`, `"unit_version":2147483648`},
		})
		for _, after := range []string{"}", "x", "\n", " ", good} {
			refused("something after it", good+after)
		}
		refused("a space before it", " "+good)

		for _, part := range []plane.Binding{{UnitVersion: 7}, {UnitRecord: strings.Repeat("22", 32)}, {OwnerKeyID: "owner"}} {
			b := fullBinding(version)
			b.Unit, b.UnitVersion, b.UnitRecord, b.OwnerKeyID = "", part.UnitVersion, part.UnitRecord, part.OwnerKeyID
			refused("a part of a unit, and no name", b.Text())
		}
	}

	root := strings.Repeat("33", 32)
	both := `["zeta","yes",""],["alpha","no","unsaid"]`
	changed(fullBinding(2).Text(), map[string][2]string{
		"a short trust root":        {root, "3333"},
		"a long trust root":         {root, root + "33"},
		"no trust root":             {root, ""},
		"a trust root in capitals":  {root, strings.Repeat("AB", 32)},
		"a trust root not in hex":   {root, strings.Repeat("xy", 32)},
		"a line end behind it":      {root, root + `\u000a`},
		"a trust root of null":      {`"` + root + `"`, "null"},
		"the trust root left out":   {`,"trust_root":"` + root + `"`, ""},
		"the trust root twice":      {`,"trust_root":"` + root + `"`, `,"trust_root":"","trust_root":"` + root + `"`},
		"the trust root in capital": {`"trust_root"`, `"TRUST_ROOT"`},
		"the words left out":        {`,"scorer_says_given":[` + both + `]`, ""},
		"the words in capitals":     {`"scorer_says_given"`, `"Scorer_Says_Given"`},
		"the two in another order": {`"trust_root":"` + root + `","scorer_says_given":[` + both + `]`,
			`"scorer_says_given":[` + both + `],"trust_root":"` + root + `"`},

		"no entry":                {`[` + both + `]`, `[]`},
		"null for the entries":    {`[` + both + `]`, `null`},
		"an object":               {`[` + both + `]`, `{"zeta":"yes"}`},
		"an entry without a list": {`[` + both + `]`, `["zeta","yes",""]`},
		"an empty entry":          {`["zeta","yes",""]`, `[]`},
		"an entry of null":        {`["zeta","yes",""]`, `null`},
		"one text":                {`["zeta","yes",""]`, `["zeta"]`},
		"two texts":               {`["zeta","yes",""]`, `["zeta","yes"]`},
		"two texts, the last":     {`,"unsaid"]`, `]`},
		"four texts":              {`["zeta","yes",""]`, `["zeta","yes","",""]`},
		"four texts, the last":    {`"unsaid"]`, `"unsaid","no"]`},
		"null for the name":       {`["zeta",`, `[null,`},
		"null for the first word": {`"yes"`, `null`},
		"null for the second":     {`["zeta","yes",""]`, `["zeta","yes",null]`},
		"a number for a word":     {`"yes"`, `1`},
		"a truth value":           {`"yes"`, `true`},
		"a list for a word":       {`"yes"`, `["yes"]`},
		"a comma at the end":      {`"unsaid"]]`, `"unsaid"],]`},
		"a space between entries": {`],["alpha"`, `], ["alpha"`},
		"a space in an entry":     {`["zeta",`, `["zeta", `},
		"an empty name":           {`"zeta"`, `""`},
		"a colon in a name":       {`"zeta"`, `"ze:ta"`},
		"a name twice":            {`"zeta"`, `"alpha"`},
		"a name escaped":          {`"zeta"`, `"\u007aeta"`},
		"a short escape":          {`"zeta"`, `"ze\nta"`},
		"capital digits":          {`"zeta"`, `"ze\u000Ata"`},
		"a letter as it is":       {`"zeta"`, `"zët"`},
		"a name with half a pair": {`"zeta"`, `"\ud83d"`},
		"the other half":          {`"zeta"`, `"\udd11"`},
		"a pair turned round":     {`"zeta"`, `"\udd11\ud83d"`},
	})
	for _, text := range []string{"", "{}", "null", "[]", `{"binding_version":1}`, `{"binding_version":2}`} {
		refused("no binding", text)
	}
}
