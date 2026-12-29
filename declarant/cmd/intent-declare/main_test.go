// Tests for the exit of intent-declare (CONTRACT.md §2.7). They build the REAL
// binary and exec it against a stand-in gate: a script sees the exit and the
// printed line, and nothing else.
package main_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hossainpazooki/intent-plane/declarant"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "intent-declare-bin")
	if err != nil {
		panic(err)
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	bin = filepath.Join(dir, "intent-declare"+exe)
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		panic("build intent-declare: " + err.Error() + "\n" + string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func runDeclare(t *testing.T, args ...string) (exit int, stdout, stderr string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	var ended *exec.ExitError
	if err != nil && !errors.As(err, &ended) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), out.String(), errs.String()
}

func declaration(gate string) []string {
	return []string{"-gate", gate, "-seed", "seed-1", "-spec-hash", "h", "-scope", "s", "-run", "r", "-tool", "t", "-args", "{}"}
}

// feedOf is the per-intent feed of a gate that wrote a terminal record.
func feedOf(terminal, detail string) string {
	id := declarant.IntentID("seed-1")
	return `{"intent_id":"` + id + `","events":[{"seq":1,"intent_seq":0,"intent_id":"` + id + `","type":"DECLARED","detail":"` + id + `"},` +
		`{"seq":2,"intent_seq":1,"intent_id":"` + id + `","type":"` + terminal + `","detail":"` + detail + `","trajectory_hash":"th"}]}`
}

func TestExitIsZeroOnlyOnAGrantAnsweredToThisCall(t *testing.T) {
	const granted = `{"terminal":"ACHIEVED","reason":"","trajectory_hash":"aa","achieved_seq":7}`
	const none = `{"events":[]}`
	answer := func(terminal, reason string) string {
		return `{"terminal":"` + terminal + `","reason":"` + reason + `"}`
	}
	inFeed := feedOf("ACHIEVED", "x") // there in most rows, so that a feed that decides by mistake shows
	for _, c := range []struct {
		name   string
		status int
		answer string
		feed   string // "" is a feed that answers 500
		exit   int
		line   string
	}{
		{"a grant", 200, granted, none, 0, "class=PROCEED terminal=ACHIEVED reason= same_key_retry_safe=false read_back=false"},
		{"a shadow record", 200, answer("SHADOW_RECORDED", ""), inFeed, 3, "class=SHADOW_RECORDED terminal=SHADOW_RECORDED reason= same_key_retry_safe=true read_back=false"},

		{"denied", 200, answer("FAILED", "alpha"), inFeed, 1, "class=POLICY_DENIED terminal=FAILED reason=alpha same_key_retry_safe=true read_back=false"},
		{"no key", 200, answer("FAILED", "unevaluable:absent-key"), inFeed, 1, "class=SDK_BUG terminal=FAILED reason=unevaluable:absent-key same_key_retry_safe=true read_back=false"},
		{"unattested", 200, answer("FAILED", "unevaluable:unattested-spec"), inFeed, 1, "class=SPEC_UNATTESTED terminal=FAILED reason=unevaluable:unattested-spec same_key_retry_safe=true read_back=false"},
		{"a thin specification", 200, answer("FAILED", "unevaluable:empty-criteria"), inFeed, 1, "class=SPEC_DEFECT terminal=FAILED reason=unevaluable:empty-criteria same_key_retry_safe=true read_back=false"},
		{"for a human", 200, answer("FAILED", "unevaluable:human-judgment:a"), inFeed, 1, "class=HUMAN_JUDGMENT terminal=FAILED reason=unevaluable:human-judgment:a same_key_retry_safe=true read_back=false"},
		{"not scored", 200, answer("FAILED", "unevaluable:a"), inFeed, 1, "class=UNEVALUABLE terminal=FAILED reason=unevaluable:a same_key_retry_safe=true read_back=false"},
		{"revoked", 200, answer("FAILED", "revoked:r"), inFeed, 1, "class=REVOKED terminal=FAILED reason=revoked:r same_key_retry_safe=true read_back=false"},
		{"a fact moved", 200, answer("FAILED_AT_DISPATCH", "volatile-recheck:a"), inFeed, 1, "class=FACT_DRIFT terminal=FAILED_AT_DISPATCH reason=volatile-recheck:a same_key_retry_safe=true read_back=false"},
		{"a duplicate", 200, answer("FAILED_AT_DISPATCH", "idempotency-collision"), inFeed, 1, "class=ALREADY_RESERVED terminal=FAILED_AT_DISPATCH reason=idempotency-collision same_key_retry_safe=false read_back=false"},
		{"outside the vocabulary", 200, answer("GRANTED", ""), inFeed, 1, "class=UNKNOWN terminal=GRANTED reason= same_key_retry_safe=false read_back=false"},
		{"a 400", 400, granted, inFeed, 1, "class=SDK_BUG terminal= reason= same_key_retry_safe=true read_back=false"},

		{"a 500, a grant in the feed", 500, "", inFeed, 4, "class=PROCEED terminal= reason= same_key_retry_safe=false read_back=true"},
		{"a 500, a shadow record in the feed", 500, "", feedOf("SHADOW_RECORDED", "x"), 3, "class=SHADOW_RECORDED terminal= reason= same_key_retry_safe=true read_back=true"},
		{"a 500, a denial in the feed", 500, "", feedOf("FAILED", "alpha"), 1, "class=POLICY_DENIED terminal= reason= same_key_retry_safe=true read_back=true"},
		{"a 500, a duplicate in the feed", 500, "", feedOf("FAILED_AT_DISPATCH", "idempotency-collision"), 1, "class=ALREADY_RESERVED terminal= reason= same_key_retry_safe=false read_back=true"},
		{"a 500, a revocation in the feed", 500, "", feedOf("REVOKED", "r"), 1, "class=REVOKED terminal= reason= same_key_retry_safe=true read_back=true"},
		{"a 500, a judgment for a human in the feed", 500, "", feedOf("UNEVALUABLE", "human-judgment:a"), 1, "class=HUMAN_JUDGMENT terminal= reason= same_key_retry_safe=true read_back=true"},
		{"a 500, not scored in the feed", 500, "", feedOf("UNEVALUABLE", "a"), 1, "class=UNEVALUABLE terminal= reason= same_key_retry_safe=true read_back=true"},
		{"a 500, a type unknown here in the feed", 500, "", feedOf("GRANTED", "x"), 1, "class=UNKNOWN terminal= reason= same_key_retry_safe=false read_back=true"},
		{"a 500 with a grant, an empty feed", 500, granted, none, 1, "class=INDETERMINATE terminal= reason= same_key_retry_safe=false read_back=false"},
		{"a 500, no feed", 500, "", "", 1, "class=INDETERMINATE terminal= reason= same_key_retry_safe=false read_back=false"},

		{"an answer that is no JSON", 200, "granted", inFeed, 2, ""},
		{"an empty answer", 200, "", inFeed, 2, ""},
		{"a grant cut off", 200, `{"terminal":"ACHIEVED","reason":""`, inFeed, 2, ""},
		{"a grant with a member of the wrong kind", 200, `{"terminal":"ACHIEVED","achieved_seq":"7"}`, inFeed, 2, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("POST /v2/intents", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				w.Write([]byte(c.answer))
			})
			mux.HandleFunc("GET /v2/intents/{id}/events", func(w http.ResponseWriter, _ *http.Request) {
				if c.feed == "" {
					w.WriteHeader(500)
				}
				w.Write([]byte(c.feed))
			})
			gate := httptest.NewServer(mux)
			defer gate.Close()
			if exit, out, errs := runDeclare(t, declaration(gate.URL)...); exit != c.exit || strings.TrimSpace(out) != c.line {
				t.Fatalf("exit %d, want %d with\n%s\ngot\n%s%s", exit, c.exit, c.line, out, errs)
			}
		})
	}
}

