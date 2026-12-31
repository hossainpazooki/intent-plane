package verifier

// §9.1 conformance: this lane is held to the frozen feed fixtures and their
// expected reports byte-for-byte. If the fixture directory is absent these
// tests SKIP VISIBLY — a skipped fixture test is never a green one (the hard
// witness against fixture deletion is core/internal/gate's generator test,
// which FAILS on absence). The tampered fixture is the standing mutant: one
// flipped detail byte must refute, forever, in both languages.

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func fixturePath(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join("..", "core", "contract", "feed", name)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("feed fixture %s absent (%v) - a skipped fixture test is never a green one", name, err)
	}
	return p
}

func runFixture(t *testing.T, events, report string, want Verdict) {
	t.Helper()
	raw, err := os.ReadFile(fixturePath(t, events))
	if err != nil {
		t.Fatalf("reading %s: %v", events, err)
	}
	expected, err := os.ReadFile(fixturePath(t, report))
	if err != nil {
		t.Fatalf("reading %s: %v", report, err)
	}
	rep := Verify(raw)
	if rep.Overall != want {
		t.Fatalf("%s: overall = %s, want %s", events, rep.Overall, want)
	}
	if got := Render(rep); got != string(expected) {
		t.Fatalf("%s: report does not match frozen %s\ngot:\n%s\nwant:\n%s", events, report, got, expected)
	}
}

func TestFixtureGoodVerifies(t *testing.T) {
	runFixture(t, "events-good.jsonl", "report-good.txt", Verified)
}

func TestFixtureTamperedRefutes(t *testing.T) {
	runFixture(t, "events-tampered.jsonl", "report-tampered.txt", Refuted)
}

// The good feed as the gate wrote it before grants were bound (§2.3): it stays
// as it is, and verifies.
func TestFixtureFromBeforeBindingVerifies(t *testing.T) {
	runFixture(t, "events-before-binding.jsonl", "report-before-binding.txt", Verified)
}

// One grant for each fault of a binding, every hash recomputing.
func TestFixtureBindingFaultsRefute(t *testing.T) {
	runFixture(t, "events-binding-faults.jsonl", "report-binding-faults.txt", Refuted)
}

// Text that two languages' decoders could read differently.
func TestFixtureOddTextIsReadAlike(t *testing.T) {
	runFixture(t, "events-odd-text.jsonl", "report-odd-text.txt", Refuted)
}

// One run for each way to give a member's name a second reading, and beside them
// names that stay without a finding.
func TestFixtureMemberNamesRefute(t *testing.T) {
	runFixture(t, "events-member-names.jsonl", "report-member-names.txt", Refuted)
}

// --- unit checks over synthetic feeds ---------------------------------------

// Only a line that broke off is passed over at the end of a file.
func TestMemberNameOnALastLineWithoutItsEnd(t *testing.T) {
	rep := Verify([]byte(`{"seq":1,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":"i","TYPE":"ACHIEVED"}`))
	if len(rep.Feed) == 0 || rep.Feed[0] != (Finding{"feed", Refuted, "member-name:1"}) {
		t.Fatalf("feed findings = %+v, want member-name:1 first", rep.Feed)
	}
}

func TestBadRecordOnALastLineWithoutItsEnd(t *testing.T) {
	for _, line := range []string{
		`{"seq":1,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":7}`,
		// A whole number has one form.
		`{"seq":1.0,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":"i"}`,
		`{"seq":1e0,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":"i"}`,
	} {
		rep := Verify([]byte(line))
		if len(rep.Feed) == 0 || rep.Feed[0] != (Finding{"feed", Refuted, "bad-record:1"}) {
			t.Errorf("%s: feed findings = %+v, want bad-record:1 first", line, rep.Feed)
		}
	}
}

// The gate has the same rows, and gives out nothing from a line that is too deep.
func TestALineIsReadToAHundredLevels(t *testing.T) {
	for name, c := range map[string]struct{ open, end, inside string }{
		"lists":                {`[`, `]`, `1`},
		"objects":              {`{"a":`, `}`, `1`},
		"brackets in a text":   {`[`, `]`, `"[[{{"`},
		"behind escaped marks": {`[`, `]`, `"\\\"[[","\\\\",1`},
	} {
		for levels, tooDeep := range map[int]bool{100: false, 101: true} {
			for _, end := range []string{"\n", ""} {
				rep := Verify([]byte(`{"seq":1,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":"i","less":[[],{"a":[]}],"more":` +
					strings.Repeat(c.open, levels-1) + c.inside + strings.Repeat(c.end, levels-1) + `}` + end))
				if (len(rep.Feed) != 0) != tooDeep || tooDeep && rep.Feed[0] != (Finding{"feed", Unverifiable, "unparseable-line:1"}) {
					t.Errorf("%s, %d levels, its end %q: feed findings = %+v", name, levels, end, rep.Feed)
				}
			}
		}
	}
}

