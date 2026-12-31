package planetable

// The approval record of a gate that runs as its own process: the trust root as
// the gate read it when it started, and who scored (CONTRACT.md §2.3, §2.5).

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// declare posts one declaration under seed and gives the terminal it ended in.
// more is the text of further members, with a comma before each.
func (g *gateProcess) declare(t *testing.T, seed, hash, more string) string {
	t.Helper()
	body := fmt.Sprintf(`{"episode_seed":%q,"idempotency_key":"key:%s","intent_spec_hash":%q,"spec":{"idempotency_scope":"s"}%s}`, seed, seed, hash, more)
	resp, err := http.Post(g.url+"/v2/intents", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var answer struct{ Terminal string }
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("status %d: %s", resp.StatusCode, raw)
	}
	return answer.Terminal
}

// grantsOf reads the BOUND record of each grant in a feed's file, by the key.
func grantsOf(t *testing.T, feed string) map[string]plane.Binding {
	t.Helper()
	grants := map[string]plane.Binding{}
	last := map[string]string{} // each intent's last BOUND detail
	for _, line := range strings.Split(strings.TrimSpace(readFile(t, feed)), "\n") {
		var r struct {
			ID     string `json:"intent_id"`
			Type   string `json:"type"`
			Detail string `json:"detail"`
			Key    string `json:"idempotency_key"`
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		switch r.Type {
		case "BOUND":
			last[r.ID] = r.Detail
		case "ACHIEVED":
			b, err := plane.ParseBinding(last[r.ID])
			if err != nil {
				t.Fatalf("the grant %s: %v", r.Key, err)
			}
			grants[r.Key] = b
		}
	}
	return grants
}

// The gate reads its trust root once. While it runs, its grants name the file as
// it was at the start, whatever stands there now or whether one stands there.
func TestAGrantNamesTheTrustRootOfTheStart(t *testing.T) {
	gate := goBuild(t, "../core/cmd/server")
	verify := goBuild(t, "../verifier/cmd/intent-verify")
	dir := t.TempDir()
	p := func(name string) string { return filepath.Join(dir, name) }
	hash := publishedSpec(t, dir)
	env := []string{"INTENT_DATA_DIR=" + p("data"), "INTENT_SPEC_DIR=" + p("specs"), "INTENT_TRUST_ROOT=" + p("root.json"),
		"INTENT_SCORER_URL=" + passingScorer(t), "INTENT_UNSAFE_FORCE_SCORES=1"}
	grant := func(g *gateProcess, seed, more string) {
		t.Helper()
		if got := g.declare(t, seed, hash, more); got != "ACHIEVED" {
			t.Fatalf("%s: %q, want ACHIEVED", seed, got)
		}
	}

	atStart := readFile(t, p("root.json"))
	g := startGate(t, gate, env...)
	grant(g, "first", "")
	changed := atStart + "\n" // the same keys; the file is another
	writeFile(t, p("root.json"), []byte(changed))
	grant(g, "after a change", "")
	if err := os.Remove(p("root.json")); err != nil {
		t.Fatal(err)
	}
	grant(g, "without the file", "")
	writeFile(t, p("root.json"), []byte(changed))
	g.stop()

	g = startGate(t, gate, env...)
	grant(g, "after a restart", "")
	grant(g, "forced", `,"force_scores":{}`)
	g.stop()

	grants := grantsOf(t, p("data/events.jsonl"))
	for seed, want := range map[string]string{
		"first": sha(atStart), "after a change": sha(atStart), "without the file": sha(atStart), "after a restart": sha(changed), "forced": sha(changed),
	} {
		word := "unsaid"
		if seed == "forced" {
			word = "forced"
		}
		b, there := grants["key:"+seed]
		if !there || b.Version != 2 || b.TrustRoot != want || len(b.ScorerSaysGiven) != 1 || b.ScorerSaysGiven[0] != [3]string{"alpha", word, word} {
			t.Errorf("%s: %+v, want version 2, the trust root %s and the word %s twice", seed, b, want, word)
		}
	}

	out := mustRun(t, verify, p("data/events.jsonl"))
	if !strings.Contains(out, "RESULT: VERIFIED intents=5 verified=5") || strings.Count(out, " grant:bound scorer-says:nothing\n") != 4 || strings.Count(out, " grant:bound scorer-says:forced\n") != 1 {
		t.Errorf("the verifier says of that feed:\n%s", out)
	}
}

// A trust root with a second reading refuses the start (§2.5). Another program
// that reads the file, to find a digest of the feed, could take the other one.
func TestAGateDoesNotStartOnATrustRootWithTwoReadings(t *testing.T) {
	gate := goBuild(t, "../core/cmd/server")
	dir := t.TempDir()
	p := func(name string) string { return filepath.Join(dir, name) }
	publishedSpec(t, dir)
	good := strings.TrimSpace(readFile(t, p("root.json")))
	start := func(root string) (*gateProcess, error) {
		writeFile(t, p("changed.json"), []byte(root))
		return tryGate(t, gate, []string{"INTENT_DATA_DIR=" + p("data"), "INTENT_SPEC_DIR=" + p("specs"), "INTENT_TRUST_ROOT=" + p("changed.json")})
	}
	for name, root := range map[string]string{
		"twice":                  strings.TrimSuffix(good, "}") + `,"keys":{}}`,
		"twice, in capitals":     strings.TrimSuffix(good, "}") + `,"KEYS":{}}`,
		"in capitals and alone":  strings.Replace(good, `"keys"`, `"Keys"`, 1),
		"one key id of two keys": regexp.MustCompile(`("[0-9a-f]{16}"): `).ReplaceAllString(good, `$1: "`+strings.Repeat("A", 43)+`=", $1: `),
	} {
		if root == good {
			t.Fatalf("%s: the file did not change", name)
		}
		g, err := start(root)
		if err == nil {
			g.stop()
			t.Errorf("%s: the gate starts on\n%s", name, root)
		} else if !strings.Contains(err.Error(), "it ended before it answered: exit status 1") || !strings.Contains(err.Error(), "trust root") {
			t.Errorf("%s: the gate does not say that it is the trust root: %v", name, err)
		}
	}
	g, err := start(good)
	if err != nil {
		t.Fatalf("on the file as it was: %v", err)
	}
	g.stop()
}
