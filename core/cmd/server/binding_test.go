package main

// The action's digest and what a grant is bound to, over the server
// (CONTRACT.md §2.2, §2.3; §5.4 claim 24).

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/core/internal/lifecycle"
	"github.com/hossainpazooki/intent-plane/core/internal/scoring"
	"github.com/hossainpazooki/intent-plane/plane"
)

// passScorer answers PASS and keeps every request it gets.
func passScorer(t *testing.T) (url string, got *[]scoring.EvalRequest) {
	t.Helper()
	got = &[]scoring.EvalRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req scoring.EvalRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("scorer request: %v", err)
		}
		*got = append(*got, req)
		_, _ = w.Write([]byte(`{"result":"PASS"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, got
}

func digestBody(seed, key, specHash, digest string) string {
	return fmt.Sprintf(`{"episode_seed":%q,"idempotency_key":%q,"action_digest":%q,"intent_spec_hash":%q,"spec":{"idempotency_scope":"s"}}`,
		seed, key, digest, specHash)
}

func TestActionDigestThatDoesNotFitIs400(t *testing.T) {
	url, asked := passScorer(t)
	t.Setenv("INTENT_SCORER_URL", url)
	ts := boot(t, t.TempDir())
	hash := ts.attestVolatileAlpha()
	digest, other := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	key := "s:run:tool:" + digest

	for name, c := range map[string]struct{ key, digest string }{
		"another action's digest":         {key, other},
		"a key that names no digest":      {"s:run:tool:1", digest},
		"the digest without its colon":    {"s:run:tool" + digest, digest},
		"the digest before the key's end": {key + ":2", digest},
		"upper case":                      {"s:run:tool:" + strings.ToUpper(digest), strings.ToUpper(digest)},
		"too short":                       {"s:run:tool:abab", "abab"},
		"too long":                        {key + "ab", digest + "ab"},
		"not hex":                         {"s:run:tool:" + strings.Repeat("xy", 32), strings.Repeat("xy", 32)},
		"a line end after it":             {key + "\n", digest + "\n"},
	} {
		if rr := ts.do(http.MethodPost, "/v2/intents", digestBody("seed", c.key, hash, c.digest)); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", name, rr.Code, rr.Body)
		}
	}
	for _, value := range []string{`""`, "null", "7", `["` + digest + `"]`} {
		body := strings.Replace(digestBody("seed", key, hash, digest), `"action_digest":"`+digest+`"`, `"action_digest":`+value, 1)
		if rr := ts.do(http.MethodPost, "/v2/intents", body); rr.Code != http.StatusBadRequest {
			t.Errorf("the digest %s: status %d, want 400 (%s)", value, rr.Code, rr.Body)
		}
	}
	good := digestBody("seed", key, hash, digest)
	for _, twice := range []string{`"idempotency_key":null`, `"idempotency_key":"` + key + `"`, `"action_digest":"` + digest + `"`, `"ACTION_Digest":"` + other + `"`,
		`"epi\u0073ode_seed":"s"`, `"epi\u017fode_seed":"s"`, `"idempotency_\u212aey":"x"`, `"spec":{"idempotency_scope":"t"}`} {
		for _, body := range []string{good[:len(good)-1] + "," + twice + "}", "{" + twice + "," + good[1:]} {
			if rr := ts.do(http.MethodPost, "/v2/intents", body); rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "stands twice") {
				t.Errorf("%s: status %d, want 400 (%s)", body, rr.Code, rr.Body)
			}
		}
	}
	if n := len(ts.getEvents("").Events); n != 0 || len(*asked) != 0 {
		t.Fatalf("after the 400s: %d records in the feed and %d questions to the scorer, want none", n, len(*asked))
	}

	// Neither the seed nor the key was spent.
	resp := ts.postIntent(digestBody("seed", key, hash, digest))
	if resp.Terminal != string(lifecycle.Achieved) {
		t.Fatalf("the fitting digest: %q %q", resp.Terminal, resp.Reason)
	}
	if len(*asked) != 2 || (*asked)[0].Phase != "declaration" || (*asked)[1].Phase != "dispatch" {
		t.Fatalf("the scorer was asked %+v, want once at declaration and once at the edge", *asked)
	}
	for _, q := range *asked {
		if q.ActionDigest != digest {
			t.Errorf("at %s the scorer was given the digest %q", q.Phase, q.ActionDigest)
		}
	}
}

func boundDetail(t *testing.T, ts *testServer, seed string) string {
	t.Helper()
	var out intentEventsResponse
	rr := ts.do(http.MethodGet, "/v2/intents/"+intentID(seed)+"/events", "")
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, e := range out.Events {
		if e.Type == "BOUND" {
			return e.Detail
		}
	}
	t.Fatalf("no BOUND record for %s: %+v", seed, out.Events)
	return ""
}

// sayingScorer answers PASS and sends for action_given the JSON value that said
// has for the criterion and the phase, or no such member where that is empty.
func sayingScorer(t *testing.T, said map[string]string) (url string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req scoring.EvalRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("scorer request: %v", err)
		}
		member := ""
		if value := said[req.Criterion+" "+req.Phase]; value != "" {
			member = `,"action_given":` + value
		}
		_, _ = fmt.Fprintf(w, `{"result":"PASS","basis":"a test"%s}`, member)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// The approver and the owner are two keys, so that one cannot stand for the
// other unseen.
func TestBoundOverTheServer(t *testing.T) {
	url := sayingScorer(t, map[string]string{
		"size, in rows declaration": `"yes"`, "desk open declaration": `"no"`, "desk open dispatch": `"yes"`, "quiet declaration": "null", "quiet dispatch": "",
	})
	t.Setenv("INTENT_SCORER_URL", url)
	dir := t.TempDir()
	ts := boot(t, dir)
	owner, err := testKeygen(filepath.Join(dir, "owner.key.json"))
	if err != nil {
		t.Fatal(err)
	}
	// A file as an operator leaves it: its white space is a part of the digest.
	rootFile := []byte("{ \"keys\":\t{\n  \"" + ts.key.KeyID + `": "` + ts.key.Public + "\",\n  \"" + owner.KeyID + `": "` + owner.Public + "\"}\n}\n\n")
	root, err := plane.ParseTrustRoot(rootFile)
	if err != nil {
		t.Fatal(err)
	}
	if ts.specs, err = plane.OpenStore(filepath.Join(dir, "specs"), root); err != nil {
		t.Fatal(err)
	}
	ts.mux = newMux(ts.feed, ts.istore, scorerFromEnv(), ts.specs, false)

	criteria := []plane.CriterionSpec{{Name: "size, in rows", Threshold: 1, Volatility: "stable"},
		{Name: "desk open", Threshold: 1, Volatility: "volatile"}, {Name: "quiet", Threshold: 1, Volatility: "volatile"}}
	words := `[["size, in rows","yes",""],["desk open","no","yes"],["quiet","unsaid","unsaid"]]`
	plain := ts.attest(plane.SpecPayload{Criteria: criteria})
	inUnit := ts.attest(plane.SpecPayload{Criteria: criteria, Unit: &plane.UnitRef{Name: "desk-1", Version: 3}})
	address, err := ts.specs.PublishRecord(owner.signAs(t, plane.UnitRecordPayloadType, plane.UnitRecordPayload{
		RecordVersion: 1, Unit: "desk-1", Version: 3, OwnerKeyID: owner.KeyID, Specs: []string{inUnit}, Statement: json.RawMessage(`{}`)}))
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("ab", 32)

	text := func(hash, rest, digest string) string {
		return `{"binding_version":2,"intent_spec_hash":"` + hash + `","rule_artifact_hash":"","approving_keyid":"` + ts.key.KeyID + `",` + rest + `,"action_digest":"` + digest +
			`","trust_root":"` + fmt.Sprintf("%x", sha256.Sum256(rootFile)) + `","scorer_says_given":` + words + `}`
	}
	noUnit := `"unit":"","unit_version":0,"unit_record":"","owner_keyid":""`

	ts.postIntent(digestBody("plain", "k:"+digest, plain, digest))
	if got, want := boundDetail(t, ts, "plain"), text(plain, noUnit, digest); got != want {
		t.Errorf("a plain specification is bound to\n%s\nwant\n%s", got, want)
	}

	ts.postIntent(digestBody("unit", "k2:"+digest, inUnit, digest))
	want := text(inUnit, `"unit":"desk-1","unit_version":3,"unit_record":"`+address+`","owner_keyid":"`+owner.KeyID+`"`, digest)
	if got := boundDetail(t, ts, "unit"); got != want {
		t.Errorf("a unit specification is bound to\n%s\nwant\n%s", got, want)
	}

	// The wire path: the envelope comes with the declaration, the pin is in the store.
	p := plane.SpecPayload{SpecVersion: 1, ActionClass: "sample-action", Posture: plane.PostureEnforce, Criteria: criteria,
		NamedUnknowns: []plane.NamedUnknown{{}}}
	wire := ts.attest(p)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	env, _, err := ts.key.Attest(raw)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	removeStored(t, dir, wire)
	ts.postIntent(fmt.Sprintf(`{"episode_seed":"wire","idempotency_key":"k3","intent_spec_hash":%q,"spec":{"idempotency_scope":"s"},"spec_envelope":%s}`, wire, envelope))
	if got, want := boundDetail(t, ts, "wire"), text(wire, noUnit, ""); got != want {
		t.Errorf("a specification from the wire is bound to\n%s\nwant\n%s", got, want)
	}
}

// removeStored takes a published envelope out of the store and leaves its pin.
func removeStored(t *testing.T, dir, hash string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, "specs", hash+".env.json")); err != nil {
		t.Fatal(err)
	}
}
