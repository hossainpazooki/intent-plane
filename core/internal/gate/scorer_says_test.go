package gate

// What the scorer says of the action's bytes, from its answer to the grant
// (CONTRACT.md §2.3, §4.2 steps 3 and 4; §5.4 claims 10 and 24; §6).

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/core/internal/durable"
	"github.com/hossainpazooki/intent-plane/core/internal/idempotency"
	"github.com/hossainpazooki/intent-plane/core/internal/intent"
	"github.com/hossainpazooki/intent-plane/core/internal/scoring"
)

// says makes a scorer that passes everything and gives the words, a criterion's
// at declaration and then at dispatch.
func says(words map[string][2]scoring.Given) *scoring.FakeScorer {
	s := newScorer()
	s.Says = map[scoring.ScoreKey]scoring.Given{}
	for name, w := range words {
		s.Says[scoring.ScoreKey{Criterion: name, Phase: intent.Declaration}] = w[0]
		s.Says[scoring.ScoreKey{Criterion: name, Phase: intent.Dispatch}] = w[1]
	}
	return s
}

// entriesOf is the text of scorer_says_given on the intent's one BOUND record,
// up to the end of the detail.
func entriesOf(t *testing.T, feed *durable.Store, i intent.Intent) string {
	t.Helper()
	bound := boundOf(feed.ByIntent(i.ID()))
	if len(bound) != 1 {
		t.Fatalf("%s has %d BOUND records, want 1", i.EpisodeSeed, len(bound))
	}
	_, entries, found := strings.Cut(bound[0].Detail, `,"scorer_says_given":`)
	if !found {
		t.Fatalf("no scorer_says_given in %s", bound[0].Detail)
	}
	return entries
}

// Each criterion has one entry, in the policy's order, with the word of each
// time that it was asked. A stable one is asked once and has no second word,
// whatever the scorer would have said.
func TestBoundHoldsEachWordInItsPlace(t *testing.T) {
	const yes, no, unsaid, forced = scoring.GivenYes, scoring.GivenNo, scoring.GivenUnsaid, scoring.GivenForced
	for name, c := range map[string]struct {
		words map[string][2]scoring.Given
		want  string
	}{
		"mixed": {map[string][2]scoring.Given{"zeta": {yes, forced}, "alpha": {no, yes}, "mid": {unsaid, no}, "beta": {no, yes}},
			`[["zeta","yes",""],["alpha","no","yes"],["mid","unsaid","no"],["beta","no",""]]}`},
		"the other way round": {map[string][2]scoring.Given{"zeta": {no, no}, "alpha": {yes, no}, "mid": {yes, unsaid}, "beta": {unsaid, yes}},
			`[["zeta","no",""],["alpha","yes","no"],["mid","yes","unsaid"],["beta","unsaid",""]]}`},
		"nothing said": {nil,
			`[["zeta","unsaid",""],["alpha","unsaid","unsaid"],["mid","unsaid","unsaid"],["beta","unsaid",""]]}`},
		"no scorer asked": {map[string][2]scoring.Given{"zeta": {forced, forced}, "alpha": {forced, forced}, "mid": {forced, forced}, "beta": {forced, forced}},
			`[["zeta","forced",""],["alpha","forced","forced"],["mid","forced","forced"],["beta","forced",""]]}`},
	} {
		t.Run(name, func(t *testing.T) {
			feed := openFeed(t)
			g := New(says(c.words), feed, idempotency.NewStore())
			i := mkIntent("seed", "key", "hash", crit("zeta", intent.Stable), crit("alpha", intent.Volatile), crit("mid", intent.Volatile), crit("beta", intent.Stable))
			r := mustAuthorize(t, g, i)
			if got := entriesOf(t, feed, i); got != c.want {
				t.Errorf("BOUND holds the words\n%s\nwant\n%s", got, c.want)
			}
			assertTerminalHash(t, feed, i.ID(), "ACHIEVED", r)
		})
	}
}

