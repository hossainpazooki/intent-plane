// Seat-owned tests for the authoring chassis. Like planetable/flow_test.go they
// build the REAL binary and exec it: no production code is imported from
// this package main, and none was refactored for testability.
package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

var authoringBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "authoring-bin")
	if err != nil {
		panic(err)
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	authoringBin = filepath.Join(dir, "authoring"+exe)
	if out, err := exec.Command("go", "build", "-o", authoringBin, ".").CombinedOutput(); err != nil {
		panic("build authoring: " + err.Error() + "\n" + string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func run(t *testing.T, args ...string) (out string, ok bool) {
	t.Helper()
	b, err := exec.Command(authoringBin, args...).CombinedOutput()
	return string(b), err == nil
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A source whose provisions map to two criteria of the same name would draft
// a payload the parser refuses (§2.6 name rules). The chassis refuses at
// draft time, before any file is written, with the parser's own reason.
func TestDraftRefusesDuplicateCriterionName(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "policy.json")
	out := filepath.Join(dir, "draft.json")
	write(t, src, `{"action_class":"t","provisions":[
	 {"id":"p1","passage":"one","criterion":{"name":"x","threshold":1,"volatility":"stable"}},
	 {"id":"p2","passage":"two","criterion":{"name":"x","threshold":2,"volatility":"stable"}}]}`)
	got, ok := run(t, "draft", "-source", src, "-out", out)
	if ok {
		t.Fatalf("draft with a duplicate criterion name succeeded:\n%s", got)
	}
	if !strings.Contains(got, `duplicate criterion name "x"`) {
		t.Fatalf("refusal does not carry the parser's reason:\n%s", got)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a refused draft was still written")
	}
}

// The happy path still writes a payload the parser accepts.
func TestDraftWritesParseablePayload(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "policy.json")
	out := filepath.Join(dir, "draft.json")
	write(t, src, `{"action_class":"t","provisions":[
	 {"id":"p1","passage":"one","criterion":{"name":"x","threshold":1,"volatility":"stable"}}]}`)
	if got, ok := run(t, "draft", "-source", src, "-out", out); !ok {
		t.Fatalf("draft failed:\n%s", got)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("draft not written: %v", err)
	}
}

const onePolicy = `{"action_class":"t","provisions":[
 {"id":"p1","passage":"one","criterion":{"name":"x","threshold":1,"volatility":"stable"}}]}`

func TestDraftNamesAUnitOnlyWhenAsked(t *testing.T) {
	dir := t.TempDir()
	src, out := filepath.Join(dir, "policy.json"), filepath.Join(dir, "draft.json")
	write(t, src, onePolicy)
	draft := func(more ...string) (string, bool) {
		return run(t, append([]string{"draft", "-source", src, "-out", out}, more...)...)
	}
	for name, more := range map[string][]string{
		"a unit with no version":   {"-unit", "desk-1"},
		"a version with no unit":   {"-unit-version", "1"},
		"a name the plane refuses": {"-unit", "Desk", "-unit-version", "1"},
		"version 0":                {"-unit", "desk-1", "-unit-version", "0"},
		"a version in words":       {"-unit", "desk-1", "-unit-version", "one"},
	} {
		if got, ok := draft(more...); ok {
			t.Errorf("%s: %s", name, got)
		}
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a refused draft was still written")
	}
	read := func() plane.SpecPayload {
		raw, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		p, err := plane.ParseSpecPayload(raw)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if got, ok := draft(); !ok || read().Unit != nil {
		t.Fatalf("a draft with no unit: %s", got)
	}
	if got, ok := draft("-unit", "desk-1", "-unit-version", "2"); !ok {
		t.Fatalf("a draft under a unit: %s", got)
	}
	if u := read().Unit; u == nil || *u != (plane.UnitRef{Name: "desk-1", Version: 2}) {
		t.Fatalf("the draft names unit %+v, want desk-1 version 2", u)
	}
}

func TestRecordDraftIsWhatThePlaneParses(t *testing.T) {
	dir := t.TempDir()
	stmt, out := filepath.Join(dir, "statement.json"), filepath.Join(dir, "record.json")
	write(t, stmt, `{"accountable":{"title":"head of desk","organization":"Example Bank"},"previous_record":"",
	 "classification":{"chooses_own_steps":true,"acts_without_a_human":true,"pursues_goal_with_tools":true,"operating_model":"agentic"},
	 "permitted":["report valuations"],"risk":{"agents":[{"name":"reporter","tier":2}],"unit_tier":2,"amplifiers":[]},
	 "validity":{"issued_on":"2026-12-23","valid_until":"2027-06-30"}}`)
	h1, h2 := strings.Repeat("a", 64), strings.Repeat("b", 64)
	record := func(version, specs, statement string) (string, bool) {
		return run(t, "record", "-unit", "desk-1", "-version", version, "-owner", "k", "-specs", specs, "-statement", statement, "-out", out)
	}
	bad := filepath.Join(dir, "bad.json")
	write(t, bad, `{"accountable":{"title":"head of desk","organization":"Example Bank"}}`)
	for name, got := range map[string]func() (string, bool){
		"no specs":                     func() (string, bool) { return record("1", "", stmt) },
		"a spec that is not a hash":    func() (string, bool) { return record("1", h1+",x", stmt) },
		"a version in words":           func() (string, bool) { return record("one", h1, stmt) },
		"a statement of another shape": func() (string, bool) { return record("1", h1, bad) },
		"version 2, none before it":    func() (string, bool) { return record("2", h1, stmt) },
	} {
		if text, ok := got(); ok {
			t.Errorf("%s: %s", name, text)
		}
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a refused record draft was still written")
	}
	text, ok := record("1", h1+","+h2, stmt)
	if !ok {
		t.Fatalf("record: %s", text)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	p, err := plane.ParseUnitRecordPayload(raw)
	if err != nil {
		t.Fatalf("the plane refuses the draft: %v", err)
	}
	if p.Unit != "desk-1" || p.Version != 1 || p.OwnerKeyID != "k" || strings.Join(p.Specs, ",") != h1+","+h2 {
		t.Fatalf("drafted as %+v", p)
	}
	if !strings.Contains(text, plane.SpecHash(raw)) {
		t.Fatalf("the output does not carry the record's address %s: %s", plane.SpecHash(raw), text)
	}
}

// A version above the contract's bound is refused by the flag that carries it.
// The message is compared because the plane would refuse the number later too.
func TestVersionFlagsRefuseAboveTheBound(t *testing.T) {
	dir := t.TempDir()
	src, out := filepath.Join(dir, "policy.json"), filepath.Join(dir, "out.json")
	write(t, src, onePolicy)
	draft := func(version string) (string, bool) {
		return run(t, "draft", "-source", src, "-out", out, "-unit", "desk-1", "-unit-version", version)
	}
	if text, ok := draft("2147483648"); ok || !strings.Contains(text, `-unit-version "2147483648": want a whole number`) {
		t.Errorf("draft: ok = %v, %s", ok, text)
	}
	text, ok := run(t, "record", "-unit", "desk-1", "-version", "2147483648", "-owner", "k",
		"-specs", strings.Repeat("a", 64), "-statement", src, "-out", out)
	if ok || !strings.Contains(text, `-version "2147483648": want a whole number`) {
		t.Errorf("record: ok = %v, %s", ok, text)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a refused draft was still written")
	}
	if text, ok := draft("2147483647"); !ok {
		t.Errorf("a draft under the greatest version: %s", text)
	}
}