// Whatever the status, a grant counts as an answer only with a 200.
func TestAGrantUnderAnotherStatusIsNoAnswer(t *testing.T) {
	for _, status := range []int{201, 202, 203, 204, 206, 301, 302, 303, 307, 308, 401, 403, 404, 409, 429, 500, 502, 503, 504} {
		for feed, want := range map[string]int{feedOf("ACHIEVED", "x"): 4, `{"events":[]}`: 1} {
			gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.Write([]byte(feed))
					return
				}
				w.WriteHeader(status)
				w.Write([]byte(`{"terminal":"ACHIEVED","reason":"","trajectory_hash":"aa","achieved_seq":7}`))
			}))
			if exit, out, errs := runDeclare(t, declaration(gate.URL)...); exit != want {
				t.Errorf("%d: exit %d, want %d with the feed %s\n%s%s", status, exit, want, feed, out, errs)
			}
			gate.Close()
		}
	}
}

// What is declared is what was asked for: the key, the scope, the rule hash and
// the action's digest.
func TestTheDeclarationIsWhatTheFlagsSay(t *testing.T) {
	const args = `{"n":1}`
	sum := sha256.Sum256([]byte(args))
	empty := sha256.Sum256(nil)
	for name, c := range map[string]struct {
		flags                    []string
		key, scope, rule, digest string
	}{
		"a derived key":       {[]string{"-scope", "s", "-run", "r", "-tool", "t", "-args", args, "-rule-hash", "rh"}, "s:r:t:" + hex.EncodeToString(sum[:]), "s", "rh", ""},
		"a key of the caller": {[]string{"-key", "k", "-scope", "s", "-rule-hash", "rh"}, "k", "s", "rh", ""},
		"a key, no scope":     {[]string{"-key", "k"}, "k", "", "", ""},
		"a digest":            {[]string{"-key", "k", "-action-digest", "d"}, "k", "", "", "d"},
		// the key that a call without -scope and -args had until 2026-12-28
		"both empty": {[]string{"-scope=", "-run", "r", "-tool", "t", "-args="}, ":r:t:" + hex.EncodeToString(empty[:]), "", "", ""},
	} {
		var got []byte
		gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, _ = io.ReadAll(r.Body)
			w.Write([]byte(`{"terminal":"ACHIEVED"}`))
		}))
		want, err := declarant.MarshalRequest(declarant.Request{EpisodeSeed: "seed-1", IdempotencyKey: c.key,
			RuleArtifactHash: c.rule, ActionDigest: c.digest, IntentSpecHash: "h", IdempotencyScope: c.scope})
		if err != nil {
			t.Fatal(err)
		}
		exit, out, errs := runDeclare(t, append([]string{"-gate", gate.URL, "-seed", "seed-1", "-spec-hash", "h"}, c.flags...)...)
		gate.Close()
		if exit != 0 || string(got) != string(want) {
			t.Errorf("%s: exit %d, declared\n%s\nwant\n%s\n%s%s", name, exit, got, want, out, errs)
		}
	}
}