// One gate makes many grants: a word is of the grant whose score it came with.
func TestTheWordsOfOneGrantAreNotAnothers(t *testing.T) {
	feed := openFeed(t)
	g := New(says(map[string][2]scoring.Given{"alpha": {scoring.GivenYes, scoring.GivenNo}, "beta": {scoring.GivenNo, ""}}), feed, idempotency.NewStore())
	first := mkIntent("first", "k1", "h", crit("alpha", intent.Volatile))
	second := mkIntent("second", "k2", "h", crit("beta", intent.Stable))
	for _, i := range []intent.Intent{first, second} {
		mustAuthorize(t, g, i)
	}
	if got, want := entriesOf(t, feed, first), `[["alpha","yes","no"]]}`; got != want {
		t.Errorf("the first grant: %s, want %s", got, want)
	}
	if got, want := entriesOf(t, feed, second), `[["beta","no",""]]}`; got != want {
		t.Errorf("the second grant: %s, want %s", got, want)
	}
}

func TestBoundWritesEachCriterionsNameInOneForm(t *testing.T) {
	names := []struct{ name, want string }{
		{"rows, at most", "rows, at most"},
		{"two\nlines", `two\u000alines`},
		{"\x07\x7f", `\u0007\u007f`},
		{"\U0001F511 held", `\ud83d\udd11 held`},
		{"Zoë \u2028", `Zo\u00eb \u2028`},
		{`"],["yes","\`, `\"],[\"yes\",\"\\`},
		{"<a> & </a>", "<a> & </a>"},
	}
	var criteria []intent.Criterion
	var entries []string
	for _, n := range names {
		criteria = append(criteria, crit(n.name, intent.Stable))
		entries = append(entries, `["`+n.want+`","unsaid",""]`)
	}
	feed := openFeed(t)
	i := mkIntent("seed", "key", "hash", criteria...)
	mustAuthorize(t, New(newScorer(), feed, idempotency.NewStore()), i)
	if got, want := entriesOf(t, feed, i), "["+strings.Join(entries, ",")+"]}"; got != want {
		t.Errorf("the names are written as\n%s\nwant\n%s", got, want)
	}
}

// scorer_id on every SCORED and RECHECK record, and on no other, by the word
// that came with that one score: in a grant, a shadow run and each refusal.
func TestEachScoresLabelIsByItsWord(t *testing.T) {
	pass := func(string, intent.Phase) scoring.Score { return scoring.Pass }
	at := func(name string, phase intent.Phase, score scoring.Score) func(string, intent.Phase) scoring.Score {
		return func(n string, p intent.Phase) scoring.Score {
			if n == name && p == phase {
				return score
			}
			return scoring.Pass
		}
	}
	for name, c := range map[string]struct {
		score    func(string, intent.Phase) scoring.Score
		posture  intent.Posture
		terminal string
		scored   int
	}{
		"a grant":                     {pass, intent.PostureEnforce, "ACHIEVED", 5},
		"a shadow run":                {pass, intent.PostureShadow, "SHADOW_RECORDED", 5},
		"a refusal":                   {at("gamma", intent.Declaration, scoring.Fail), intent.PostureEnforce, "FAILED", 3},
		"one that cannot be answered": {at("beta", intent.Declaration, scoring.Unevaluable), intent.PostureEnforce, "FAILED", 2},
		"a refusal at the edge":       {at("gamma", intent.Dispatch, scoring.Fail), intent.PostureEnforce, "FAILED_AT_DISPATCH", 5},
		"no answer at the edge":       {at("beta", intent.Dispatch, scoring.Unevaluable), intent.PostureEnforce, "FAILED_AT_DISPATCH", 4},
	} {
		for word, label := range map[scoring.Given]string{
			scoring.GivenForced: "forced", scoring.GivenYes: "live", scoring.GivenNo: "live", scoring.GivenUnsaid: "live",
		} {
			feed := openFeed(t)
			s := scorerFunc(func(cr intent.Criterion, p intent.Phase) (scoring.Score, scoring.Given) {
				return c.score(cr.Name, p), word
			})
			i := mkIntent("seed", "key", "hash", crit("alpha", intent.Stable), crit("beta", intent.Volatile), crit("gamma", intent.Volatile))
			i.Spec.Posture = c.posture
			if r := mustAuthorize(t, New(s, feed, idempotency.NewStore()), i); string(r.Terminal) != c.terminal {
				t.Fatalf("%s: terminal %s, want %s", name, r.Terminal, c.terminal)
			}
			scored := 0
			for _, rec := range feed.ByIntent(i.ID()) {
				want := ""
				if rec.Type == "SCORED" || rec.Type == "RECHECK" {
					want = label
					scored++
				}
				if rec.ScorerID != want {
					t.Errorf("%s, the word %q: %s %s has scorer_id %q, want %q", name, word, rec.Type, rec.Detail, rec.ScorerID, want)
				}
			}
			if scored != c.scored {
				t.Errorf("%s: %d records of a score, want %d", name, scored, c.scored)
			}
		}
	}

	// The label is the score's own, and not the first one's or the last one's.
	feed := openFeed(t)
	i := mkIntent("seed", "key", "hash", crit("alpha", intent.Stable), crit("beta", intent.Volatile), crit("gamma", intent.Stable))
	mustAuthorize(t, New(says(map[string][2]scoring.Given{"alpha": {scoring.GivenYes, ""}, "beta": {scoring.GivenForced, scoring.GivenNo}, "gamma": {scoring.GivenNo, ""}}),
		feed, idempotency.NewStore()), i)
	var got []string
	for _, rec := range feed.ByIntent(i.ID()) {
		if rec.ScorerID != "" {
			got = append(got, rec.Type+" "+rec.Detail+" "+rec.ScorerID)
		}
	}
	if want := []string{"SCORED alpha:PASS live", "SCORED beta:PASS forced", "SCORED gamma:PASS live", "RECHECK beta:PASS live"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the labels are\n%q\nwant\n%q", got, want)
	}
}

// ran is what one run of an intent leaves: its result, and its lines of the feed.
type ran struct {
	Result
	feed []byte
}

func runOnce(t *testing.T, s scoring.Scorer, i intent.Intent) ran {
	t.Helper()
	dir := t.TempDir()
	feed, err := durable.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer feed.Close()
	r := mustAuthorize(t, New(s, feed, idempotency.NewStore()), i)
	raw, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return ran{r, raw}
}

// The hash of a grant holds each word and the trust root's digest (§6). A
// refusal and a shadow run hold none of this, so theirs stays the same.
func TestTheHashHoldsTheWordsAndTheTrustRootOfAGrantAlone(t *testing.T) {
	const yes, no, unsaid, forced = scoring.GivenYes, scoring.GivenNo, scoring.GivenUnsaid, scoring.GivenForced
	intentOf := func(root string, change func(*intent.Intent)) intent.Intent {
		i := mkIntent("seed", "key", "hash", crit("alpha", intent.Volatile), crit("beta", intent.Stable))
		i.Resolution.TrustRoot = root
		change(&i)
		return i
	}
	words := func(first, second, beta scoring.Given) *scoring.FakeScorer {
		return says(map[string][2]scoring.Given{"alpha": {first, second}, "beta": {beta, ""}})
	}
	other := strings.Repeat("44", 32)
	enforced := func(*intent.Intent) {}

	hashes := map[string]string{}
	for name, r := range map[string]ran{
		"the first run":         runOnce(t, words(yes, yes, yes), intentOf(testRoot, enforced)),
		"another first word":    runOnce(t, words(no, yes, yes), intentOf(testRoot, enforced)),
		"another second word":   runOnce(t, words(yes, no, yes), intentOf(testRoot, enforced)),
		"another stable word":   runOnce(t, words(yes, yes, no), intentOf(testRoot, enforced)),
		"unsaid and not no":     runOnce(t, words(yes, yes, unsaid), intentOf(testRoot, enforced)),
		"forced":                runOnce(t, words(forced, forced, forced), intentOf(testRoot, enforced)),
		"another trust root":    runOnce(t, words(yes, yes, yes), intentOf(other, enforced)),
		"another trust root, 2": runOnce(t, words(no, yes, yes), intentOf(other, enforced)),
	} {
		if r.Terminal != "ACHIEVED" {
			t.Fatalf("%s: %s %s", name, r.Terminal, r.Reason)
		}
		if before, there := hashes[r.TrajectoryHash]; there {
			t.Errorf("%s has the hash of %s", name, before)
		}
		hashes[r.TrajectoryHash] = name
	}
	if again := runOnce(t, words(yes, yes, yes), intentOf(testRoot, enforced)); hashes[again.TrajectoryHash] != "the first run" {
		t.Error("the same words under the same trust root give another hash")
	}

	fails := func(name string, phase intent.Phase) func(*scoring.FakeScorer) {
		return func(s *scoring.FakeScorer) {
			s.Results[scoring.ScoreKey{Criterion: name, Phase: phase}] = scoring.Fail
		}
	}
	for name, c := range map[string]struct {
		scores func(*scoring.FakeScorer)
		change func(*intent.Intent)
	}{
		"a refusal":             {fails("beta", intent.Declaration), enforced},
		"a refusal at the edge": {fails("alpha", intent.Dispatch), enforced},
		"a shadow run":          {func(*scoring.FakeScorer) {}, func(i *intent.Intent) { i.Spec.Posture = intent.PostureShadow }},
	} {
		var first ran
		for n, w := range [][3]scoring.Given{{yes, yes, yes}, {no, unsaid, no}, {forced, forced, forced}} {
			for _, root := range []string{testRoot, other} {
				s := words(w[0], w[1], w[2])
				c.scores(s)
				r := runOnce(t, s, intentOf(root, c.change))
				if r.Terminal == "ACHIEVED" {
					t.Fatalf("%s was granted", name)
				}
				if first.TrajectoryHash == "" {
					first = r
				}
				if r.TrajectoryHash != first.TrajectoryHash || !reflect.DeepEqual(r.Events, first.Events) {
					t.Errorf("%s: with the words %q and another trust root or none it has other events:\n%+v\n%+v", name, w, r.Events, first.Events)
				}
				// The words and the digest are in a grant alone.
				for _, word := range []string{"given", "unsaid", root} {
					if bytes.Contains(r.feed, []byte(word)) {
						t.Errorf("%s, run %d: %q stands in its feed:\n%s", name, n, word, r.feed)
					}
				}
			}
		}
	}
}

// Claim 10: whichever scorer gave them, the same scores and the same words make
// the same record, to the byte, and basis is nowhere in it.
func TestTheSameAnswersMakeTheSameRecord(t *testing.T) {
	const basis = "BASIS-that-must-not-be-kept"
	words := map[string][2]scoring.Given{"alpha": {scoring.GivenNo, scoring.GivenYes}, "beta": {scoring.GivenUnsaid, ""}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req scoring.EvalRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("the question: %v", err)
		}
		answer := map[string]string{"result": "PASS", "basis": basis + " " + req.Phase}
		said := words[req.Criterion][0]
		if req.Phase == string(intent.Dispatch) {
			said = words[req.Criterion][1]
		}
		if said != scoring.GivenUnsaid {
			answer["action_given"] = string(said)
		}
		_ = json.NewEncoder(w).Encode(answer)
	}))
	defer srv.Close()

	for _, posture := range []intent.Posture{intent.PostureEnforce, intent.PostureShadow} {
		i := mkIntent("seed", "key", "hash", crit("alpha", intent.Volatile), crit("beta", intent.Stable))
		i.Spec.Posture = posture
		fake, asked := runOnce(t, says(words), i), runOnce(t, scoring.NewHTTPScorer(srv.URL), i)
		if !reflect.DeepEqual(fake.Events, asked.Events) || fake.TrajectoryHash != asked.TrajectoryHash {
			t.Errorf("%s: the two runs differ:\n%+v\n%+v", posture, fake.Events, asked.Events)
		}
		if !bytes.Equal(fake.feed, asked.feed) {
			t.Errorf("%s: the two feeds differ:\n%s\n%s", posture, fake.feed, asked.feed)
		}
		if bytes.Contains(asked.feed, []byte("BASIS")) || bytes.Contains(asked.feed, []byte("basis")) {
			t.Errorf("%s: basis stands in the feed:\n%s", posture, asked.feed)
		}
	}
}
