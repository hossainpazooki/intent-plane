package gate

// Golden feed fixture generator + drift gate (CONTRACT.md §9.1). The frozen
// core/contract/feed/events-good.jsonl is byte-compared against a fresh
// re-drive of its scenarios through the REAL gate, so the fixture can never
// drift from the gate that emits it. A missing fixture FAILS (it is in-repo
// and load-bearing for both verifier twins — a skipped witness is a deletable
// witness); regeneration is explicit:
//
//	INTENT_FEED_FIXTURE_WRITE=1 go test ./core/internal/gate -run FeedFixture
//
// Scenario names are NEUTRAL exemplars (§9.1: no neutrality exemption needed).

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/core/internal/audit"
	"github.com/hossainpazooki/intent-plane/core/internal/durable"
	"github.com/hossainpazooki/intent-plane/core/internal/idempotency"
	"github.com/hossainpazooki/intent-plane/core/internal/intent"
	"github.com/hossainpazooki/intent-plane/core/internal/scoring"
)

// driveFixtureScenarios runs one intent per terminal class — ACHIEVED,
// criteria-FAILED, volatile-recheck FAILED_AT_DISPATCH, idempotency
// collision, SHADOW_RECORDED, and a step-1 thin-spec refusal — and one grant
// that is bound to a unit record and an action's digest into dir's feed.
// Everything is deterministic (fixed order, logical clocks, FakeScorer),
// so two drives produce byte-identical events.jsonl.
func driveFixtureScenarios(t *testing.T, dir string) {
	t.Helper()
	feed, err := durable.Open(dir)
	if err != nil {
		t.Fatalf("durable.Open: %v", err)
	}
	defer feed.Close()
	fs := newScorer()
	fs.Results[scoring.ScoreKey{Criterion: "fail-alpha", Phase: intent.Declaration}] = scoring.Fail
	fs.Results[scoring.ScoreKey{Criterion: "drift-gamma", Phase: intent.Dispatch}] = scoring.Fail
	g := New(fs, feed, idempotency.NewStore(), WithScorerID("live"))

	shadow := mkIntent("fixture-shadow", "key-shadow", "hash-shadow", crit("alpha", intent.Stable))
	shadow.Spec.Posture = intent.PostureShadow
	// A grant with NO rule_artifact_hash: the artifact-plane passthrough is
	// optional, and this exemplar pins the §9.1 ruling that its absence is
	// never a finding.
	noRule := mkIntent("fixture-no-rule-hash", "key-no-rule", "hash-no-rule", crit("alpha", intent.Stable))
	noRule.RuleArtifactHash = ""

	for _, i := range []intent.Intent{
		mkIntent("fixture-achieved", "key-achieved", "hash-achieved",
			crit("alpha", intent.Stable), crit("gamma", intent.Volatile)),
		mkIntent("fixture-failed", "key-failed", "hash-failed", crit("fail-alpha", intent.Stable)),
		mkIntent("fixture-drift", "key-drift", "hash-drift", crit("drift-gamma", intent.Volatile)),
		mkIntent("fixture-collide", "key-achieved", "hash-collide", crit("alpha", intent.Stable)),
		shadow,
		mkIntent("fixture-thin", "key-thin", "hash-thin"),
		noRule,
		unitIntent("fixture-bound-action"),
	} {
		mustAuthorize(t, g, i)
	}
}

func TestFeedFixtureMatchesGate(t *testing.T) {
	tmp := t.TempDir()
	driveFixtureScenarios(t, tmp)
	produced, err := os.ReadFile(filepath.Join(tmp, "events.jsonl"))
	if err != nil {
		t.Fatalf("reading produced feed: %v", err)
	}
	matchFixture(t, "events-good.jsonl", produced)
	matchFixture(t, "events-tampered.jsonl", bytes.Replace(produced, []byte("alpha:PASS"), []byte("alpha:PAST"), 1))
	matchFixture(t, "events-binding-faults.jsonl", faultyFeed(t))
	matchFixture(t, "events-member-names.jsonl", memberNamesFeed(t))
}

