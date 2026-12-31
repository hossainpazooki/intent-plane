// The gate as an operator runs it: the built binary, configured by its
// environment and spoken to over HTTP by the declarant's own command. The
// server's tests drive its handlers in process, and but for the one of its
// notice at the start they never run main(); the tests of this folder do, on the
// built binary. Nothing is
// imported from the gate, the declarant or the verifier: each is built and run.
package planetable

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// goBuild builds one of this module's commands into the test's own folder.
func goBuild(t *testing.T, pkg string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), filepath.Base(pkg)+filepath.Ext(controlBin))
	if out, err := exec.Command("go", "build", "-o", bin, pkg).CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", pkg, err, out)
	}
	return bin
}

// gateProcess is a gate that is running as its own process.
type gateProcess struct {
	url  string
	cmd  *exec.Cmd
	done chan error
}

// startGate runs the gate binary with env added to a clean environment, on a
// port that was free a moment before, and returns once it answers /healthz. A
// port that was taken in between is given up for another, three times at most.
// The process is ended and waited for when the test function returns or fails.
func startGate(t *testing.T, bin string, env ...string) *gateProcess {
	t.Helper()
	for attempt := 1; ; attempt++ {
		g, err := tryGate(t, bin, env)
		if err == nil {
			t.Cleanup(g.stop)
			return g
		}
		if attempt == 3 {
			t.Fatalf("the gate did not start: %v", err)
		}
	}
}

func tryGate(t *testing.T, bin string, env []string) (*gateProcess, error) {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	addr := free.Addr().String()
	_ = free.Close()

	var output bytes.Buffer // read only after the process has been waited for
	cmd := exec.Command(bin)
	cmd.Stdout, cmd.Stderr = &output, &output
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "INTENT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(append(cmd.Env, env...), "INTENT_ADDR="+addr)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	g := &gateProcess{url: "http://" + addr, cmd: cmd, done: make(chan error, 1)}
	go func() { g.done <- cmd.Wait() }()

	ask := http.Client{Timeout: time.Second}
	limit := time.After(20 * time.Second)
	for {
		if resp, err := ask.Get(g.url + "/healthz"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return g, nil
			}
		}
		select {
		case err := <-g.done:
			g.done <- err // for stop, which waits on it
			return nil, fmt.Errorf("it ended before it answered: %v\n%s", err, output.String())
		case <-limit:
			g.stop()
			return nil, errors.New("no answer from /healthz in 20 seconds\n" + output.String())
		case <-time.After(20 * time.Millisecond): // the next poll
		}
	}
}

// stop ends the process and waits for it. A second call does nothing.
func (g *gateProcess) stop() {
	if g.done == nil {
		return
	}
	_ = g.cmd.Process.Kill()
	<-g.done
	g.done = nil
}

// passingScorer answers PASS to every question.
func passingScorer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"PASS","basis":"test scorer"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// publishedSpec makes a key, a trust root and one enforced specification in a
// store under dir, with the seats' own commands, and returns its hash.
func publishedSpec(t *testing.T, dir string) string {
	t.Helper()
	p := func(name string) string { return filepath.Join(dir, name) }
	writeFile(t, p("spec.json"), []byte(`{"spec_version":1,"action_class":"sample-action",`+
		`"enforcement_posture":"enforce","criteria":[{"name":"alpha","threshold":1,"volatility":"volatile"}]}`))
	mustRun(t, controlBin, "keygen", "-key", p("key.json"))
	mustRun(t, controlBin, "root", "-key", p("key.json"), "-out", p("root.json"))
	mustRun(t, controlBin, "attest", "-key", p("key.json"), "-draft", p("spec.json"), "-out", p("env.json"))
	out := mustRun(t, controlBin, "publish", "-root", p("root.json"), "-store", p("specs"), "-env", p("env.json"))
	fields := strings.Fields(out)
	return fields[len(fields)-1]
}

func TestGateBinaryFromItsEnvironment(t *testing.T) {
	gate := goBuild(t, "../core/cmd/server")
	declare := goBuild(t, "../declarant/cmd/intent-declare")
	verify := goBuild(t, "../verifier/cmd/intent-verify")
	dir := t.TempDir()
	p := func(name string) string { return filepath.Join(dir, name) }
	hash, scorer := publishedSpec(t, dir), passingScorer(t)

	ask := func(g *gateProcess, seed string) string {
		out, _ := run(t, declare, "-gate", g.url, "-seed", seed, "-spec-hash", hash,
			"-scope", "per-actor", "-run", "run-1", "-tool", "sample.action", "-args", `{"n":1}`)
		return out
	}

	configured := startGate(t, gate, "INTENT_DATA_DIR="+p("data"), "INTENT_SPEC_DIR="+p("specs"),
		"INTENT_TRUST_ROOT="+p("root.json"), "INTENT_SCORER_URL="+scorer)
	if out := ask(configured, "seed-1"); !strings.Contains(out, "class=PROCEED terminal=ACHIEVED") {
		t.Fatalf("the first declaration was not authorized:\n%s", out)
	}
	if out := ask(configured, "seed-2"); !strings.Contains(out, "class=ALREADY_RESERVED") {
		t.Fatalf("the same key under a new seed was not refused:\n%s", out)
	}
	configured.stop()
	if out := mustRun(t, verify, p("data/events.jsonl")); !strings.Contains(out, "RESULT: VERIFIED") {
		t.Fatalf("the feed the gate wrote does not verify:\n%s", out)
	}

	// The same declaration to a gate that was given no trust root: what it
	// refuses, it refuses because of what it read from its environment.
	bare := startGate(t, gate, "INTENT_DATA_DIR="+p("bare"), "INTENT_SPEC_DIR="+p("specs"),
		"INTENT_SCORER_URL="+scorer)
	if out := ask(bare, "seed-1"); !strings.Contains(out, "class=SPEC_UNATTESTED") {
		t.Fatalf("a gate without a trust root did not refuse as unattested:\n%s", out)
	}
}
