package main_test

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// All that show, attest and promote print of one policy, letter for letter: each value
// stands behind its own name, and where the gate refuses every call under the policy by
// what a line shows, that line says so.
func TestWhatIsPrintedOfAPolicy(t *testing.T) {
	sha := func(of string) string { return strings.Repeat(of, 64) }
	p := plane.SpecPayload{
		SpecVersion: 1, ActionClass: "none", Posture: "enforce ", Unit: &plane.UnitRef{Name: "desk-1", Version: 2},
		Criteria: []plane.CriterionSpec{{Name: "great", Threshold: 1e300, Volatility: "stable"}, {Name: "small", Threshold: 1e-12, Volatility: "volatile"},
			{Name: "odd", Threshold: -0.5, Volatility: "Stable"}},
		SourcePins:    []plane.SourcePin{{Name: "source", PassageSHA256: sha("1")}},
		NamedUnknowns: []plane.NamedUnknown{{ProvisionID: "provision", PassageSHA256: sha("2"), Note: "explanation"}},
		HumanJudgment: []plane.HumanJudgment{{Name: "person", PassageSHA256: sha("3")}, {Name: "other", PassageSHA256: sha("4")}},
	}
	const never = "this policy never approves"
	rows := func(posture string, version int) string {
		return `  posture       ` + posture + `
  action class  "none"
  unit          "desk-1" version ` + strconv.Itoa(version) + `
  criterion     "great" threshold 1` + strings.Repeat("0", 300) + ` stable
  criterion     "small" threshold 0.000000000001 volatile
  criterion     "odd" threshold -0.5 "Stable" unknown to the gate: ` + never + `
  source pin    "source" passage "` + sha("1") + `"
  named unknown "provision" passage "` + sha("2") + `" note "explanation"
  human judgment "person" passage "` + sha("3") + `" a person decides: ` + never + `
  human judgment "other" passage "` + sha("4") + `" a person decides: ` + never + `
  spec version  1
`
	}
	d := newDesk(t)
	text := func(p plane.SpecPayload) []byte {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	raw, hash := d.envelope(text(p))
	d.write("draft.json", text(p))
	d.write("policy.env.json", raw)
	d.write(envelopeFile(hash), raw)
	d.write(recordFile(*p.Unit), d.recordOf(*p.Unit, hash))
	shadow := p
	shadow.Posture = plane.PostureShadow
	d.write("shadow.json", text(shadow))
	promoted := p
	promoted.Posture, promoted.Unit = plane.PostureEnforce, &plane.UnitRef{Name: "desk-1", Version: 3}

	root, key, out, odd := d.path("root.json"), d.path("owner.json"), d.path("out.json"), rows(`"enforce " unknown to the gate: `+never, 2)
	was := func(what, said, want string) {
		t.Helper()
		if said != want {
			t.Errorf("%s prints\n%s\nwant\n%s", what, said, want)
		}
	}
	was("show -draft", d.good("show", "-draft", d.path("draft.json")), "policy "+hash+"\n"+odd)
	was("show -env", d.good("show", "-root", root, "-env", d.path("policy.env.json")), "policy "+hash+"\n  gate          not asked: no store was looked into\n"+odd)
	was("show -store", d.good("show", "-root", root, "-store", d.path("store")), "policy "+hash+"\n  gate          resolves\n"+odd)
	was("attest", d.good("attest", "-key", key, "-draft", d.path("draft.json"), "-out", out), "policy "+hash+"\n"+odd+
		"attested "+hash+" by "+d.owner.KeyID+" -> "+out+"\n")
	said := d.good("promote", "-key", key, "-draft", d.path("shadow.json"), "-out", out, "-unit-version", "3")
	_, now := d.signedIn("out.json")
	before, last := lastLine(said)
	was("promote", before, "policy "+now+"\n"+rows("enforce", 3))
	if now != plane.SpecHash(text(promoted)) || !strings.Contains(last, now) {
		t.Errorf("the last line of promote is %q, want it to name %s, the hash of the policy above", last, now)
	}
}

// The first line of an envelope's policy is its hash: whoever looks for the envelope
// of a pin goes by it. What cannot be read is said, and is no empty answer.
func TestShowSaysWhatItCouldNotRead(t *testing.T) {
	d := newDesk(t)
	raw, hash := d.envelope(d.spec("act", 0))
	d.write("policy.env.json", raw)
	d.write("a text", []byte("no envelope"))
	root := d.path("root.json")
	if first, _, _ := strings.Cut(d.good("show", "-root", root, "-env", d.path("policy.env.json")), "\n"); strings.TrimSpace(first) != "policy "+hash {
		t.Errorf("the first line is %q, want the policy's hash %s", first, hash)
	}
	// A root that cannot be read is said by show too, on one line in plain ASCII.
	d.write("odd-root.json", []byte(`{"keys":{"k\n  gate          resolves\u0430":"@"}}`))
	for what, args := range map[string][]string{"-env": {"-env", d.path("policy.env.json")}, "-store": {"-store", d.path("store")}} {
		d.refuses("a root that cannot be read, "+what, `^control: show: [ -~]*k\\u000a  gate          resolves\\u0430[ -~]*\n$`, nil, append(args, "-root", d.path("odd-root.json"))...)
		d.refuses("a root that is not there, "+what, `^control: show: .*none.json`, nil, append(args, "-root", d.path("none.json"))...)
	}
	d.refuses("a draft that is not there", "none.json", nil, "-draft", d.path("none.json"))
	d.refuses("an envelope that is not there", "none.json", nil, "-root", root, "-env", d.path("none.json"))
	d.refuses("a text for an envelope", "invalid character", nil, "-root", root, "-env", d.path("a text"))

	store := d.path("store")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(store, 0o311); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(store, 0o755)
	if _, err := os.ReadDir(store); err == nil {
		t.Skip("this account lists every folder")
	}
	d.refuses("a store that may not be listed", "permission", nil, "-root", root, "-store", store)
}