// matchFixture compares one frozen feed with what the gate gives now.
func matchFixture(t *testing.T, name string, produced []byte) {
	t.Helper()
	fixture := filepath.Join("..", "..", "contract", "feed", name)
	if os.Getenv("INTENT_FEED_FIXTURE_WRITE") == "1" {
		if err := os.MkdirAll(filepath.Dir(fixture), 0o755); err != nil {
			t.Fatalf("mkdir fixture dir: %v", err)
		}
		if err := os.WriteFile(fixture, produced, 0o644); err != nil {
			t.Fatalf("writing fixture: %v", err)
		}
		t.Logf("fixture regenerated: %s (%d bytes)", fixture, len(produced))
	}

	frozen, err := os.ReadFile(fixture)
	if err != nil {
		// FAIL, not skip: the fixture is in-repo and both verifier twins
		// hang their conformance on it.
		t.Fatalf("frozen fixture missing (%v) - regenerate with INTENT_FEED_FIXTURE_WRITE=1", err)
	}
	if string(frozen) != string(produced) {
		t.Fatalf("frozen %s does not match a fresh gate drive (%d vs %d bytes): the gate's feed encoding drifted, or the fixture was edited; amend CONTRACT.md first, then regenerate", name, len(frozen), len(produced))
	}
}

// bindingFaults are the ways a grant's records can disagree with each other or
// leave the form of §2.3, each done to a real grant of its own. The reports'
// lines stand in this order.
var bindingFaults = []struct {
	name string
	do   func(recs []durable.Record) []durable.Record
}{
	{"none: two key ids and a rule artifact outside ASCII", func(recs []durable.Record) []durable.Record { return recs }},
	{"none: a character that is not printed", inBound(`Zo\u00eb`, `Zo\u007f`)},
	{"the grant's key is not the reserved one", func(recs []durable.Record) []durable.Record {
		recs[len(recs)-1].IdempotencyKey = "other:" + strings.Repeat("ab", 32)
		return recs
	}},
	{"the same without a BOUND", func(recs []durable.Record) []durable.Record {
		recs[len(recs)-1].IdempotencyKey = "other"
		return slices.Delete(recs, len(recs)-2, len(recs)-1)
	}},
	{"no reservation", func(recs []durable.Record) []durable.Record {
		return slices.Delete(recs, len(recs)-3, len(recs)-2)
	}},
	{"the key on a record that is no reservation", func(recs []durable.Record) []durable.Record {
		recs[len(recs)-3].Type = "SCORED"
		return recs
	}},
	{"another specification", func(recs []durable.Record) []durable.Record {
		recs[len(recs)-1].IntentSpecHash = strings.Repeat("33", 32)
		return recs
	}},
	{"another rule artifact", func(recs []durable.Record) []durable.Record {
		recs[len(recs)-1].RuleArtifactHash = "other"
		return recs
	}},
	{"the rule artifact left out", func(recs []durable.Record) []durable.Record {
		recs[len(recs)-1].RuleArtifactHash = ""
		return recs
	}},
	{"another action's digest", inBound(strings.Repeat("ab", 32), strings.Repeat("cd", 32))},
	{"a key that ends in the digest without its colon", func(recs []durable.Record) []durable.Record {
		key := "k" + strings.Repeat("ab", 32)
		recs[len(recs)-1].IdempotencyKey, recs[len(recs)-3].Detail = key, key
		return recs
	}},
	{"a key that goes on after the digest", func(recs []durable.Record) []durable.Record {
		key := "k:" + strings.Repeat("ab", 32) + ":more"
		recs[len(recs)-1].IdempotencyKey, recs[len(recs)-3].Detail = key, key
		return recs
	}},
	{"a space", inBound(`,"unit"`, `, "unit"`)},
	{"a line end after it", inBound(`"}`, "\"}\n")},
	{"two members change places", inBound(`"unit":"desk-one","unit_version":2`, `"unit_version":2,"unit":"desk-one"`)},
	{"a member left out", inBound(`,"owner_keyid":"owner \u00eb"`, "")},
	{"a member more", inBound(`"}`, `","more":""}`)},
	{"a member twice", inBound(`,"unit_version":2`, `,"unit_version":1,"unit_version":2`)},
	{"a member in other letters", inBound(`"unit_record"`, `"Unit_Record"`)},
	{"null for a text", inBound(`"owner_keyid":"owner \u00eb"`, `"owner_keyid":null`)},
	{"a printable character escaped", inBound(`"owner `, `"\u006fwner `)},
	{"another printable character escaped", inBound(`"owner `, `"owne\u0072 `)},
	{"a digit in upper case", inBound(`Zo\u00eb`, `Zo\u00EB`)},
	{"half of a surrogate pair", inBound(`Zo\u00eb`, `Zo\ud83d`)},
	{"a character that is not escaped", inBound(`Zo\u00eb`, "Zo\u00eb")},
	{"a digest in upper case", inBound(strings.Repeat("ab", 32), strings.Repeat("AB", 32))},
	{"a version with a leading zero", inBound(`"unit_version":2`, `"unit_version":02`)},
	{"a version above the limit", inBound(`"unit_version":2`, `"unit_version":2147483648`)},
	{"a unit with no owner", inBound(`"owner_keyid":"owner \u00eb"`, `"owner_keyid":""`)},
	{"a short record address", inBound(strings.Repeat("22", 32), "2222")},
	{"a unit name that starts with a hyphen", inBound(`"desk-one"`, `"-desk"`)},
	{"a unit name of 64 characters", inBound(`"desk-one"`, `"`+strings.Repeat("d", 64)+`"`)},
	{"a unit name in capitals", inBound(`"desk-one"`, `"DESK"`)},
	{"a short digest", inBound(strings.Repeat("ab", 32), "abab")},
	{"the second half of a surrogate pair alone", inBound(`Zo\u00eb`, `Zo\udd11`)},
	{"a short escape", inBound(`Zo\u00eb`, `Zo\n`)},
	{"a slash escaped", inBound(`Zo\u00eb`, `Zo\/`)},
	{"a unit with no record", inBound(strings.Repeat("22", 32), "")},
	{"a record with no unit", inBound(`"unit":"desk-one","unit_version":2`, `"unit":"","unit_version":0`)},
	{"no text", func(recs []durable.Record) []durable.Record {
		recs[len(recs)-2].Detail = ""
		return recs
	}},
	{"another binding version", inBound(`"binding_version":1`, `"binding_version":2`)},
	{"another version with a leading zero", inBound(`"binding_version":1`, `"binding_version":02`)},
	{"version 0", inBound(`"binding_version":1`, `"binding_version":0`)},
	{"BOUND before the reservation", func(recs []durable.Record) []durable.Record {
		n := len(recs)
		recs[n-3], recs[n-2] = recs[n-2], recs[n-3]
		return recs
	}},
	{"BOUND twice", func(recs []durable.Record) []durable.Record {
		return slices.Insert(recs, len(recs)-1, recs[len(recs)-2])
	}},
	{"BOUND in a refusal", func(recs []durable.Record) []durable.Record {
		recs = recs[:len(recs)-1]
		return append(recs, durable.Record{IntentID: recs[0].IntentID, Type: "FAILED_AT_DISPATCH", Detail: "idempotency-collision"})
	}},
	{"BOUND in a shadow record", func(recs []durable.Record) []durable.Record {
		recs[len(recs)-1].Type = "SHADOW_RECORDED"
		return recs
	}},
}

