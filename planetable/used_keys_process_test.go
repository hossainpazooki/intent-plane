package planetable

// The gate as its own process, over files that may have lost a used key
// (CONTRACT.md §7.2; §5.4 claim 28).

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestAGateDoesNotStartWhereAUsedKeyMayBeLost(t *testing.T) {
	gate := goBuild(t, "../core/cmd/server")
	declare := goBuild(t, "../declarant/cmd/intent-declare")
	dir := t.TempDir()
	p := func(name string) string { return filepath.Join(dir, name) }
	hash := publishedSpec(t, dir)
	env := []string{"INTENT_DATA_DIR=" + p("data"), "INTENT_SPEC_DIR=" + p("specs"),
		"INTENT_TRUST_ROOT=" + p("root.json"), "INTENT_SCORER_URL=" + passingScorer(t)}
	list, feed := p("data/idempotency.jsonl"), p("data/events.jsonl")

	seeds := 0
	ask := func(g *gateProcess, action int, want string) {
		t.Helper()
		seeds++
		out, _ := run(t, declare, "-gate", g.url, "-seed", fmt.Sprintf("seed-%d", seeds), "-spec-hash", hash,
			"-scope", "per-actor", "-run", "run-1", "-tool", "sample.action", "-args", fmt.Sprintf(`{"n":%d}`, action))
		if !strings.Contains(out, "class="+want+" ") {
			t.Fatalf("action %d: want %s, got\n%s", action, want, out)
		}
	}
	const approvals = 7
	running := startGate(t, gate, env...)
	for n := range approvals {
		ask(running, n+1, "PROCEED")
	}
	running.stop()

	wholeList, wholeFeed := readFile(t, list), readFile(t, feed)
	lines := strings.SplitAfter(wholeList, "\n")
	if len(lines) != approvals+1 || lines[approvals] != "" {
		t.Fatalf("the gate wrote %d lines, want %d:\n%s", len(lines)-1, approvals, wholeList)
	}
	var keys []string
	for _, line := range lines[:approvals] {
		var r struct{ Key string }
		if err := json.Unmarshal([]byte(line), &r); err != nil || r.Key == "" {
			t.Fatalf("no key in %q: %v", line, err)
		}
		keys = append(keys, r.Key)
	}
	noKey := func(said string) {
		t.Helper()
		for _, key := range keys {
			if strings.Contains(said, key) {
				t.Errorf("the used key %s stands in the log:\n%s", key, said)
			}
		}
	}
	// What the owner has to do, in this order: get a whole copy where a file was
	// copied or restored, compare and write the missing keys, take the lines out.
	steps := regexp.MustCompile(`(?is)(copy|copied|restor).*compar.*\{"key":.*(\btak\w+\b.*\bout\b|remov|delet)`)
	doesNotStart := func(line int) {
		t.Helper()
		g, err := tryGate(t, gate, env)
		if err == nil {
			g.stop()
			t.Fatal("the gate starts where a used key may be lost")
		}
		said := strings.ReplaceAll(err.Error(), dir, "")
		if !regexp.MustCompile(`it ended before it answered: exit status [1-9]`).MatchString(said) {
			t.Fatalf("the gate did not end by itself with an error: %s", said)
		}
		if !strings.Contains(said, "idempotency.jsonl") || !regexp.MustCompile(fmt.Sprintf(`\b%d\b`, line)).MatchString(said) {
			t.Errorf("the log does not name line %d of idempotency.jsonl:\n%s", line, said)
		}
		if !steps.MatchString(said) {
			t.Errorf("the log does not say the three steps in their order:\n%s", said)
		}
		noKey(said)
	}
	startsAndRefuses := func(actions ...int) {
		t.Helper()
		g := startGate(t, gate, env...)
		for _, action := range actions {
			ask(g, action, "ALREADY_RESERVED")
		}
		g.stop()
	}
	const hurt = 5 // no number of the steps
	damaged := strings.Replace(lines[hurt-1], `"key"`, "\"k\x00y\"", 1)
	damagedList := strings.Join(lines[:hurt-1], "") + damaged + strings.Join(lines[hurt:], "")

	// One byte of a line. The feed holds the key, so nothing is missing once the
	// line is out.
	writeFile(t, list, []byte(damagedList))
	doesNotStart(hurt)
	doesNotStart(hurt) // started again by itself
	writeFile(t, list, []byte(strings.Replace(readFile(t, list), damaged, "", 1)))
	startsAndRefuses(hurt)

	// The same, and the feed was set aside. The owner finds the key where the action
	// was done, and writes a line for it.
	writeFile(t, list, []byte(damagedList))
	remove(t, feed)
	doesNotStart(hurt)
	owners := fmt.Sprintf("{\"key\":%q}\n", keys[hurt-1])
	writeFile(t, list, []byte(strings.Replace(readFile(t, list), damaged, "", 1)+owners))
	startsAndRefuses(hurt)

	// The list is missing, as after a restore of the feed alone. The gate writes the
	// feed's keys and a line that says why it stops. Then the list alone holds them.
	writeFile(t, feed, []byte(wholeFeed))
	remove(t, list)
	doesNotStart(approvals + 1)
	doesNotStart(approvals + 1)
	made := strings.SplitAfter(strings.TrimSuffix(readFile(t, list), "\n"), "\n")
	if len(made) != approvals+1 || !strings.HasPrefix(made[approvals], "stop: ") {
		t.Fatalf("%d keys and a line that says why the gate stops, want that; the list is\n%s", approvals, strings.Join(made, ""))
	}
	writeFile(t, list, []byte(strings.Join(made[:approvals], "")))
	startsAndRefuses(1, approvals)
	remove(t, feed)
	startsAndRefuses(1, approvals)

	// Where the gate makes good what a file lost, it says so in one line of its log.
	log := func() (said []string) {
		t.Helper()
		cmd := exec.Command(gate)
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "INTENT_") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		// There is no such port, so the gate ends where it would begin to listen.
		cmd.Env = append(append(cmd.Env, env...), "INTENT_ADDR=127.0.0.1:99999")
		out, _ := cmd.CombinedOutput()
		if !strings.Contains(string(out), "listening on") {
			t.Fatalf("the gate did not come so far:\n%s", out)
		}
		stamp := regexp.MustCompile(`^[0-9/]+ [0-9:]+ `)
		for _, line := range strings.Split(string(out), "\n") {
			said = append(said, stamp.ReplaceAllString(line, ""))
		}
		return said
	}
	writeFile(t, list, []byte(wholeList))
	writeFile(t, feed, []byte(wholeFeed))
	clean := log()
	writeFile(t, list, []byte(strings.Join(lines[:4], "")))
	more := slices.DeleteFunc(log(), func(line string) bool { return slices.Contains(clean, line) })
	if len(more) != 1 || !regexp.MustCompile(`\b3\b`).MatchString(more[0]) {
		t.Errorf("three keys came back from the feed. The log says of it %q, want one line with their number", more)
	}
	noKey(strings.Join(more, "\n"))
	if again := log(); !slices.Equal(again, clean) {
		t.Errorf("a clean pair of files again, and the log says\n%s\nwant\n%s", strings.Join(again, "\n"), strings.Join(clean, "\n"))
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}