func TestNoAnswerExitsTwo(t *testing.T) {
	gone := httptest.NewServer(nil)
	gone.Close()
	closes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			conn.Close()
		}
	}))
	defer closes.Close()
	for name, url := range map[string]string{"nobody listens": gone.URL, "closed without an answer": closes.URL} {
		if exit, out, errs := runDeclare(t, declaration(url)...); exit != 2 || out != "" || errs == "" {
			t.Errorf("%s: exit %d, want 2, words on stderr and nothing printed\n%s%s", name, exit, out, errs)
		}
	}
}

func TestWrongUsageExitsTwoAndDeclaresNothing(t *testing.T) {
	var asked atomic.Int32
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Write([]byte(`{"terminal":"ACHIEVED"}`))
	}))
	defer gate.Close()
	good := declaration(gate.URL)
	with := func(args ...string) []string { return append(append([]string{}, good...), args...) }
	wrong := map[string][]string{
		"nothing":                 nil,
		"a flag it does not know": append([]string{"-sede", "x"}, good...),
		"a flag with no value":    with("-rule-hash"),
		"help":                    append([]string{"-h"}, good...),
		"one word more":           with("1}"),
		"a word and a flag more":  with("1}", "-rule-hash", "x"),
		"an empty digest":         with("-action-digest", ""),
		"flags after --":          append([]string{"--"}, good...),
		"-- and a flag more":      with("--", "-rule-hash", "x"),
	}
	for i := 0; i < len(good); i += 2 { // each flag left out, the others there
		wrong["no "+good[i]] = append(append([]string{}, good[:i]...), good[i+2:]...)
		if good[i] != "-scope" && good[i] != "-args" { // these two can be empty
			wrong["an empty "+good[i]] = append(append(append([]string{}, good[:i]...), good[i], ""), good[i+2:]...)
		}
	}
	for name, args := range wrong {
		if exit, out, errs := runDeclare(t, args...); exit != 2 || out != "" || errs == "" {
			t.Errorf("%s: exit %d, want 2, words on stderr and nothing printed\n%s%s", name, exit, out, errs)
		}
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("%d declarations were made", n)
	}
}