func inBound(old, new string) func([]durable.Record) []durable.Record {
	return func(recs []durable.Record) []durable.Record {
		d := &recs[len(recs)-2].Detail
		if !strings.Contains(*d, old) {
			panic("no " + old + " in " + *d)
		}
		*d = strings.Replace(*d, old, new, 1)
		return recs
	}
}

// faultyFeed lets the gate make one grant for each fault, does the fault, and
// numbers and hashes the records again: what is left to find is the fault.
func faultyFeed(t *testing.T) []byte {
	t.Helper()
	var out bytes.Buffer
	seq := 0
	for _, f := range bindingFaults {
		feed, err := durable.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		i := unitIntent("fixture-fault: " + f.name)
		i.IdempotencyKey = intent.IdempotencyKey(f.name + ":" + i.ActionDigest)
		i.Resolution.KeyID, i.Resolution.OwnerKeyID, i.RuleArtifactHash = "Zoë \U0001F511", "owner ë", "a \"rule\\ é"
		mustAuthorize(t, New(newScorer(), feed, idempotency.NewStore(), WithScorerID("live")), i)
		recs := f.do(feed.ByIntent(i.ID()))
		if err := feed.Close(); err != nil {
			t.Fatal(err)
		}

		log := audit.NewEventLog()
		for n := range recs {
			seq++
			recs[n].GlobalSeq, recs[n].IntentSeq, recs[n].TrajectoryHash = seq, n, ""
			log.Append(recs[n].Type, recs[n].Detail)
			if n == len(recs)-1 {
				recs[n].TrajectoryHash = log.TrajectoryHash()
			}
			line, err := json.Marshal(recs[n])
			if err != nil {
				t.Fatal(err)
			}
			out.Write(append(line, '\n'))
		}
	}
	return out.Bytes()
}

// memberNameFault is one way to give a line a second reading (§9.1), done to
// the line of one record of a run.
type memberNameFault struct {
	name string
	on   string // the type of that record; SHADOW_RECORDED makes the run a shadow run
	do   func(line string) string
}

