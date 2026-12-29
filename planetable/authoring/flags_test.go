package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

const goodStatement = `{"accountable":{"title":"head of desk","organization":"Example Bank"},"previous_record":"",
 "classification":{"chooses_own_steps":true,"acts_without_a_human":true,"pursues_goal_with_tools":true,"operating_model":"agentic"},
 "permitted":["report valuations"],"risk":{"agents":[{"name":"reporter","tier":2}],"unit_tier":2,"amplifiers":[]},
 "validity":{"issued_on":"2026-12-23","valid_until":"2027-06-30"}}`

// sources is a folder with a policy source and a statement. in execs the
// command there, so that a file it writes under any name is found by names.
type sources struct {
	t   *testing.T
	dir string
}

func newSources(t *testing.T) sources {
	t.Helper()
	s := sources{t, t.TempDir()}
	write(t, filepath.Join(s.dir, "policy.json"), onePolicy)
	write(t, filepath.Join(s.dir, "statement.json"), goodStatement)
	return s
}

func (s sources) in(args ...string) (out string, exit int) {
	s.t.Helper()
	cmd := exec.Command(authoringBin, args...)
	cmd.Dir = s.dir
	b, err := cmd.CombinedOutput()
	if _, exited := err.(*exec.ExitError); err != nil && !exited {
		s.t.Fatal(err)
	}
	return string(b), cmd.ProcessState.ExitCode()
}

func (s sources) names() string {
	s.t.Helper()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		s.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

// A slip of the hand must not draft something else than what was asked for: a
// plain specification in the place of a unit specification resolves with no
// unit record, and no owner's stop reaches it.
func TestArgumentsThatDoNotPairOrAreNotKnownAreRefused(t *testing.T) {
	draft := "draft -source policy.json -out out.json"
	record := "record -unit desk-1 -version 1 -owner k -specs " + strings.Repeat("a", 64) + " -statement statement.json -out out.json"
	for _, tc := range []struct{ name, line, says string }{
		{"draft, a last flag with no value", draft + " -unit", "-unit has no value"},
		{"draft, a flag in the place of a value", "draft -source policy.json -out -posture", "-out has no value"},
		{"draft, both unit flags mistyped", draft + " -units desk-1 -unitversion 1", `unknown argument "-units"`},
		{"draft, one unit flag mistyped", draft + " -unit desk-1 -unitversion 1", `unknown argument "-unitversion"`},
		{"draft, a flag joined to its value", draft + " -unit=desk-1 -unit-version=1", `unknown argument "-unit=desk-1"`},
		{"draft, one value with no flag", draft + " desk-1", `unknown argument "desk-1"`},
		{"draft, two values with no flag", draft + " desk-1 1", `unknown argument "desk-1"`},
		{"draft, a flag of record", draft + " -statement statement.json", `unknown argument "-statement"`},
		{"draft, a flag given twice", draft + " -posture shadow -posture enforce", "-posture is given twice"},
		{"draft, no source", "draft -out out.json", "-source is missing"},
		{"draft, no out", "draft -source policy.json", "-out is missing"},
		{"record, no unit", strings.Replace(record, " -unit desk-1", "", 1), "-unit is missing"},
		{"record, no version", strings.Replace(record, " -version 1", "", 1), "-version is missing"},
		{"record, no owner", strings.Replace(record, " -owner k", "", 1), "-owner is missing"},
		{"record, no specs", strings.Replace(record, " -specs "+strings.Repeat("a", 64), "", 1), "-specs is missing"},
		{"record, no statement", strings.Replace(record, " -statement statement.json", "", 1), "-statement is missing"},
		{"record, no out", strings.TrimSuffix(record, " -out out.json"), "-out is missing"},
		{"record, a last flag with no value", record + " -out", "-out has no value"},
		{"record, a flag in the place of a value", strings.Replace(record, "-owner k", "-owner -unit", 1), "-owner has no value"},
		{"record, a mistyped flag", record + " -owners k", `unknown argument "-owners"`},
		{"record, one value with no flag", record + " desk-1", `unknown argument "desk-1"`},
		{"record, two values with no flag", record + " desk-1 1", `unknown argument "desk-1"`},
		{"record, a flag of draft", record + " -unit-version 1", `unknown argument "-unit-version"`},
		{"record, a flag given twice", record + " -unit desk-2", "-unit is given twice"},
	} {
		s := newSources(t)
		before := s.names()
		out, exit := s.in(strings.Fields(tc.line)...)
		if exit != 1 || !strings.Contains(out, tc.says) {
			t.Errorf("%s: exit %d, want 1 and %q:\n%s", tc.name, exit, tc.says, out)
		}
		if after := s.names(); after != before {
			t.Errorf("%s: a refused command wrote a file: %s", tc.name, after)
		}
	}
	for _, line := range []string{
		draft,
		draft + " -posture enforce",
		draft + " -unit desk-1 -unit-version 1",
		"draft -unit-version 1 -out out.json -posture shadow -unit desk-1 -source policy.json",
		record,
	} {
		s := newSources(t)
		out, exit := s.in(strings.Fields(line)...)
		if _, err := os.Stat(filepath.Join(s.dir, "out.json")); exit != 0 || err != nil {
			t.Errorf("authoring %s: exit %d, %v:\n%s", line, exit, err, out)
		}
	}
}

// The line a draft ends with says which of the two kinds was written.
func TestDraftSaysWhichUnitItNames(t *testing.T) {
	const none = "the specification names no unit"
	for _, tc := range []struct{ more, says, not string }{
		{"", none, "desk-1"},
		{" -unit desk-1 -unit-version 7", "unit desk-1 version 7", none},
	} {
		s := newSources(t)
		out, exit := s.in(strings.Fields("draft -source policy.json -out out.json" + tc.more)...)
		if exit != 0 || !strings.Contains(out, tc.says) || strings.Contains(out, tc.not) {
			t.Errorf("draft%s: exit %d, want a line that says %q:\n%s", tc.more, exit, tc.says, out)
		}
		raw, err := os.ReadFile(filepath.Join(s.dir, "out.json"))
		if err != nil {
			t.Fatal(err)
		}
		if p, err := plane.ParseSpecPayload(raw); err != nil || (p.Unit != nil) != (tc.more != "") {
			t.Errorf("draft%s: wrote %s (%v)", tc.more, raw, err)
		}
	}
}
