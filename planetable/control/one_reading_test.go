package main_test

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// envelope signs payload as a specification, whatever it holds, as a key could
// before the rule.
func (d desk) envelope(payload []byte) (raw []byte, hash string) {
	d.t.Helper()
	env, hash, err := d.owner.Attest(payload)
	if err != nil {
		d.t.Fatal(err)
	}
	if raw, err = json.Marshal(env); err != nil {
		d.t.Fatal(err)
	}
	return raw, hash
}

// What an attester reads in a draft is what the gate is held to (CONTRACT.md
// §2.6; §5.4 claim 26): attest and promote sign no draft that another reader
// can take for another policy, and publish files none that was signed before the
// rule. Each says what is wrong with it.
func TestNoCommandSignsADraftWithTwoReadings(t *testing.T) {
	drafts := desk{t: t}
	good := string(drafts.spec("one", 0))
	open := strings.TrimSuffix(good, "}")
	for _, command := range []string{"attest", "promote", "publish"} {
		for _, tc := range []struct{ name, draft, says string }{
			{"in good form", good, ""},
			{"a second criteria, with a capital", open + `,"Criteria":[{"name":"beta","threshold":0,"volatility":"stable"}]}`, `"Criteria" is not "criteria"`},
			// The same value, so that promote does not refuse the posture.
			{"a second posture, with capitals", open + `,"Enforcement_Posture":"shadow"}`, `"Enforcement_Posture" is not "enforcement_posture"`},
			{"a second policy after the first", good + "\n" + string(drafts.spec("two", 0)), "follows"},
		} {
			t.Run(command+", "+tc.name, func(t *testing.T) {
				d := newDesk(t)
				d.write("draft.json", []byte(tc.draft))
				args, out := []string{command, "-key", d.path("owner.json"), "-draft", d.path("draft.json"), "-out", d.path("env.json")}, "env.json"
				if command == "publish" {
					raw, _ := d.envelope([]byte(tc.draft))
					d.write("signed.json", raw)
					args, out = []string{command, "-root", d.path("root.json"), "-store", d.path("store"), "-env", d.path("signed.json")}, filepath.Join("store", "*")
				}
				cmd := exec.Command(controlBin, args...)
				var stdout, stderr strings.Builder
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				err := cmd.Run()
				files, _ := filepath.Glob(d.path(out))
				if tc.says == "" {
					if err != nil || len(files) == 0 {
						t.Fatalf("refused, or no file written: %v, %v\n%s", err, files, &stderr)
					}
					return
				}
				if code := cmd.ProcessState.ExitCode(); code != 1 || len(files) != 0 {
					t.Errorf("exit %d, and the files %v; want exit 1 and none\n%s", code, files, &stdout)
				}
				if !strings.Contains(stderr.String(), tc.says) {
					t.Errorf("stderr does not say %s: %q", tc.says, &stderr)
				}
			})
		}
	}
}

// The rule is not for stop (§2.6): a gate from before it still resolves a
// specification in such a form, so stop finds its unit and revokes it.
func TestStopRevokesASpecificationFromBeforeTheRule(t *testing.T) {
	d := newDesk(t)
	good := string(d.spec("one", 1))
	const loose = `[{"name":"beta","threshold":0,"volatility":"stable"}],`
	forms := [][2]string{{`"criteria":`, `"Criteria":`}, {`"criteria":`, `"Criteria":` + loose + `"criteria":`}, {`"criteria":`, `"criteria":` + loose + `"criteria":`},
		{`"threshold":1,`, ``}, {`"threshold":1,`, `"threshold":null,`}, {`"alpha"`, "\"alpha\xff\""},
		{`"criteria":`, `"enforcement_posture":"shadow","criteria":`}, {`"criteria":`, `"Human_Judgment":[],"criteria":`}}
	var listed []string
	for _, f := range forms {
		payload := strings.Replace(good, f[0], f[1], 1)
		if payload == good {
			t.Fatalf("%s is not in %s", f[0], good)
		}
		raw, hash := d.envelope([]byte(payload))
		d.write(filepath.Join("store", hash+".env.json"), raw)
		listed = append(listed, hash)
	}
	address := d.putByHand(listed...)
	out, ok := d.stop("owner.json")
	if !ok {
		t.Errorf("the stop:\n%s", out)
	}
	for i, hash := range listed {
		if ref, state := d.store.OwnTombstone(hash, d.owner.KeyID); state != plane.TombstoneCounts || ref != address {
			t.Errorf("with %q for %q: the owner's own file: ref %q (%v), want %q", forms[i][1], forms[i][0], ref, state, address)
		}
	}
}

// What no gate resolved before the rule either, stop does not take for the
// unit's (§2.6, row S2): it signs nothing for it, and says so.
func TestStopSignsNothingForWhatNoGateRead(t *testing.T) {
	good := string((desk{t: t}).spec("one", 1))
	for name, f := range map[string][2]string{
		"unit with a capital":            {`"unit":`, `"Unit":`},
		"unit twice":                     {`"unit":`, `"unit":{"name":"desk-1","version":1},"unit":`},
		"unit's name with a capital":     {`"unit":{"name":`, `"unit":{"Name":`},
		"spec_version with capitals":     {`"spec_version":`, `"Spec_Version":`},
		"spec_version twice":             {`"spec_version":1`, `"spec_version":1,"spec_version":1`},
		"spec_version again with U+017F": {`"spec_version":1`, "\"spec_version\":1,\"\u017fpec_version\":1"},
		"an object after the policy":     {`"version":1}}`, `"version":1}}{}`},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			payload := strings.Replace(good, f[0], f[1], 1)
			if payload == good {
				t.Fatalf("%s is not in %s", f[0], good)
			}
			raw, hash := d.envelope([]byte(payload))
			d.write(filepath.Join("store", hash+".env.json"), raw)
			d.putByHand(hash)
			if out, ok := d.stop("owner.json"); ok || !strings.Contains(out, hash) {
				t.Errorf("ok = %v, want a stop that fails and names %s:\n%s", ok, hash, out)
			}
			if ref, state := d.store.OwnTombstone(hash, d.owner.KeyID); state != plane.TombstoneAbsent {
				t.Errorf("the owner's own file: ref %q (%v), want none", ref, state)
			}
		})
	}
}