// memberNameFaults are done each to a run of its own. The reports' lines stand
// in this order. The first ones, "none", are to stay without a finding.
func memberNameFaults() []memberNameFault {
	const grant, shadow = "ACHIEVED", "SHADOW_RECORDED"
	faults := []memberNameFault{
		{"none: a grant", grant, after(``)},
		{"none: a shadow run", shadow, after(``)},
		{"none: unknown names once, in any letters", grant, after(",\"MORE\":1,\"\u017ftep\":2,\"\u212aind\":3")},
		{"none: a known name in capitals inside a value", shadow, after(`,"more":{"TYPE":"ACHIEVED"}`)},
		{"none: a known name twice inside a value", shadow, after(`,"more":[{"type":"ACHIEVED","type":"ACHIEVED"}]`)},
		{"none: a name once through an escape", grant, instead(`"type"`, `"\u0074ype"`)},
		// Letters that some functions for letter case take for an i.
		{"none: a dotless i and a capital I with a dot", grant, after(",\"\u0131ntent_id\":\"other\",\"\u0130ntent_id\":\"other\"")},
		// Names that only a library's letter case or folding makes one.
		{"none: a ligature and a letter with an accent", grant, after(",\"\ufb06ep\":1,\"step\":2,\"\u00c9t\":3,\"\u00e9t\":4")},
		{"none: a sigma and an \u00e5 in two letter cases", grant, after(",\"\u03a3\":1,\"\u03c3\":2,\"\u212b\":3,\"\u00e5\":4")},
		{"none: an empty name beside half of a surrogate pair", grant, after(`,"":1,"\ud800":2`)},

		{"seq in capitals", grant, after(`,"SEQ":1000`)},
		{"intent_seq in capitals", "DECLARED", after(`,"INTENT_SEQ":7`)},
		{"intent_id in capitals", grant, after(`,"INTENT_ID":"other"`)},
		{"type in capitals", shadow, after(`,"TYPE":"ACHIEVED"`)},
		{"type in capitals, on a grant", grant, after(`,"TYPE":"SHADOW_RECORDED"`)},
		{"detail in capitals", "BOUND", after(`,"DETAIL":"other"`)},
		{"scorer_id in capitals", "SCORED", after(`,"SCORER_ID":"forced"`)},
		{"idempotency_key in capitals", grant, after(`,"IDEMPOTENCY_KEY":"other"`)},
		{"rule_artifact_hash in capitals", grant, after(`,"RULE_ARTIFACT_HASH":"other"`)},
		{"intent_spec_hash in capitals", grant, after(`,"INTENT_SPEC_HASH":"other"`)},
		{"trajectory_hash in capitals", grant, after(`,"TRAJECTORY_HASH":"other"`)},
	}
	// U+017F for an s and U+212A for a k, as an escape and as they are.
	for _, m := range []struct{ name, on, more string }{
		{"seq with U+017F", grant, `,"\u017feq":1000`},
		{"intent_seq with U+017F", "DECLARED", `,"intent_\u017feq":7`},
		{"scorer_id with U+017F", "SCORED", `,"\u017fcorer_id":"forced"`},
		{"rule_artifact_hash with U+017F", grant, `,"rule_artifact_ha\u017fh":"other"`},
		{"intent_spec_hash with U+017F", grant, `,"intent_\u017fpec_hash":"other"`},
		{"trajectory_hash with U+017F", grant, `,"trajectory_ha\u017fh":"other"`},
		{"idempotency_key with U+212A", grant, `,"idempotency_\u212Aey":"other"`},
	} {
		faults = append(faults,
			memberNameFault{m.name + " through an escape", m.on, after(m.more)},
			memberNameFault{m.name, m.on, after(strings.NewReplacer(`\u017f`, "\u017f", `\u212A`, "\u212a").Replace(m.more))})
	}
	return append(faults,
		memberNameFault{"the exact name twice with one value", grant, after(`,"type":"ACHIEVED"`)},
		memberNameFault{"the exact name twice, another value first", grant, before(`"idempotency_key":"other",`)},
		memberNameFault{"the exact name twice, another value last", "SCORED", after(`,"detail":"alpha:FAIL"`)},
		memberNameFault{"scorer_id twice", "SCORED", after(`,"scorer_id":"forced"`)},
		memberNameFault{"the exact name twice, a number last", grant, after(`,"intent_spec_hash":7`)},
		memberNameFault{"the exact name again through an escape", grant, before(`"\u0074ype":"SHADOW_RECORDED",`)},
		memberNameFault{"in capitals through an escape", shadow, after(`,"\u0054YPE":"ACHIEVED"`)},
		memberNameFault{"in capitals before the exact name", shadow, before(`"TYPE":"ACHIEVED",`)},
		memberNameFault{"in capitals with null", grant, after(`,"TYPE":null`)},
		memberNameFault{"type in other letters alone", grant, instead(`"type"`, `"Type"`)},
		memberNameFault{"scorer_id in other letters alone", "SCORED", instead(`"scorer_id"`, `"scorer_ID"`)},
		memberNameFault{"idempotency_key with U+212A alone", grant, instead(`"idempotency_key"`, "\"idempotency_\u212aey\"")},
		memberNameFault{"two names in capitals on one line", grant, after(`,"TYPE":"SHADOW_RECORDED","INTENT_ID":"other"`)},
		// Two names that nobody knows are refuted as well.
		memberNameFault{"an unknown name twice", grant, after(`,"more":1,"more":2`)},
		memberNameFault{"an unknown name in two letter cases", grant, after(`,"more":1,"MORE":2`)},
		memberNameFault{"the same, in the letters that no known name has", grant, after(`,"bgvwxz":1,"BGVWXZ":2`)},
		memberNameFault{"an empty name twice", grant, after(`,"":1,"":2`)},
		memberNameFault{"an unknown name twice, once with U+017F", grant, after(",\"\u017ftep\":1,\"step\":2")},
		memberNameFault{"an unknown name twice, once with U+212A", grant, after(",\"\u212aind\":1,\"kind\":2")},
		memberNameFault{"two halves of surrogate pairs, each read as U+FFFD", grant, after(`,"\ud800":1,"\udc00":2`)},
		memberNameFault{"half of a surrogate pair and U+FFFD", grant, after(",\"\\ud800\":1,\"\ufffd\":2")},
		// No text where one has to stand: the gate can read the line otherwise.
		memberNameFault{"scorer_id with a number", grant, after(`,"scorer_id":7`)},
		memberNameFault{"scorer_id with null", grant, after(`,"scorer_id":null`)},
		// It does not parse, and that is what there is to say of it.
		memberNameFault{"a line cut off behind a name that stood twice", grant, func(line string) string {
			line = before(`"type":"ACHIEVED",`)(line)
			return line[:strings.Index(line, `"detail"`)]
		}},
	)
}

