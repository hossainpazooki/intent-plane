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
// Three feeds are not made here and stay as they are: events-before-binding.jsonl
// and events-binding-version-1.jsonl, from earlier gates, and events-odd-text.jsonl.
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
	"github.com/hossainpazooki/intent-plane/plane"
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
	g := New(fs, feed, idempotency.NewStore())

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
	matchFixture(t, "events-scorer-says.jsonl", saysFeed(t, saysGrants))
	matchFixture(t, "events-scorer-says-faults.jsonl", saysFeed(t, saysFaults))
}

// The three feeds that are not made here have to be there too: the verifiers' tests
// skip one that is missing.
func TestFeedFixturesNotMadeHereAreThere(t *testing.T) {
	for _, name := range []string{"before-binding", "binding-version-1", "odd-text"} {
		if _, err := os.Stat(filepath.Join("..", "..", "contract", "feed", "events-"+name+".jsonl")); err != nil {
			t.Error(err)
		}
	}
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
// leave the form of §2.3, each done to a real grant of its own, with BOUND in
// version 1. The reports' lines stand in this order. What version 2 adds is in
// saysFaults.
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
	{"another binding version", inBound(`"binding_version":1`, `"binding_version":3`)},
	{"another version with a leading zero", inBound(`"binding_version":1`, `"binding_version":03`)},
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

// asVersion1 writes a grant's BOUND as gates did before version 2.
func asVersion1(recs []durable.Record) []durable.Record {
	bound := &recs[len(recs)-2].Detail
	b, err := plane.ParseBinding(*bound)
	if err != nil {
		panic(err)
	}
	b.Version = 1
	*bound = b.Text()
	return recs
}

// faultyFeed lets the gate make one grant for each fault and does the fault.
func faultyFeed(t *testing.T) []byte {
	t.Helper()
	var out changedFeed
	for _, f := range bindingFaults {
		i := unitIntent("fixture-fault: " + f.name)
		i.IdempotencyKey = intent.IdempotencyKey(f.name + ":" + i.ActionDigest)
		i.Resolution.KeyID, i.Resolution.OwnerKeyID, i.RuleArtifactHash = "Zoë \U0001F511", "owner ë", "a \"rule\\ é"
		out.add(t, f.do(asVersion1(recordsOf(t, newScorer(), i))))
	}
	return out.Bytes()
}

// recordsOf is what a gate of its own writes for i.
func recordsOf(t *testing.T, s scoring.Scorer, i intent.Intent) []durable.Record {
	t.Helper()
	feed := openFeed(t)
	mustAuthorize(t, New(s, feed, idempotency.NewStore()), i)
	return feed.ByIntent(i.ID())
}

// changedFeed is a feed of runs that were changed. It numbers and hashes their
// records again: what is left to find is the change.
type changedFeed struct {
	bytes.Buffer
	seq int
}

func (f *changedFeed) add(t *testing.T, recs []durable.Record) {
	t.Helper()
	log := audit.NewEventLog()
	for n := range recs {
		f.seq++
		recs[n].GlobalSeq, recs[n].IntentSeq, recs[n].TrajectoryHash = f.seq, n, ""
		log.Append(recs[n].Type, recs[n].Detail)
		if n == len(recs)-1 {
			recs[n].TrajectoryHash = log.TrajectoryHash()
		}
		line, err := json.Marshal(recs[n])
		if err != nil {
			t.Fatal(err)
		}
		f.Write(append(line, '\n'))
	}
}

// saysGrant is one grant by what the scorer said of the action's bytes. entries
// are those of its BOUND: they make its policy too, and a criterion with a second
// word is volatile.
type saysGrant struct {
	name    string
	entries [][3]string
	do      func(recs []durable.Record) []durable.Record
}

var (
	partGiven = [][3]string{{"alpha", "yes", ""}, {"beta", "yes", "yes"}, {"gamma", "no", "no"}}
	allForced = [][3]string{{"alpha", "forced", ""}, {"beta", "forced", "forced"}, {"gamma", "forced", "forced"}}
)

// saysGrants are grants of both versions, with each word that a report has for
// what the scorer said.
var saysGrants = []saysGrant{
	{"version 1", partGiven, asVersion1},
	{"each yes", [][3]string{{"alpha", "yes", ""}, {"beta", "yes", "yes"}, {"gamma", "yes", "yes"}}, asItIs},
	{"no beside yes", partGiven, asItIs},
	{"unsaid beside yes", [][3]string{{"alpha", "unsaid", ""}, {"beta", "yes", "yes"}}, asItIs},
	{"yes, then no at dispatch", [][3]string{{"alpha", "yes", "no"}}, asItIs},
	{"each no", [][3]string{{"alpha", "no", ""}, {"beta", "no", "no"}}, asItIs},
	{"unsaid beside no", [][3]string{{"alpha", "no", ""}, {"beta", "unsaid", "unsaid"}}, asItIs},
	{"each unsaid", [][3]string{{"alpha", "unsaid", ""}, {"beta", "unsaid", "unsaid"}}, asItIs},
	{"forced", allForced, asItIs},
	{"version 1, forced", allForced, asVersion1},
	{"no digest, each yes", [][3]string{{"alpha", "yes", ""}}, withoutDigest},
	{"no digest, each no", [][3]string{{"alpha", "no", ""}, {"beta", "no", "no"}}, withoutDigest},
	{"names outside ASCII, or with the marks of an entry", [][3]string{{"Zoë \U0001F511", "yes", "yes"}, {`a","no",""],["b\`, "yes", ""}}, asItIs},
}

func asItIs(recs []durable.Record) []durable.Record { return recs }

func withoutDigest(recs []durable.Record) []durable.Record {
	return inBound(strings.Repeat("ab", 32), "")(recs)
}

// saysFaults are the ways the two members that version 2 adds, and scorer_id,
// can leave the form of §2.3 or disagree with the grant's records. The reports'
// lines stand in this order. The first ones, "none", are to stay without a finding.
var saysFaults = []saysGrant{
	{"none: version 2", partGiven, asItIs},
	{"none: version 1 with a scorer_id changed", partGiven, func(recs []durable.Record) []durable.Record {
		return label("forced", 0)(asVersion1(recs))
	}},

	{"an empty trust_root", partGiven, inBound(saysRoot, "")},
	{"a short trust_root", partGiven, inBound(saysRoot, "e5e5")},
	{"a trust_root of 65 digits", partGiven, inBound(saysRoot, saysRoot+"e")},
	{"a trust_root in upper case", partGiven, inBound(saysRoot, strings.ToUpper(saysRoot))},
	{"a trust_root with a letter that is no digit", partGiven, inBound(saysRoot, strings.Repeat("g5", 32))},
	{"null for trust_root", partGiven, inBound(`"`+saysRoot+`"`, `null`)},
	{"trust_root left out", partGiven, inBound(rootMember, "")},
	{"trust_root twice", partGiven, inBound(rootMember, rootMember+rootMember)},
	{"trust_root in other letters", partGiven, inBound(`"trust_root"`, `"Trust_Root"`)},
	{"the two members change places", partGiven, inBound(rootMember+saysMember, saysMember+rootMember)},
	{"both in version 1", partGiven, inBound(`"binding_version":2`, `"binding_version":1`)},
	{"none of them in version 2", partGiven, inBound(rootMember+saysMember, "")},
	{"both in a later version", partGiven, inBound(`"binding_version":2`, `"binding_version":3`)},
	{"version 2 with a leading zero", partGiven, inBound(`"binding_version":2`, `"binding_version":02`)},

	{"scorer_says_given left out", partGiven, inBound(saysMember, "")},
	{"null for scorer_says_given", partGiven, inBound(partGivenText, `null`)},
	{"no entry", partGiven, inBound(partGivenText, `[]`)},
	{"a member behind the entries", partGiven, inBound(`]]}`, `]],"more":""}`)},
	{"an entry with two texts", partGiven, inBound(`["alpha","yes",""]`, `["alpha","yes"]`)},
	{"an entry with four texts", partGiven, inBound(`["alpha","yes",""]`, `["alpha","yes","",""]`)},
	{"null for an entry", partGiven, inBound(`["alpha","yes",""]`, `null`)},
	{"null for a second word", partGiven, inBound(`["alpha","yes",""]`, `["alpha","yes",null]`)},
	{"a space between two entries", partGiven, inBound(`],["beta"`, `], ["beta"`)},
	{"an empty name", [][3]string{{"", "yes", ""}}, asItIs},
	{"a name with a colon", [][3]string{{"al:pha", "yes", ""}}, asItIs},
	{"a name twice", [][3]string{{"alpha", "yes", ""}, {"alpha", "yes", ""}}, asItIs},
	{"a printable character of a name escaped", partGiven, inBound(`"alpha"`, `"\u0061lpha"`)},
	{"an empty first word", [][3]string{{"alpha", "", ""}}, asItIs},
	{"a first word that is none", [][3]string{{"alpha", "maybe", ""}}, asItIs},
	{"a second word that is none", [][3]string{{"alpha", "yes", "maybe"}}, asItIs},
	{"a word in other letters", [][3]string{{"alpha", "Yes", ""}}, asItIs},
	{"forced beside another word", [][3]string{{"alpha", "forced", ""}, {"beta", "yes", "yes"}}, asItIs},
	{"forced, then another word at dispatch", [][3]string{{"alpha", "forced", "unsaid"}}, asItIs},

	{"a name changed", partGiven, inBound(`"alpha"`, `"other"`)},
	{"a name in another letter case", partGiven, inBound(`"alpha"`, `"Alpha"`)},
	{"a name left out", partGiven, inBound(`["alpha","yes",""],`, "")},
	{"a name added", partGiven, inBound(`["beta"`, `["other","yes",""],["beta"`)},
	{"a name moved", partGiven, inBound(`["alpha","yes",""],["beta","yes","yes"]`, `["beta","yes","yes"],["alpha","yes",""]`)},
	{"a second word where none belongs", partGiven, inBound(`["alpha","yes",""]`, `["alpha","yes","yes"]`)},
	{"a second word left out", partGiven, inBound(`["gamma","no","no"]`, `["gamma","no",""]`)},
	{"a SCORED record left out", partGiven, func(recs []durable.Record) []durable.Record {
		return slices.Delete(recs, firstScore, firstScore+1)
	}},
	{"a RECHECK record twice", partGiven, func(recs []durable.Record) []durable.Record {
		return slices.Insert(recs, lastScore, recs[lastScore])
	}},
	{"two RECHECK records change places", partGiven, func(recs []durable.Record) []durable.Record {
		recs[lastScore-1], recs[lastScore] = recs[lastScore], recs[lastScore-1]
		return recs
	}},
	{"a criterion that did not pass", partGiven, func(recs []durable.Record) []durable.Record {
		recs[firstScore].Detail = "alpha:FAIL"
		return recs
	}},

	{"the first scorer_id from live to forced", partGiven, label("forced", 0)},
	{"the last scorer_id from live to forced", partGiven, label("forced", 4)},
	{"each scorer_id from live to forced", partGiven, label("forced", 0, 1, 2, 3, 4)},
	{"the first scorer_id from forced to live", allForced, label("live", 0)},
	{"the last scorer_id from forced to live", allForced, label("live", 4)},
	{"each scorer_id from forced to live", allForced, label("live", 0, 1, 2, 3, 4)},
	{"a scorer_id that is a third text", partGiven, label("other", 2)},
	{"a scorer_id that is a third text, on a forced grant", allForced, label("other", 2)},
	{"a scorer_id in other letters", partGiven, label("Live", 2)},
	{"a scorer_id left out", partGiven, label("", 2)},
	{"a scorer_id left out, on a forced grant", allForced, label("", 2)},
	{"an empty scorer_id", partGiven, label("@empty@", 2)},
	{"a scorer_id that is a number", partGiven, label("@number@", 2)},
	{"null for a scorer_id", partGiven, label("@null@", 2)},

	// The report has the first of two faults.
	{"another action's digest and a name changed", partGiven, func(recs []durable.Record) []durable.Record {
		return inBound(`"alpha"`, `"other"`)(inBound(strings.Repeat("ab", 32), strings.Repeat("cd", 32))(recs))
	}},
	{"a name and a scorer_id changed", partGiven, func(recs []durable.Record) []durable.Record {
		return inBound(`"alpha"`, `"other"`)(label("forced", 0)(recs))
	}},
}

// Where a grant of partGiven or allForced has its scores: three SCORED records and
// behind them two of RECHECK.
const firstScore, lastScore = 4, 8

// The two members as BOUND has them for partGiven. The digest has letters, for the
// fault that changes their case.
const partGivenText = `[["alpha","yes",""],["beta","yes","yes"],["gamma","no","no"]]`

var (
	saysRoot   = strings.Repeat("e5", 32)
	rootMember = `,"trust_root":"` + saysRoot + `"`
	saysMember = `,"scorer_says_given":` + partGivenText
)

// label changes the scorer_id of these scores, counted from 0; "" leaves it out.
func label(scorerID string, scores ...int) func([]durable.Record) []durable.Record {
	return func(recs []durable.Record) []durable.Record {
		for _, n := range scores {
			recs[firstScore+n].ScorerID = scorerID
		}
		return recs
	}
}

// saysFeed lets the gate make each grant and does what its row says to it.
func saysFeed(t *testing.T, grants []saysGrant) []byte {
	t.Helper()
	var out changedFeed
	for _, g := range grants {
		i := unitIntent("fixture-says: " + g.name)
		i.IdempotencyKey = intent.IdempotencyKey(g.name + ":" + i.ActionDigest)
		i.Resolution.TrustRoot = saysRoot
		i.Spec.Criteria = nil
		words := map[string][2]scoring.Given{}
		for _, e := range g.entries {
			asked := intent.Stable
			if e[2] != "" {
				asked = intent.Volatile
			}
			i.Spec.Criteria = append(i.Spec.Criteria, crit(e[0], asked))
			words[e[0]] = [2]scoring.Given{scoring.Given(e[1]), scoring.Given(e[2])}
		}
		out.add(t, g.do(recordsOf(t, says(words), i)))
	}
	// A durable.Record leaves an empty scorer_id out and holds nothing but a text.
	return []byte(strings.NewReplacer(`"@empty@"`, `""`, `"@number@"`, `7`, `"@null@"`, `null`).Replace(out.String()))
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
		mustAuthorize(t, New(newScorer(), feed, idempotency.NewStore()), i)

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
