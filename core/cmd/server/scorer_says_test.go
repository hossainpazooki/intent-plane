package main

// Who scored, and what the scorer says of the action's bytes, over the server
// (CONTRACT.md §2.3, §2.4; §5.4 claim 24).

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/core/internal/durable"
	"github.com/hossainpazooki/intent-plane/plane"
)

// threeCriteria is a policy with a stable, a volatile and a stable criterion.
func (ts *testServer) threeCriteria(posture plane.Posture) string {
	return ts.attest(plane.SpecPayload{Posture: posture, Criteria: []plane.CriterionSpec{
		{Name: "alpha", Threshold: 1, Volatility: "stable"}, {Name: "beta", Threshold: 1, Volatility: "volatile"}, {Name: "gamma", Threshold: 1, Volatility: "stable"}}})
}

// scoresOf gives the records of one intent's scores and checks that each of
// them, and no other record, has the label.
func scoresOf(t *testing.T, ts *testServer, seed, label string) []durable.Record {
	t.Helper()
	var scores []durable.Record
	for _, r := range ts.feed.ByIntent(intentID(seed)) {
		want := ""
		if r.Type == "SCORED" || r.Type == "RECHECK" {
			want = label
			scores = append(scores, r)
		}
		if r.ScorerID != want {
			t.Errorf("%s: %s %s has scorer_id %q, want %q", seed, r.Type, r.Detail, r.ScorerID, want)
		}
	}
	return scores
}

func declared(seed, spec, forced string) string {
	return fmt.Sprintf(`{"episode_seed":%q,"idempotency_key":%q,"intent_spec_hash":%q,"spec":{"idempotency_scope":"s"}%s}`, seed, "key-"+seed, spec, forced)
}

// One server, to which some declarations bring their scores and others do not.
func TestForcedAndLiveOverTheServer(t *testing.T) {
	t.Setenv("INTENT_SCORER_URL", sayingScorer(t, map[string]string{"alpha declaration": `"yes"`, "beta declaration": `"yes"`, "beta dispatch": `"no"`}))
	ts := boot(t, t.TempDir())
	enforced, shadow := ts.threeCriteria(plane.PostureEnforce), ts.threeCriteria(plane.PostureShadow)

	for _, c := range []struct{ seed, spec, forced, terminal, label, words string }{
		{"live", enforced, "", "ACHIEVED", "live", `[["alpha","yes",""],["beta","yes","no"],["gamma","unsaid",""]]}`},
		// Whatever the declaration leaves out passes, and no scorer is asked for it.
		{"all forced", enforced, `,"force_scores":{"alpha":{"declaration":"PASS","dispatch":"PASS"},"beta":{"declaration":"PASS","dispatch":"PASS"},"gamma":{"declaration":"PASS","dispatch":""}}`,
			"ACHIEVED", "forced", `[["alpha","forced",""],["beta","forced","forced"],["gamma","forced",""]]}`},
		{"one forced", enforced, `,"force_scores":{"beta":{"declaration":"PASS"}}`, "ACHIEVED", "forced", `[["alpha","forced",""],["beta","forced","forced"],["gamma","forced",""]]}`},
		{"none named", enforced, `,"force_scores":{}`, "ACHIEVED", "forced", `[["alpha","forced",""],["beta","forced","forced"],["gamma","forced",""]]}`},
		{"live again", enforced, "", "ACHIEVED", "live", `[["alpha","yes",""],["beta","yes","no"],["gamma","unsaid",""]]}`},
		{"a forced refusal", enforced, `,"force_scores":{"gamma":{"declaration":"FAIL"}}`, "FAILED", "forced", ""},
		{"a forced silence", enforced, `,"force_scores":{"alpha":{"declaration":"UNEVALUABLE"}}`, "FAILED", "forced", ""},
		{"a forced change at the edge", enforced, `,"force_scores":{"beta":{"dispatch":"FAIL"}}`, "FAILED_AT_DISPATCH", "forced", ""},
		{"a forced shadow run", shadow, `,"force_scores":{}`, "SHADOW_RECORDED", "forced", ""},
		{"a live shadow run", shadow, "", "SHADOW_RECORDED", "live", ""},
	} {
		if resp := ts.postIntent(declared(c.seed, c.spec, c.forced)); resp.Terminal != c.terminal {
			t.Errorf("%s: %s %s, want %s", c.seed, resp.Terminal, resp.Reason, c.terminal)
			continue
		}
		if len(scoresOf(t, ts, c.seed, c.label)) == 0 {
			t.Errorf("%s: no score in the feed", c.seed)
		}
		if c.words != "" {
			if got := boundDetail(t, ts, c.seed); !strings.HasSuffix(got, `,"scorer_says_given":`+c.words) {
				t.Errorf("%s: BOUND is\n%s\nwant it to end in\n%s", c.seed, got, c.words)
			}
		}
	}
}

