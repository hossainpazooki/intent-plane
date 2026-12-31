// Tests for the read-only unit-record command. They build the REAL binary and
// exec it over a store and a feed made here.
package main_test

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/authority"
	"github.com/hossainpazooki/intent-plane/planetable/unitrecord"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "unit-record-bin")
	if err != nil {
		panic(err)
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	bin = filepath.Join(dir, "unit-record"+exe)
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		panic("build unit-record: " + err.Error() + "\n" + string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

const statement = `{"accountable":{"title":"head of d\u00e9sk","organization":"Example Bank"},"previous_record":"",
"classification":{"chooses_own_steps":true,"acts_without_a_human":true,"pursues_goal_with_tools":true,"operating_model":"agentic"},
"permitted":["report valuations"],"risk":{"agents":[{"name":"reporter","tier":2}],"unit_tier":2,"amplifiers":[]},
"validity":{"issued_on":"2026-12-23","valid_until":"2027-06-30"}}`

// world is a store with two trusted keys, a unit desk-1 whose version 1 record
// lists two specifications, a plain specification, and a feed.
type world struct {
	t             *testing.T
	dir           string
	store         *plane.Store
	owner, b      authority.KeyFile
	h1, h2, plain string
	address       string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, dir: t.TempDir()}
	var err error
	if w.owner, err = authority.Keygen(w.path("owner.json")); err != nil {
		t.Fatal(err)
	}
	if w.b, err = authority.Keygen(w.path("b.json")); err != nil {
		t.Fatal(err)
	}
	root, _ := json.Marshal(map[string]any{"keys": map[string]string{w.owner.KeyID: w.owner.Public, w.b.KeyID: w.b.Public}})
	w.write("root.json", string(root))
	parsed, err := plane.ParseTrustRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if w.store, err = plane.OpenStore(w.path("store"), parsed); err != nil {
		t.Fatal(err)
	}
	unit := &plane.UnitRef{Name: "desk-1", Version: 1}
	w.h1, w.h2, w.plain = w.publish("one", unit), w.publish("two", unit), w.publish("plain", nil)
	draft, err := unitrecord.Draft("desk-1", 1, w.owner.KeyID, []string{w.h1, w.h2}, []byte(statement))
	if err != nil {
		t.Fatal(err)
	}
	w.address = w.file(draft)
	w.write("events.jsonl", "")
	return w
}

func (w *world) path(name string) string { return filepath.Join(w.dir, name) }

func (w *world) write(name, text string) {
	w.t.Helper()
	if err := os.WriteFile(w.path(name), []byte(text), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) publish(action string, unit *plane.UnitRef) string {
	w.t.Helper()
	payload, err := json.Marshal(plane.SpecPayload{SpecVersion: 1, ActionClass: action, Posture: plane.PostureEnforce, Unit: unit,
		Criteria: []plane.CriterionSpec{{Name: "alpha", Threshold: 1, Volatility: "stable"}}})
	if err != nil {
		w.t.Fatal(err)
	}
	env, _, err := w.b.Attest(payload)
	if err != nil {
		w.t.Fatal(err)
	}
	hash, err := w.store.Publish(env)
	if err != nil {
		w.t.Fatal(err)
	}
	return hash
}

func (w *world) file(draft []byte) string {
	w.t.Helper()
	env, err := w.owner.Sign(plane.UnitRecordPayloadType, draft)
	if err != nil {
		w.t.Fatal(err)
	}
	address, err := w.store.PublishRecord(env)
	if err != nil {
		w.t.Fatal(err)
	}
	return address
}

func (w *world) revoke(key authority.KeyFile, hash, ref string) {
	w.t.Helper()
	tomb, err := key.RevocationTombstone(hash, ref)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.store.Revoke(tomb); err != nil {
		w.t.Fatal(err)
	}
}

// grant appends an ACHIEVED line for key and hash to the feed.
func (w *world) grant(seq int, key, hash string) {
	w.t.Helper()
	f, err := os.OpenFile(w.path("events.jsonl"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		w.t.Fatal(err)
	}
	defer f.Close()
	fmt.Fprintf(f, `{"seq":%d,"intent_seq":4,"intent_id":"i%d","type":"ACHIEVED","idempotency_key":%q,"intent_spec_hash":%q,"trajectory_hash":"t"}`+"\n", seq, seq, key, hash)
}

// bound appends a grant with its BOUND line before it.
func (w *world) bound(seq int, key, hash, detail string) {
	w.t.Helper()
	line, err := json.Marshal(map[string]any{"seq": seq - 1, "intent_seq": 3, "intent_id": fmt.Sprintf("i%d", seq), "type": "BOUND", "detail": detail})
	if err != nil {
		w.t.Fatal(err)
	}
	feed, err := os.ReadFile(w.path("events.jsonl"))
	if err != nil {
		w.t.Fatal(err)
	}
	w.write("events.jsonl", string(feed)+string(line)+"\n")
	w.grant(seq, key, hash)
}

// draws matches a line that would conclude something from what was printed.
var draws = regexp.MustCompile(`(?i)\bstop|\bbecause\b|\bowner's\b|\bby (the|its) owner\b|\bwhy\b|\btherefore\b`)

// run execs the command, holds every line of its output to the rules all of
// them keep, and returns the output.
func (w *world) run(args ...string) string {
	w.t.Helper()
	raw, err := exec.Command(bin, args...).CombinedOutput()
	if err != nil {
		w.t.Fatalf("unit-record %s: %v\n%s", strings.Join(args, " "), err, raw)
	}
	out := string(raw)
	for _, line := range strings.Split(out, "\n") {
		if m := draws.FindString(line); m != "" {
			w.t.Errorf("the line %q concludes something (%q)", line, m)
		}
		for _, c := range line {
			if c > 0x7e {
				w.t.Errorf("the line %q is not ASCII", line)
			}
		}
	}
	return out
}

func (w *world) show(unit string) string {
	w.t.Helper()
	return w.run("show", "-store", w.path("store"), "-root", w.path("root.json"), "-unit", unit)
}

func (w *world) explain(step string) string {
	w.t.Helper()
	w.write("step.json", step)
	return w.run("explain", "-step", w.path("step.json"), "-feed", w.path("events.jsonl"), "-store", w.path("store"), "-root", w.path("root.json"))
}

func (w *world) has(out string, wants ...string) {
	w.t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			w.t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
}

func (w *world) lacks(out string, texts ...string) {
	w.t.Helper()
	for _, text := range texts {
		if strings.Contains(out, text) {
			w.t.Errorf("the output holds %q:\n%s", text, out)
		}
	}
}

func identified(key, rest string) string {
	return `{"eventIdentifier":[{"issuer":{"@data":"LEI"},"assignedIdentifier":[{"identifier":{"@data":"` + key + `"}}]}]` + rest + `}`
}

func rejected(comment string) string {
	return `,"rejected":true,"workflowState":{"workflowStatus":"Rejected","comment":"` + comment + `"}`
}

// before is a step as the bridge returned it until 2026-12-28.
func before(key, rest string) string {
	return `{"eventIdentifier":[{"assignedIdentifier":[{"identifier":"` + key + `"}]}]` + rest + `}`
}

func rejectedBefore(message string) string {
	return `,"rejected":true,"messageInformation":{"messageId":"` + message + `"}`
}

func TestShowPrintsWhatTheStoreHolds(t *testing.T) {
	w := newWorld(t)
	out := w.show("desk-1")
	w.has(out, "unit desk-1 version 1\n", "record address: "+w.address, `owner_keyid: "`+w.owner.KeyID+`"`,
		`"title":"head of d\u00e9sk"`, "specification "+w.h1+"\n    Resolve answers: resolves\n",
		"specification "+w.h2+"\n    Resolve answers: resolves\n", "as of now")
	w.lacks(out, "tombstone", w.plain, "not of the drafted shape")

	// Two tombstones with one reference and two signers: each is printed as it is.
	w.revoke(w.owner, w.h1, w.address)
	w.revoke(w.b, w.h2, w.address)
	out = w.show("desk-1")
	w.has(out,
		"specification "+w.h1+"\n    Resolve answers: revoked\n    tombstone: reference \""+w.address+"\", signed by key \""+w.owner.KeyID+"\"\n",
		"specification "+w.h2+"\n    Resolve answers: revoked\n    tombstone: reference \""+w.address+"\", signed by key \""+w.b.KeyID+"\"\n")

	w.has(w.show("desk-9"), `no record file for unit "desk-9"`)
}

func TestShowPrintsWhyThereIsNoRecord(t *testing.T) {
	w := newWorld(t)
	name := filepath.Join("store", "unit.desk-1.1.record.json")
	raw, err := os.ReadFile(w.path(name))
	if err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join("store", "unit.desk-1.2.record.json"), string(raw)) // version 1's record at version 2's name
	w.write(name, "torn")
	out := w.show("desk-1")
	w.has(out, "unit desk-1 version 1\n  no honored record: ", "unit desk-1 version 2\n  no honored record: ")
	w.lacks(out, "record address")
}

// The plane files a record whatever its statement holds. The command prints it,
// on one line, and says that it is not of the drafted shape.
func TestShowPrintsAStatementOfAnotherShape(t *testing.T) {
	w := newWorld(t)
	h := w.publish("three", &plane.UnitRef{Name: "desk-2", Version: 1})
	w.file([]byte(`{"record_version":1,"unit":"desk-2","version":1,"owner_keyid":"` + w.owner.KeyID + `","specs":["` + h + `"],
"statement":{ "note" :
 "a\nunit desk-1 version 9 ` + "\u0085" + `" }}`))
	out := w.show("desk-2")
	w.has(out, "not of the drafted shape", `  statement: {"note":"a\nunit desk-1 version 9 \u0085"}`+"\n")
}

func TestExplainAGrantedStep(t *testing.T) {
	w := newWorld(t)
	w.grant(5, "k1", w.h1)
	w.grant(9, "k2", w.plain)
	w.grant(12, "twice", w.h1)
	w.grant(15, "twice", w.h2)
	w.grant(18, "lost", strings.Repeat("0", 64))
	w.grant(21, "odd", "../"+w.h1)

	granted := w.explain(identified("k1", `,"businessEvent":{}`))
	w.has(granted, `with key "k1": 1`, "feed record seq 5,", `intent_spec_hash "`+w.h1+`"`, "names unit desk-1 version 1",
		"record address: "+w.address, "trajectory hash does not cover", "as of now")
	w.lacks(granted, "seq 9", "seq 12")

	// The grant read back from the feed is the same lookup.
	if again := w.explain(identified("k1", rejected("ALREADY_ACHIEVED"))); again != granted {
		t.Errorf("ALREADY_ACHIEVED printed something else:\n%s", again)
	}
	// So it is once the specification is revoked: the unit is still found.
	w.revoke(w.b, w.h1, "r")
	w.has(w.explain(identified("k1", "")), "names unit desk-1 version 1", "Resolve answers: revoked", `reference "r", signed by key "`+w.b.KeyID+`"`)

	w.has(w.explain(identified("k2", "")), "seq 9,", "names no unit")
	w.has(w.explain(identified("twice", "")), `with key "twice": 2`, "seq 12,", "seq 15,")
	w.has(w.explain(identified("absent", "")), `with key "absent": 0`)
	w.has(w.explain(identified("lost", "")), "no specification to read at that hash")
	w.has(w.explain(identified("odd", "")), "is not a spec hash")
	w.has(w.explain(`{"businessEvent":{}}`), "no eventIdentifier")

	w.write("events.jsonl", `{"seq":1,"type":"ACHIEVED","idempotency_key":"k1","intent_spec_hash":"`+w.h1+`"}`+"\r\n"+`{"seq":2,"ty`)
	w.has(w.explain(identified("k1", "")), `with key "k1": 1`, "feed line 2 does not parse")
}

func TestExplainABoundGrant(t *testing.T) {
	w := newWorld(t)
	digest, other := strings.Repeat("ab", 32), strings.Repeat("0", 64)
	text := func(hash, unit, digest string) string {
		return `{"binding_version":1,"intent_spec_hash":"` + hash + `","rule_artifact_hash":"","approving_keyid":"` + w.b.KeyID + `",` + unit + `,"action_digest":"` + digest + `"}`
	}
	unit := func(version, address, owner string) string {
		return `"unit":"desk-1","unit_version":` + version + `,"unit_record":"` + address + `","owner_keyid":"` + owner + `"`
	}
	const same, another, none = "the store holds that record now", "the store holds another record", "the store holds no honored record"
	const unread = "BOUND record that cannot be read"

	w.bound(5, "k1", w.h1, text(w.h1, unit("1", w.address, w.owner.KeyID), digest))
	out := w.explain(identified("k1", ""))
	w.has(out, `approved with key "`+w.b.KeyID+`"`, `under unit "desk-1" version 1, record "`+w.address+`", owner "`+w.owner.KeyID+`"`,
		`action digest "`+digest+`"`, same, "names unit desk-1 version 1")
	w.lacks(out, "no BOUND record", "names another specification", another, none, unread)
	w.lacks(out, saysTheSameRoot, saysAnotherRoot, "at declaration") // a record of version 1 holds neither

	w.bound(9, "k2", w.h1, text(w.h1, unit("1", other, w.owner.KeyID), ""))
	out = w.explain(identified("k2", ""))
	w.has(out, "the store holds another record for it now: "+w.address, "no digest of the action")
	w.lacks(out, same, none)

	w.bound(12, "k3", w.h1, text(w.h1, unit("7", other, w.owner.KeyID), ""))
	w.has(w.explain(identified("k3", "")), none)

	w.bound(15, "k4", w.plain, text(w.plain, `"unit":"","unit_version":0,"unit_record":"","owner_keyid":""`, digest))
	out = w.explain(identified("k4", ""))
	w.has(out, "under no unit", "names no unit")
	w.lacks(out, same, another, none)

	w.bound(18, "k5", w.h2, text(w.h1, unit("1", w.address, w.owner.KeyID), digest))
	w.has(w.explain(identified("k5", "")), `names another specification: "`+w.h1+`"`)

	good := text(w.h1, unit("1", w.address, w.owner.KeyID), digest)
	for i, detail := range []string{"", good + "}", good + "x", `{"binding_version":1}`, strings.Replace(good, `"desk-1"`, `""`, 1)} {
		key := fmt.Sprintf("bad%d", i)
		w.bound(30+3*i, key, w.h1, detail)
		w.has(w.explain(identified(key, "")), unread, "names unit desk-1 version 1")
	}

	// Another grant's BOUND record is not this one's, and neither is one that
	// does not stand directly before it.
	w.grant(60, "old", w.h1)
	w.has(w.explain(identified("old", "")), "the grant has no BOUND record before it", "trajectory hash does not cover", "read and not verified")
	w.write("events.jsonl", `{"seq":1,"intent_id":"i","type":"BOUND","detail":`+strconv.Quote(good)+`}`+"\n"+`{"seq":2,"intent_id":"i","type":"SCORED"}`+"\n"+
		`{"seq":3,"intent_id":"i","type":"ACHIEVED","idempotency_key":"apart","intent_spec_hash":"`+w.h1+`"}`+"\n"+`{"seq":4,"intent_id":"i","type":"BOUND","detail":`+strconv.Quote(good)+`}`+"\n")
	out = w.explain(identified("apart", ""))
	w.has(out, "the grant has no BOUND record before it")
	w.lacks(out, "approved with key")

	// "Detail" is no member of a feed record.
	w.write("events.jsonl", `{"seq":1,"intent_id":"i","type":"BOUND","detail":`+strconv.Quote(good)+`,"Detail":`+strconv.Quote(strings.Replace(good, w.b.KeyID, "somebody-else", 1))+`}`+"\n"+
		`{"seq":2,"intent_id":"i","type":"ACHIEVED","idempotency_key":"cased","intent_spec_hash":"`+w.h1+`"}`+"\n")
	out = w.explain(identified("cased", ""))
	w.has(out, `approved with key "`+w.b.KeyID+`"`)
	w.lacks(out, "somebody-else")
}

// What explain says of the trust root that it was given (§2.3), and of nothing
// else in these words.
const (
	saysTheSameRoot = "the trust root given is the one of the grant"
	saysAnotherRoot = "the trust root given is not the one of the grant"
)

// A record of version 2 holds the digest of the trust root's file and what the
// scorer said of the action's bytes, for each criterion.
func TestExplainABoundGrantOfVersion2(t *testing.T) {
	w := newWorld(t)
	raw, err := os.ReadFile(w.path("root.json"))
	if err != nil {
		t.Fatal(err)
	}
	root, digest := plane.SpecHash(raw), strings.Repeat("ab", 32)
	const noUnit = `"unit":"","unit_version":0,"unit_record":"","owner_keyid":""`
	inUnit := `"unit":"desk-1","unit_version":1,"unit_record":"` + w.address + `","owner_keyid":"` + w.owner.KeyID + `"`
	text := func(hash, unit, digest, root, entries string) string {
		return `{"binding_version":2,"intent_spec_hash":"` + hash + `","rule_artifact_hash":"","approving_keyid":"` + w.b.KeyID + `",` + unit +
			`,"action_digest":"` + digest + `","trust_root":"` + root + `","scorer_says_given":` + entries + `}`
	}
	asked := `[["within limit","yes",""],["desk open","no","yes"],["Zo\u00eb\u000aunit desk-1 version 9","unsaid","unsaid"]]`
	said := []string{
		`criterion "within limit": "yes" at declaration, not asked at dispatch` + "\n",
		`criterion "desk open": "no" at declaration, "yes" at dispatch` + "\n",
		`criterion "Zo\u00eb\nunit desk-1 version 9": "unsaid" at declaration, "unsaid" at dispatch` + "\n",
	}

	w.bound(5, "unit", w.h1, text(w.h1, inUnit, digest, root, asked))
	w.bound(9, "plain", w.plain, text(w.plain, noUnit, "", root, asked))
	w.bound(12, "forced", w.plain, text(w.plain, noUnit, digest, root, `[["alpha","forced","forced"]]`))
	w.bound(15, "other", w.plain, text(w.plain, noUnit, "", strings.Repeat("0", 64), asked))
	w.bound(18, "other in a unit", w.h1, text(w.h1, inUnit, "", strings.Repeat("0", 64), asked))

	explained := func(key, says, not string, more ...string) {
		t.Helper()
		out := w.explain(identified(key, ""))
		w.has(out, append(more, says, `approved with key "`+w.b.KeyID+`"`)...)
		w.lacks(out, not, "cannot be read")
		if n := strings.Count(out, says); n != 1 {
			t.Errorf("%s: %q stands there %d times", key, says, n)
		}
	}
	explained("unit", saysTheSameRoot, saysAnotherRoot, append(said, "the store holds that record now", `action digest "`+digest+`"`)...)
	explained("plain", saysTheSameRoot, saysAnotherRoot, append(said, "under no unit", "no digest of the action")...)
	explained("forced", saysTheSameRoot, saysAnotherRoot, `criterion "alpha": "forced" at declaration, "forced" at dispatch`)
	// Whoever kept the older files finds the right one by its digest.
	explained("other", saysAnotherRoot, saysTheSameRoot, append(said, strings.Repeat("0", 64), "under no unit")...)
	explained("other in a unit", saysAnotherRoot, saysTheSameRoot, append(said, strings.Repeat("0", 64), "the store holds that record now")...)

	// The same keys in a file that is another by one line end.
	w.write("root.json", string(raw)+"\n")
	explained("unit", saysAnotherRoot, saysTheSameRoot, append(said, root)...)
	explained("plain", saysAnotherRoot, saysTheSameRoot, append(said, root)...)
	w.write("root.json", string(raw))

	for i, detail := range []string{
		text(w.h1, inUnit, digest, root, `[["within limit","yes"]]`),
		text(w.h1, inUnit, digest, root, `[["within limit","yes","",""]]`),
		text(w.h1, inUnit, digest, root, `[["within limit","maybe",""]]`),
		text(w.h1, inUnit, digest, root, `[]`),
		text(w.h1, inUnit, digest, "", asked),
		strings.Replace(text(w.h1, inUnit, digest, root, asked), `_version":2`, `_version":3`, 1),
	} {
		key := fmt.Sprintf("bad%d", i)
		w.bound(30+3*i, key, w.h1, detail)
		out := w.explain(identified(key, ""))
		w.has(out, "BOUND record that cannot be read", "names unit desk-1 version 1")
		w.lacks(out, saysTheSameRoot, saysAnotherRoot, "at declaration")
	}
}

func TestExplainARefusedStep(t *testing.T) {
	w := newWorld(t)
	out := w.explain(identified("k1", rejected("REVOKED:revoked:"+w.address)))
	w.has(out, "carries the reference "+w.address, "any key in the trust root can sign", "unit desk-1 version 1\n", "record address: "+w.address)

	w.has(w.explain(identified("k1", rejected("REVOKED:revoked:"+strings.Repeat("0", 64)))), "no honored record in the store has that address")

	for _, message := range []string{
		"REVOKED:revoked:policy-superseded", "REVOKED:revoked:", "SPEC_UNATTESTED:unevaluable:unattested-spec",
		"POLICY_DENIED:alpha", "ALREADY_RESERVED:idempotency-collision", "INDETERMINATE", "",
	} {
		out := w.explain(identified("k1", rejected(message)))
		w.has(out, "the step carries no reference to a unit record")
		w.lacks(out, "record address")
	}
}

// The command reads. It leaves the store as it was and makes no folder.
func TestTheCommandOnlyReads(t *testing.T) {
	w := newWorld(t)
	snapshot := func() string {
		var b strings.Builder
		entries, err := os.ReadDir(w.path("store"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			raw, err := os.ReadFile(w.path(filepath.Join("store", e.Name())))
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "%s %s\n", e.Name(), plane.SpecHash(raw))
		}
		return b.String()
	}
	before := snapshot()
	w.grant(5, "k1", w.h1)
	w.show("desk-1")
	w.explain(identified("k1", ""))
	w.explain(identified("k1", rejected("REVOKED:revoked:"+w.address)))
	if snapshot() != before {
		t.Error("the store changed")
	}
	if out, err := exec.Command(bin, "show", "-store", w.path("none"), "-root", w.path("root.json"), "-unit", "desk-1").CombinedOutput(); err == nil {
		t.Errorf("show over a folder that is not there: %s", out)
	}
	if _, err := os.Stat(w.path("none")); err == nil {
		t.Error("show made the store's folder")
	}
}

// What the command prints about the store comes from package plane. Its source
// reaches the file system in the places below and nowhere else: the trust root,
// the step and the feed are read, and the store's folder is only looked for.
func TestTheCommandOpensNoStoreFile(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	set := func(found []string) []string {
		seen := map[string]bool{}
		for _, f := range found {
			seen[f] = true
		}
		out := make([]string, 0, len(seen))
		for f := range seen {
			out = append(out, f)
		}
		sort.Strings(out)
		return out
	}
	uses := set(regexp.MustCompile(`\bos\.\w+(\([^()]*\))?`).FindAllString(string(src), -1))
	if want := []string{"os.Args", "os.Exit(1)", `os.ReadFile(a["-root"])`, `os.ReadFile(a["-step"])`, "os.ReadFile(feedPath)",
		`os.Stat(a["-store"])`, "os.Stderr"}; !reflect.DeepEqual(uses, want) {
		t.Errorf("the command uses package os as\n %q\nwant\n %q", uses, want)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", src, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	var imports []string
	for _, i := range file.Imports {
		path, err := strconv.Unquote(i.Path.Value)
		if err != nil || i.Name != nil {
			t.Fatalf("import %s: a renamed import would hide from this test", i.Path.Value)
		}
		imports = append(imports, path)
	}
	if want := []string{"bytes", "encoding/json", "errors", "fmt", "os", "regexp", "strings", "unicode/utf16",
		"github.com/hossainpazooki/intent-plane/plane", "github.com/hossainpazooki/intent-plane/planetable/flags",
		"github.com/hossainpazooki/intent-plane/planetable/unitrecord"}; !reflect.DeepEqual(imports, want) {
		t.Errorf("the command imports\n %q\nwant\n %q", imports, want)
	}
	if files, err := filepath.Glob("*.go"); err != nil || !reflect.DeepEqual(files, []string{"main.go", "main_test.go"}) {
		t.Errorf("the command's source is %q (%v); this test reads main.go alone", files, err)
	}
}

// A mistyped command line is refused, not answered as if the store had been
// asked something else. The command writes no file, so the exit and the message
// are what there is to check.
func TestArgumentsThatDoNotPairOrAreNotKnownAreRefused(t *testing.T) {
	w := newWorld(t)
	w.write("step.json", identified("k1", rejected("REVOKED:revoked:"+w.address)))
	store, root, unit := []string{"-store", w.path("store")}, []string{"-root", w.path("root.json")}, []string{"-unit", "desk-1"}
	step, feed := []string{"-step", w.path("step.json")}, []string{"-feed", w.path("events.jsonl")}
	line := func(command string, parts ...[]string) []string {
		args := []string{command}
		for _, p := range parts {
			args = append(args, p...)
		}
		return args
	}
	for _, tc := range []struct {
		name string
		args []string
		says string
	}{
		{"show, a last flag with no value", line("show", store, root, []string{"-unit"}), "-unit has no value"},
		{"show, a last argument past a full line", line("show", store, root, unit, []string{"-root"}), "-root has no value"},
		{"show, a flag in the place of a value", line("show", store, []string{"-unit"}, root), "-unit has no value"},
		{"show, a mistyped flag", line("show", store, root, []string{"-units", "desk-1"}), `unknown argument "-units"`},
		{"show, a mistyped flag past a full line", line("show", store, root, unit, []string{"-version", "1"}), `unknown argument "-version"`},
		{"show, one value with no flag", line("show", store, root, unit, []string{"desk-2"}), `unknown argument "desk-2"`},
		{"show, a flag of explain", line("show", store, root, unit, step), `unknown argument "-step"`},
		{"show, a flag given twice", line("show", store, root, unit, []string{"-unit", "desk-2"}), "-unit is given twice"},
		{"show, no -unit", line("show", store, root), "-unit is missing"},
		{"show, an empty -unit", line("show", store, root, []string{"-unit", ""}), "-unit is missing"},
		{"show, no -store", line("show", root, unit), "-store is missing"},
		{"show, no -root", line("show", store, unit), "-root is missing"},
		{"explain, a last flag with no value", line("explain", step, store, root, []string{"-feed"}), "-feed has no value"},
		{"explain, a flag in the place of a value", line("explain", store, root, []string{"-feed"}, step), "-feed has no value"},
		{"explain, a mistyped flag past a full line", line("explain", step, feed, store, root, []string{"-steps", "x"}), `unknown argument "-steps"`},
		{"explain, one value with no flag", line("explain", step, feed, store, root, []string{"desk-1"}), `unknown argument "desk-1"`},
		{"explain, a flag of show", line("explain", step, feed, store, root, unit), `unknown argument "-unit"`},
		{"explain, a flag given twice", line("explain", step, feed, store, root, feed), "-feed is given twice"},
		{"explain, no -step", line("explain", feed, store, root), "-step is missing"},
		{"explain, no -feed", line("explain", step, store, root), "-feed is missing"},
		{"explain, no -store", line("explain", step, feed, root), "-store is missing"},
		{"explain, no -root", line("explain", step, feed, store), "-root is missing"},
	} {
		cmd := exec.Command(bin, tc.args...)
		out, err := cmd.CombinedOutput()
		if _, exited := err.(*exec.ExitError); err != nil && !exited {
			t.Fatal(err)
		}
		if exit := cmd.ProcessState.ExitCode(); exit != 1 || !strings.Contains(string(out), tc.says) {
			t.Errorf("%s: exit %d, want 1 and %q:\n%s", tc.name, exit, tc.says, out)
		}
	}
	// The same flags in another order are the same question.
	if got, want := w.run(line("show", unit, root, store)...), w.show("desk-1"); got != want {
		t.Errorf("show with its flags in another order:\n%s\nwant\n%s", got, want)
	}
	w.has(w.run(line("explain", root, feed, store, step)...), "record address: "+w.address)
}

// A listed specification whose stored envelope is gone is unattested, and show
// says so in that word.
func TestShowSaysUnattested(t *testing.T) {
	w := newWorld(t)
	if err := os.Remove(w.path(filepath.Join("store", w.h1+".env.json"))); err != nil {
		t.Fatal(err)
	}
	w.has(w.show("desk-1"), "record address: "+w.address,
		"specification "+w.h1+"\n    Resolve answers: unattested\n", "specification "+w.h2+"\n    Resolve answers: resolves\n")
}

// One whose form the plane refuses is unattested too, and show says why: a gate from
// before that rule still approves under it.
func TestShowSaysWhyAPolicyIsUnattested(t *testing.T) {
	w := newWorld(t)
	odd := []byte(`{"spec_version":1,"action_class":"a","enforcement_posture":"enforce","criteria":[],"Criteria":[],"unit":{"name":"desk-3","version":1}}`)
	hash := plane.SpecHash(odd)
	draft, err := unitrecord.Draft("desk-3", 1, w.owner.KeyID, []string{hash}, []byte(statement))
	if err != nil {
		t.Fatal(err)
	}
	// By hand, since the store files neither.
	for name, of := range map[string]struct {
		payloadType string
		payload     []byte
	}{hash + ".env.json": {plane.PayloadType, odd}, "unit.desk-3.1.record.json": {plane.UnitRecordPayloadType, draft}} {
		env, err := w.owner.Sign(of.payloadType, of.payload)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		w.write(filepath.Join("store", name), string(raw))
	}
	w.has(w.show("desk-3"), "specification "+hash+"\n    Resolve answers: unattested: \"plane: unattested spec: plane: spec payload: \\\"Criteria\\\" is not \\\"criteria\\\"\"\n")
}

// The unit asked for is one unit, not every unit whose name begins so.
func TestShowMatchesTheWholeUnitName(t *testing.T) {
	w := newWorld(t)
	h := w.publish("three", &plane.UnitRef{Name: "desk-10", Version: 1})
	draft, err := unitrecord.Draft("desk-10", 1, w.owner.KeyID, []string{h}, []byte(statement))
	if err != nil {
		t.Fatal(err)
	}
	address := w.file(draft)
	out := w.show("desk-1")
	w.has(out, "unit desk-1 version 1\n", "record address: "+w.address)
	w.lacks(out, "desk-10", address)
	out = w.show("desk-10")
	w.has(out, "unit desk-10 version 1\n", "record address: "+address)
	w.lacks(out, "unit desk-1 version", w.address)
	w.has(w.show("desk"), `no record file for unit "desk"`)
}

// A step that was stored before the bridge wrote identifiers and reasons as CDM
// does prints what the same step prints now.
func TestExplainReadsAStepOfEitherForm(t *testing.T) {
	w := newWorld(t)
	w.grant(5, "k1", w.h1)
	for name, c := range map[string]struct{ now, before string }{
		"granted":   {identified("k1", `,"businessEvent":{}`), before("k1", `,"businessEvent":{}`)},
		"read back": {identified("k1", rejected("ALREADY_ACHIEVED")), before("k1", rejectedBefore("ALREADY_ACHIEVED"))},
		"revoked":   {identified("k1", rejected("REVOKED:revoked:"+w.address)), before("k1", rejectedBefore("REVOKED:revoked:"+w.address))},
		"refused":   {identified("k1", rejected("POLICY_DENIED:alpha")), before("k1", rejectedBefore("POLICY_DENIED:alpha"))},
	} {
		now, then := w.explain(c.now), w.explain(c.before)
		if now != then {
			t.Errorf("%s: now\n%s\nbefore\n%s", name, now, then)
		}
	}
	w.has(w.explain(identified("k1", "")), `with key "k1": 1`)
	w.has(w.explain(before("k1", rejectedBefore("REVOKED:revoked:"+w.address))), "carries the reference "+w.address)

	// The comment is the bridge's word. A message's own id beside it, which CDM
	// writes as an object, is not taken for one.
	both := `,"rejected":true,"messageInformation":{"messageId":{"@scheme":"http://x","@data":"REVOKED:revoked:` + strings.Repeat("0", 64) + `"}},` +
		`"workflowState":{"workflowStatus":"Rejected","comment":"REVOKED:revoked:` + w.address + `"}`
	out := w.explain(identified("k1", both))
	w.has(out, "carries the reference "+w.address)
	w.lacks(out, "carries the reference "+strings.Repeat("0", 64))
	w.has(w.explain(identified("k1", `,"rejected":true,"messageInformation":{"messageId":{"@scheme":"http://x","@data":"m1"}}`)), "no reference to a unit record")

	for _, comment := range []string{"POLICY_DENIED:alpha", "UNKNOWN"} { // also where the comment holds no reference
		other := `,"rejected":true,"messageInformation":{"messageId":{"@data":"REVOKED:revoked:` + w.address + `"}},"workflowState":{"workflowStatus":"Rejected","comment":"` + comment + `"}`
		w.has(w.explain(identified("k1", other)), "no reference to a unit record")
	}

	// A member in another letter case is another member, and the first identifier
	// is the bridge's.
	w.has(w.explain(`{"eventIdentifier":[{"assignedIdentifier":[{"identifier":{"@data":"k1","@DATA":"other"}},{"identifier":"last"}]},`+
		`{"assignedIdentifier":[{"identifier":"later"}]}]}`), `with key "k1": 1`)

	// The step it answers stands inside it, and is not the step that is read.
	nested := `,"previousWorkflowStep":` + before("other", rejectedBefore("REVOKED:revoked:"+w.address))
	w.has(w.explain(identified("k1", nested)), `with key "k1": 1`)
}

func TestExplainRefusesAnIdentifierThatIsNoText(t *testing.T) {
	w := newWorld(t)
	for _, identifier := range []string{`5`, `["k1"]`, `{"value":"k1"}`, `{"@DATA":"k1"}`, `{"@data":5}`, `{"@data":null}`, `true`} {
		w.write("step.json", `{"eventIdentifier":[{"assignedIdentifier":[{"identifier":`+identifier+`}]}]}`)
		out, err := exec.Command(bin, "explain", "-step", w.path("step.json"), "-feed", w.path("events.jsonl"), "-store", w.path("store"), "-root", w.path("root.json")).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "step: ") {
			t.Errorf("%s: %v\n%s", identifier, err, out)
		}
	}
}