func TestBracketsInATextAreNoNesting(t *testing.T) {
	record := func(rest string) []byte {
		return []byte(`{"seq":1,"intent_seq":0,"intent_id":"i","type":"DECLARED","detail":` + rest + "}\n")
	}
	if rep := Verify(record(`"\\\"` + strings.Repeat("[", 200) + `"`)); len(rep.Feed) != 0 {
		t.Errorf("brackets in a text: %+v", rep.Feed)
	}
	behind := record(`"\\","more":` + strings.Repeat("[", 200) + strings.Repeat("]", 200))
	if rep := Verify(behind); len(rep.Feed) == 0 || rep.Feed[0].Reason != "unparseable-line:1" {
		t.Errorf("brackets behind a text: %+v", rep.Feed)
	}
}

func TestEmptyFeedUnverifiable(t *testing.T) {
	rep := Verify(nil)
	if rep.Overall != Unverifiable {
		t.Fatalf("empty feed: overall = %s, want UNVERIFIABLE (verify([]) is never a pass)", rep.Overall)
	}
	if len(rep.Feed) != 1 || rep.Feed[0].Reason != "empty" {
		t.Fatalf("empty feed findings = %+v, want the single 'empty' finding", rep.Feed)
	}
}

func TestTornTrailingLineTolerated(t *testing.T) {
	raw, err := os.ReadFile(fixturePath(t, "events-good.jsonl"))
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	// Append a torn write: a partial record with NO trailing newline. The
	// store tolerates it on recovery (§2.3); the verifier must reproduce
	// exactly that tolerance.
	torn := append(append([]byte{}, raw...), []byte(`{"seq":99,"intent_`)...)
	rep := Verify(torn)
	if rep.Overall != Verified {
		t.Fatalf("torn trailing line: overall = %s, want VERIFIED\n%s", rep.Overall, Render(rep))
	}
}

func TestUnparseableMidFileUnverifiable(t *testing.T) {
	raw, err := os.ReadFile(fixturePath(t, "events-good.jsonl"))
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	// The same partial record TERMINATED by a newline is no longer a torn
	// tail: bytes exist that cannot be re-derived, so the feed abstains.
	mid := append(append([]byte{}, raw...), []byte("{\"seq\":99,\"intent_\n")...)
	rep := Verify(mid)
	if rep.Overall != Unverifiable {
		t.Fatalf("unparseable mid-file line: overall = %s, want UNVERIFIABLE", rep.Overall)
	}
	found := false
	for _, f := range rep.Feed {
		if strings.HasPrefix(f.Reason, "unparseable-line:") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no unparseable-line finding: %+v", rep.Feed)
	}
}

func TestSeqGapRefutes(t *testing.T) {
	raw := []byte(`{"seq":1,"intent_seq":0,"intent_id":"aa","type":"DECLARED","detail":"aa"}
{"seq":3,"intent_seq":1,"intent_id":"aa","type":"UNEVALUABLE","detail":"absent-key","trajectory_hash":"x"}
`)
	rep := Verify(raw)
	if rep.Overall != Refuted {
		t.Fatalf("seq gap: overall = %s, want REFUTED", rep.Overall)
	}
	if len(rep.Feed) == 0 || rep.Feed[0].Reason != "seq-gap:3:2" {
		t.Fatalf("feed findings = %+v, want seq-gap:3:2 first", rep.Feed)
	}
}

func TestHashOnNonTerminalRefutes(t *testing.T) {
	raw := []byte(`{"seq":1,"intent_seq":0,"intent_id":"aa","type":"DECLARED","detail":"aa","trajectory_hash":"deadbeef"}
{"seq":2,"intent_seq":1,"intent_id":"aa","type":"UNEVALUABLE","detail":"absent-key","trajectory_hash":"deadbeef"}
`)
	rep := Verify(raw)
	if len(rep.Intents) != 1 || rep.Intents[0].Reason != "hash-on-nonterminal:0" {
		t.Fatalf("intents = %+v, want hash-on-nonterminal:0", rep.Intents)
	}
}

func TestNoTerminalHashAbstains(t *testing.T) {
	// A pre-amendment (or mid-flight) intent: no committed hash anywhere.
	// UNVERIFIABLE, never VERIFIED — abstention is the verifier's twin of
	// invariant 2's non-vacuity.
	raw := []byte(`{"seq":1,"intent_seq":0,"intent_id":"aa","type":"DECLARED","detail":"aa"}
{"seq":2,"intent_seq":1,"intent_id":"aa","type":"UNEVALUABLE","detail":"absent-key"}
`)
	rep := Verify(raw)
	if len(rep.Intents) != 1 || rep.Intents[0].Verdict != Unverifiable || rep.Intents[0].Reason != "no-terminal-hash" {
		t.Fatalf("intents = %+v, want UNVERIFIABLE no-terminal-hash", rep.Intents)
	}
}