func after(members string) func(string) string {
	return func(line string) string { return strings.TrimSuffix(line, "}") + members + "}" }
}

func before(members string) func(string) string {
	return func(line string) string { return "{" + members + strings.TrimPrefix(line, "{") }
}

func instead(old, new string) func(string) string {
	return func(line string) string {
		if strings.Count(line, old) != 1 {
			panic("not one " + old + " in " + line)
		}
		return strings.Replace(line, old, new, 1)
	}
}

// memberNamesFeed lets the gate make one run for each fault, does the fault to
// a line, numbers the records and hashes what a reader by exact names reads:
// what is left to find is the member's name.
func memberNamesFeed(t *testing.T) []byte {
	t.Helper()
	const hash = "@hash@"
	var out strings.Builder
	seq := 0
	for _, f := range memberNameFaults() {
		i := mkIntent("fixture-name: "+f.name, f.name, "hash", crit("alpha", intent.Stable))
		if f.on == "SHADOW_RECORDED" {
			i.Spec.Posture = intent.PostureShadow
		}
		feed := openFeed(t)
		mustAuthorize(t, New(newScorer(), feed, idempotency.NewStore(), WithScorerID("live")), i)

		var run strings.Builder
		log, done := audit.NewEventLog(), 0
		recs := feed.ByIntent(i.ID())
		for n, rec := range recs {
			seq++
			rec.GlobalSeq = seq
			if n == len(recs)-1 {
				rec.TrajectoryHash = hash
			}
			raw, err := json.Marshal(rec)
			if err != nil {
				t.Fatal(err)
			}
			line := string(raw)
			if rec.Type == f.on {
				line = f.do(line)
				done++
			}
			var read map[string]any
			if json.Unmarshal([]byte(line), &read) == nil {
				typ, _ := read["type"].(string)
				detail, _ := read["detail"].(string)
				log.Append(typ, detail)
			}
			run.WriteString(line + "\n")
		}
		if done != 1 {
			t.Fatalf("%s: %d records of type %s, want 1", f.name, done, f.on)
		}
		out.WriteString(strings.ReplaceAll(run.String(), hash, log.TrajectoryHash()))
	}
	return []byte(out.String())
}
