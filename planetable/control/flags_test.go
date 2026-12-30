package main_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// contents is every file under the desk's folder with what it holds.
func (d desk) contents() string {
	d.t.Helper()
	var out strings.Builder
	err := filepath.WalkDir(d.dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		out.WriteString(path + " " + plane.SpecHash(raw) + "\n")
		return err
	})
	if err != nil {
		d.t.Fatal(err)
	}
	return out.String()
}

// A slip of the hand must not sign, publish or revoke something else than what
// was asked for. A misspelled -ref signed a revocation with no reason, and a
// second -store published into the second one. The lines below are good ones with
// one fault each. Those that name a key that is not there show that the refusal
// comes before any key is read.
func TestArgumentsThatDoNotPairOrAreNotKnownAreRefused(t *testing.T) {
	d := newDesk(t)
	hash := d.publish(d.spec("one", 1))
	d.file(hash)
	d.write("draft.json", d.spec("two", 0))
	if out, ok := d.run("attest", "-key", d.path("owner.json"), "-draft", d.path("draft.json"), "-out", d.path("env.json")); !ok {
		t.Fatal(out)
	}
	key, root, store := []string{"-key", d.path("owner.json")}, []string{"-root", d.path("root.json")}, []string{"-store", d.path("store")}
	draft, out, env := []string{"-draft", d.path("draft.json")}, []string{"-out", d.path("new.json")}, []string{"-env", d.path("env.json")}
	lines := map[string][][]string{
		"keygen":         {{"-key", d.path("new.json")}},
		"root":           {key, out},
		"attest":         {key, draft, out},
		"publish":        {root, store, env},
		"revoke":         {key, root, store, {"-hash", hash}, {"-ref", "why"}},
		"promote":        {key, draft, out},
		"attest-record":  {key, {"-draft", d.path("record.draft.json")}, out},
		"publish-record": {root, store, {"-env", d.path("record.env.json")}},
		"stop":           {key, root, store, {"-unit", "desk-1"}, {"-version", "1"}},
	}
	before := d.contents()
	refused := func(says string, args []string) {
		t.Helper()
		got, ok := d.run(args...)
		if want := "control: " + args[0] + ": " + says; ok || !strings.HasPrefix(got, want) {
			t.Errorf("control %q: ok = %v, want %q:\n%s", args, ok, want, got)
		}
		if after := d.contents(); after != before {
			t.Fatalf("control %q: a refused command changed a file", args)
		}
	}
	for command, parts := range lines {
		line := func(parts ...[]string) []string { return append([]string{command}, slices.Concat(parts...)...) }
		good := line(parts...)
		last := parts[len(parts)-1]
		refused(last[0]+" has no value", good[:len(good)-1])
		refused(last[0]+" is given twice", append(good, last...))
		refused(`unknown argument "-owner"`, append(good, "-owner", "k"))
		refused(`unknown argument "k"`, append(good, "k"))
		for i, part := range parts {
			others := slices.Concat(parts[:i], parts[i+1:])
			refused(part[0]+" is missing", line(others...))
			refused(part[0]+" is missing", line(append(others, []string{part[0], " "})...))
			refused(`unknown argument "`+part[0]+`x"`, line(append(others, []string{part[0] + "x", part[1]})...))
		}
	}
	absent := []string{"-key", d.path("absent.json")}
	refused("-ref is missing", slices.Concat([]string{"revoke"}, absent, root, store, []string{"-hash", hash, "-ref", ""}))
	refused("-unit-version is missing", slices.Concat([]string{"promote"}, absent, draft, out, []string{"-unit-version", ""}))
	refused("-unit-version has no value", slices.Concat([]string{"promote"}, absent, draft, out, []string{"-unit-version"}))
	refused(`unknown argument "-unit-versoin"`, slices.Concat([]string{"promote"}, absent, draft, out, []string{"-unit-versoin", "2"}))
	if got, ok := d.run("revoked"); ok || !strings.Contains(got, `unknown subcommand "revoked"`) {
		t.Errorf("control revoked: ok = %v, %s", ok, got)
	}

	// The good lines do run, revoke and stop last: the first reason stands, so
	// revoke comes before stop. publish-record ran in file, and files a record once.
	for _, command := range []string{"keygen", "root", "attest", "promote", "publish", "attest-record", "revoke", "stop"} {
		if got, ok := d.run(append([]string{command}, slices.Concat(lines[command]...)...)...); !ok {
			t.Errorf("control %s: %s", command, got)
		}
	}
	if ref, ok := d.store.RevokedRef(hash); !ok || ref != "why" {
		t.Errorf("RevokedRef = %q, %v", ref, ok)
	}
}

// The signer refuses a blank reason too, for whatever else may call it.
func TestARevocationIsNotSignedWithoutAReason(t *testing.T) {
	d := newDesk(t)
	for _, ref := range []string{"", " \t"} {
		if env, err := d.owner.RevocationTombstone(strings.Repeat("a", 64), ref); err == nil || len(env.Signatures) != 0 {
			t.Errorf("reference %q: %v, %+v", ref, err, env)
		}
	}
}
