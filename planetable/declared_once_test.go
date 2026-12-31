package planetable

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestASeedIsDeclaredOnceAcrossARestart: the gate's process learns at start
// which intents its feed already holds, an older gate's among them. The feed it
// leaves verifies.
func TestASeedIsDeclaredOnceAcrossARestart(t *testing.T) {
	gate := goBuild(t, "../core/cmd/server")
	declare := goBuild(t, "../declarant/cmd/intent-declare")
	verify := goBuild(t, "../verifier/cmd/intent-verify")
	dir := t.TempDir()
	p := func(name string) string { return filepath.Join(dir, name) }
	hash := publishedSpec(t, dir)
	env := []string{"INTENT_DATA_DIR=" + p("data"), "INTENT_SPEC_DIR=" + p("specs"),
		"INTENT_TRUST_ROOT=" + p("root.json"), "INTENT_SCORER_URL=" + passingScorer(t)}
	ask := func(g *gateProcess, seed, args string) string {
		out, _ := run(t, declare, "-gate", g.url, "-seed", seed, "-spec-hash", hash,
			"-scope", "per-actor", "-run", "run-1", "-tool", "sample.action", "-args", args)
		return out
	}

	// The feed begins as a gate from before `BOUND` left it (CONTRACT.md §2.3).
	old, err := os.ReadFile("../core/contract/feed/events-before-binding.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p("data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p("data/events.jsonl"), old, 0o600); err != nil {
		t.Fatal(err)
	}
	// Its other file stands beside it, or this gate would not start (§7.2).
	if err := os.WriteFile(p("data/idempotency.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	g := startGate(t, gate, env...)
	if out := ask(g, "seed-1", `{"n":1}`); !strings.Contains(out, "class=PROCEED") {
		t.Fatalf("first declaration:\n%s", out)
	}
	// Another action under the same seed. Read from the feed, its answer would
	// be the first one's ACHIEVED; a 400 is not followed by that read.
	if out := ask(g, "seed-1", `{"n":2}`); !strings.Contains(out, "class=SDK_BUG") {
		t.Fatalf("same seed, same process:\n%s", out)
	}
	g.stop()

	g = startGate(t, gate, env...)
	if out := ask(g, "seed-1", `{"n":3}`); !strings.Contains(out, "class=SDK_BUG") {
		t.Fatalf("same seed after a restart:\n%s", out)
	}
	if out := ask(g, "fixture-achieved", `{"n":4}`); !strings.Contains(out, "class=SDK_BUG") {
		t.Fatalf("a seed that the older gate took:\n%s", out)
	}
	if out := ask(g, "seed-2", `{"n":3}`); !strings.Contains(out, "class=PROCEED") {
		t.Fatalf("a new seed after a restart:\n%s", out)
	}
	g.stop()

	want := mustRun(t, verify, p("data/events.jsonl"))
	if !strings.Contains(want, "RESULT: VERIFIED intents=9 verified=9") || strings.Count(want, " grant:unbound\n") != 2 || strings.Count(want, " grant:bound scorer-says:nothing\n") != 2 {
		t.Fatalf("Go verifier:\n%s", want)
	}
	t.Run("python twin", func(t *testing.T) {
		python := ""
		for _, name := range []string{"python3", "python"} {
			if exec.Command(name, "-c", "import sys; sys.exit(sys.version_info < (3, 11))").Run() == nil {
				python = name
				break
			}
		}
		if python == "" {
			t.Skip("no Python 3.11 or later on this machine")
		}
		got := mustRun(t, python, "../verifier/pyverifier/verify.py", p("data/events.jsonl"))
		if strings.ReplaceAll(got, "\r\n", "\n") != want {
			t.Fatalf("the twins differ.\nGo:\n%s\nPython:\n%s", want, got)
		}
	})
}