// A live scorer's own word that is not yes and not no makes its answer
// UNEVALUABLE, and neither the word nor any other text of it reaches the feed.
// A scorer that sends forced was asked all the same.
func TestNoOtherTextOfTheScorersReachesTheFeed(t *testing.T) {
	for _, value := range []string{`"forced"`, `"unsaid"`, `"a-text-of-its-own"`, `""`, "7", "true", `["yes"]`} {
		for phase, want := range map[string][2]string{
			"declaration": {"FAILED", "unevaluable:beta"}, "dispatch": {"FAILED_AT_DISPATCH", "volatile-recheck:beta"},
		} {
			dir := t.TempDir()
			t.Setenv("INTENT_SCORER_URL", sayingScorer(t, map[string]string{"alpha declaration": `"yes"`, "beta " + phase: value}))
			ts := boot(t, dir)
			resp := ts.postIntent(declared("seed", ts.threeCriteria(plane.PostureEnforce), ""))
			if resp.Terminal != want[0] || resp.Reason != want[1] {
				t.Errorf("%s at %s: %s %s, want %s %s", value, phase, resp.Terminal, resp.Reason, want[0], want[1])
			}
			scores := scoresOf(t, ts, "seed", "live")
			if last := scores[len(scores)-1]; last.Detail != "beta:UNEVALUABLE" {
				t.Errorf("%s at %s: the last score is %s", value, phase, last.Detail)
			}
			ts.close()
			raw, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range []string{"forced", "unsaid", "a-text-of-its-own", "a test", "given"} {
				if strings.Contains(string(raw), text) {
					t.Errorf("%s at %s: %q stands in the feed:\n%s", value, phase, text, raw)
				}
			}
		}
	}
}

// The record of a policy with many criteria is one long line. A gate that starts
// again on the feed has to read it, and so has whoever reads BOUND.
func TestAGrantOfManyCriteriaIsReadAgain(t *testing.T) {
	var criteria []plane.CriterionSpec
	var want [][3]string
	said := map[string]string{}
	for n := range 500 {
		name := fmt.Sprintf("the criterion with the number %d, é", n)
		criteria = append(criteria, plane.CriterionSpec{Name: name, Threshold: 1, Volatility: []string{"stable", "volatile"}[n%2]})
		said[name+" declaration"], said[name+" dispatch"] = `"yes"`, `"no"`
		want = append(want, [3]string{name, "yes", []string{"", "no"}[n%2]})
	}
	t.Setenv("INTENT_SCORER_URL", sayingScorer(t, said))
	dir := t.TempDir()
	ts := boot(t, dir)
	if resp := ts.postIntent(declared("many", ts.attest(plane.SpecPayload{Criteria: criteria}), "")); resp.Terminal != "ACHIEVED" {
		t.Fatalf("%s %s", resp.Terminal, resp.Reason)
	}
	before := ts.getEvents("").Events
	ts.close()

	again := boot(t, dir)
	if odd := again.feed.NotReadInFull(); len(odd) != 0 {
		t.Errorf("not read in full: %q", odd)
	}
	if after := again.getEvents("").Events; !reflect.DeepEqual(after, before) {
		t.Errorf("%d records after the restart, %d before, or other ones", len(after), len(before))
	}
	b, err := plane.ParseBinding(boundDetail(t, again, "many"))
	if err != nil || !reflect.DeepEqual(b.ScorerSaysGiven, want) {
		t.Errorf("BOUND reads as %d entries, %v", len(b.ScorerSaysGiven), err)
	}
}