// An intent that holds an approval and no hash at its end is no torn one: no gate writes it so.
// The Python twin has the same rows.
func TestAnApprovalWithoutAHashRefutes(t *testing.T) {
	const declared = `"type":"DECLARED","detail":"aa"`
	const approval = `"type":"ACHIEVED","idempotency_key":"k","intent_spec_hash":"h"`
	for name, tc := range map[string]struct {
		rest []string // the members of each record after DECLARED
		want Finding
	}{
		"as the last record":         {[]string{`"type":"SCORED"`, approval}, Finding{"aa", Refuted, "achieved-without-hash"}},
		"alone after DECLARED":       {[]string{approval}, Finding{"aa", Refuted, "achieved-without-hash"}},
		"in the middle":              {[]string{approval, `"type":"SCORED"`, `"type":"FAILED","detail":"d"`}, Finding{"aa", Refuted, "achieved-without-hash"}},
		"in escaped letters":         {[]string{strings.Replace(approval, "ACHIEVED", `\u0041CHIEVE\u0044`, 1)}, Finding{"aa", Refuted, "achieved-without-hash"}},
		"two of them":                {[]string{approval, approval}, Finding{"aa", Refuted, "achieved-without-hash"}},
		"without its key":            {[]string{`"type":"ACHIEVED"`}, Finding{"aa", Refuted, "achieved-without-hash"}},
		"with a hash that is empty":  {[]string{approval + `,"trajectory_hash":""`}, Finding{"aa", Refuted, "achieved-without-hash"}},
		"its hash on another record": {[]string{`"type":"SCORED","trajectory_hash":"x"`, approval}, Finding{"aa", Refuted, "hash-on-nonterminal:1"}},
		"beside an unknown type":     {[]string{`"type":"OTHER"`, approval}, Finding{"aa", Unverifiable, "unknown-event-type:OTHER"}},
		"none, torn":                 {[]string{`"type":"SCORED"`, `"type":"BOUND","detail":"k"`}, Finding{"aa", Unverifiable, "no-terminal-hash"}},
		"none, but a detail says so": {[]string{`"type":"SCORED","detail":"ACHIEVED"`}, Finding{"aa", Unverifiable, "no-terminal-hash"}},
		"a shadow run":               {[]string{`"type":"SHADOW_RECORDED","idempotency_key":"k","intent_spec_hash":"h"`}, Finding{"aa", Unverifiable, "no-terminal-hash"}},
	} {
		t.Run(name, func(t *testing.T) {
			var feed strings.Builder
			for i, rest := range append([]string{declared}, tc.rest...) {
				fmt.Fprintf(&feed, "{\"seq\":%d,\"intent_seq\":%d,\"intent_id\":\"aa\",%s}\n", i+1, i, rest)
			}
			if rep := Verify([]byte(feed.String())); len(rep.Intents) != 1 || rep.Intents[0] != tc.want || rep.Overall != tc.want.Verdict {
				t.Errorf("%s, intents %+v; want %+v", rep.Overall, rep.Intents, tc.want)
			}
		})
	}
	// The approval of one intent says nothing of another.
	rep := Verify([]byte(`{"seq":1,"intent_seq":0,"intent_id":"aa","type":"DECLARED","detail":"aa"}
{"seq":2,"intent_seq":0,"intent_id":"bb","type":"DECLARED","detail":"bb"}
{"seq":3,"intent_seq":1,"intent_id":"bb",` + approval + "}\n"))
	if len(rep.Intents) != 2 || rep.Intents[0] != (Finding{"aa", Unverifiable, "no-terminal-hash"}) || rep.Intents[1] != (Finding{"bb", Refuted, "achieved-without-hash"}) {
		t.Errorf("intents %+v; want aa without an end and bb refuted", rep.Intents)
	}
}

func TestDuplicateAchievedKeyRefutes(t *testing.T) {
	raw, err := os.ReadFile(fixturePath(t, "events-good.jsonl"))
	if err != nil {
		t.Fatalf("reading fixture: %v", err)
	}
	// Replay the whole good fixture twice with the second copy's seqs
	// continuing the first — every intent's records duplicate (intent-seq
	// dups) and the ACHIEVED key repeats feed-wide.
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	var doubled []string
	doubled = append(doubled, lines...)
	for i, l := range lines {
		doubled = append(doubled, strings.Replace(l,
			`{"seq":`+strconv.Itoa(i+1)+`,`,
			`{"seq":`+strconv.Itoa(len(lines)+i+1)+`,`, 1))
	}
	rep := Verify([]byte(strings.Join(doubled, "\n") + "\n"))
	if rep.Overall != Refuted {
		t.Fatalf("doubled feed: overall = %s, want REFUTED", rep.Overall)
	}
	foundKey := false
	for _, f := range rep.Feed {
		if strings.HasPrefix(f.Reason, "duplicate-achieved-key:") {
			foundKey = true
		}
	}
	if !foundKey {
		t.Fatalf("no duplicate-achieved-key finding in %+v", rep.Feed)
	}
}
