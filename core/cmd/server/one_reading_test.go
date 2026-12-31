package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/core/internal/lifecycle"
	"github.com/hossainpazooki/intent-plane/plane"
)

// A policy without its last brace, and other criteria for it.
const (
	alphaOpen = `{"spec_version":1,"action_class":"sample-action","enforcement_posture":"enforce","criteria":[{"name":"alpha","threshold":5,"volatility":"stable"}]`
	beta      = `[{"name":"beta","threshold":0,"volatility":"stable"}]`
)

// laidIn puts env and a pin into the store by hand as those of hash, where they
// may stand from before the rule, and returns the envelope's text.
func laidIn(t *testing.T, dir, hash string, env plane.Envelope) string {
	t.Helper()
	envelope, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	for suffix, raw := range map[string][]byte{".env.json": envelope, ".pin": []byte(`{"pin":"` + hash + `"}`)} {
		if err := os.WriteFile(filepath.Join(dir, "specs", hash+suffix), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return string(envelope)
}

// declareUnder declares seed under hash. more is a further member, or "".
func (ts *testServer) declareUnder(hash, seed, more string) intentResponse {
	ts.t.Helper()
	return ts.postIntent(fmt.Sprintf(`{"episode_seed":%q,"idempotency_key":%q,"intent_spec_hash":%q,"spec":{"idempotency_scope":"s"}%s}`, seed, seed, hash, more))
}

// A signed specification that two readers can take for two policies is no
// specification to the gate (CONTRACT.md §2.6; §5.4 claim 26). The scorer would
// pass every criterion, and the first row is granted, so that what refuses the
// others is their payload.
func TestASpecificationWithTwoReadingsAsksNoScorer(t *testing.T) {
	asked := countingScorer(t)
	dir := t.TempDir()
	ts := boot(t, dir)
	for _, tc := range []struct {
		name, payload string
		one           bool
	}{
		{"one reading", alphaOpen + `}`, true},
		{"a second criteria, with a capital", alphaOpen + `,"Criteria":` + beta + `}`, false},
		{"a second criteria, spelled the same", alphaOpen + `,"criteria":` + beta + `}`, false},
		{"a second policy after the first", alphaOpen + `}{"spec_version":1,"criteria":` + beta + `}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, hash, err := ts.key.Attest([]byte(tc.payload))
			if err != nil {
				t.Fatal(err)
			}
			envelope := laidIn(t, dir, hash, env)
			declare := func(where, more string) {
				t.Helper()
				before := asked.Load()
				resp := ts.declareUnder(hash, tc.name+where, more)
				questions := asked.Load() - before
				if tc.one {
					if resp.Terminal != string(lifecycle.Achieved) || questions == 0 {
						t.Errorf("from the %s: %q %q after %d questions to the scorer, want ACHIEVED after one", where, resp.Terminal, resp.Reason, questions)
					}
					return
				}
				if resp.Terminal != string(lifecycle.Failed) || resp.Reason != "unevaluable:unattested-spec" || questions != 0 {
					t.Errorf("from the %s: %q %q after %d questions to the scorer, want FAILED unevaluable:unattested-spec after none", where, resp.Terminal, resp.Reason, questions)
				}
			}
			declare("store", "")
			removeStored(t, dir, hash)
			declare("wire", `,"spec_envelope":`+envelope)
		})
	}
}

// The gate's answer is that of a policy which nobody signed, so the server's own
// log says what is wrong (CONTRACT.md §2.6; §5.4 claim 26). It says nothing of an
// envelope whose signature or hash is wrong, which anybody can send.
func TestTheServerSaysWhyAPolicyIsRefused(t *testing.T) {
	dir := t.TempDir()
	ts := boot(t, dir)
	var said strings.Builder
	was := log.Writer()
	log.SetOutput(&said)
	t.Cleanup(func() { log.SetOutput(was) })

	signed := func(payload string) (plane.Envelope, string) {
		env, hash, err := ts.key.Attest([]byte(payload))
		if err != nil {
			t.Fatal(err)
		}
		return env, hash
	}
	one, oneHash := signed(alphaOpen + `}`)
	two, twoHash := signed(alphaOpen + `,"Criteria":` + beta + `}`)
	forged := two
	forged.Signatures = one.Signatures
	// A text of the policy cannot begin a line of its own in the log.
	const forging = `x\npolicy aaaa fine`
	unit, unitHash := signed(alphaOpen + `,"unit":{"name":"` + forging + `","version":1}}`)
	colon, colonHash := signed(strings.Replace(alphaOpen, "alpha", forging+":", 1) + `}`)
	twice, twiceHash := signed(alphaOpen + `,"human_judgment":[{"name":"` + forging + `","passage_sha256":"p"},{"name":"` + forging + `","passage_sha256":"p"}]}`)
	for _, tc := range []struct {
		name  string
		env   plane.Envelope
		hash  string
		lines int
		says  string
	}{
		{"one reading", one, oneHash, 0, ""},
		{"two readings", two, twoHash, 1, `"Criteria" is not "criteria"`},
		{"a unit's name with a line end", unit, unitHash, 1, `"` + forging + `"`},
		{"a criterion's name with a line end and a colon", colon, colonHash, 1, `"` + forging + `:"`},
		{"a name with a line end that stands twice", twice, twiceHash, 1, `"` + forging + `"`},
		{"two readings, a signature that does not verify", forged, twoHash, 0, ""},
		{"two readings, under another hash", two, strings.Repeat("a", 64), 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			declare := func(where, more string) {
				t.Helper()
				said.Reset()
				ts.declareUnder(tc.hash, tc.name+where, more)
				got := said.String()
				if strings.Count(got, "\n") != tc.lines || tc.lines == 1 && !(strings.Contains(got, tc.hash) && strings.Contains(got, tc.says)) {
					t.Errorf("from the %s the log says %q; want %d lines, with the hash and the reason", where, got, tc.lines)
				}
			}
			envelope := laidIn(t, dir, tc.hash, tc.env)
			declare("store", "")
			removeStored(t, dir, tc.hash)
			declare("wire", `,"spec_envelope":`+envelope)

			// Anybody can send a policy that is not pinned.
			if err := os.Remove(filepath.Join(dir, "specs", tc.hash+".pin")); err != nil {
				t.Fatal(err)
			}
			said.Reset()
			ts.declareUnder(tc.hash, tc.name+"not pinned", `,"spec_envelope":`+envelope)
			if said.Len() != 0 {
				t.Errorf("from the wire, not pinned, the log says %q; want nothing", &said)
			}
		})
	}

	// Of a revoked policy the gate itself says why, whatever its form.
	for hash, env := range map[string]plane.Envelope{oneHash: one, twoHash: two} {
		t.Run("revoked, "+hash, func(t *testing.T) {
			laidIn(t, dir, hash, env)
			if _, err := ts.specs.Revoke(ts.key.signAs(t, plane.RevocationPayloadType, plane.RevocationPayload{Revoke: hash, Ref: "why"})); err != nil {
				t.Fatal(err)
			}
			said.Reset()
			if resp := ts.declareUnder(hash, "revoked "+hash, ""); resp.Reason != "revoked:why" || said.Len() != 0 {
				t.Errorf("reason %q, and the log says %q; want revoked:why and nothing", resp.Reason, &said)
			}
		})
	}
}
