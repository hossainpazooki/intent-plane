package gate

// What a grant is bound to (CONTRACT.md §2.3, §4.2 step 4.5; §5.4 claim 24).

import (
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/core/internal/durable"
	"github.com/hossainpazooki/intent-plane/core/internal/idempotency"
	"github.com/hossainpazooki/intent-plane/core/internal/intent"
	"github.com/hossainpazooki/intent-plane/core/internal/scoring"
)

func boundOf(recs []durable.Record) []durable.Record {
	var out []durable.Record
	for _, r := range recs {
		if r.Type == "BOUND" {
			out = append(out, r)
		}
	}
	return out
}

// unitIntent is a grant's intent with every name a grant can be bound to.
func unitIntent(seed string) intent.Intent {
	digest := strings.Repeat("ab", 32)
	i := mkIntent(seed, "per-actor:run-1:release:"+digest, strings.Repeat("11", 32), crit("alpha", intent.Stable))
	i.ActionDigest = digest
	i.Resolution = intent.Resolution{
		Attested: true, Source: "store", KeyID: "approver",
		Unit: "desk-one", UnitVersion: 2, UnitRecord: strings.Repeat("22", 32), OwnerKeyID: "owner",
		TrustRoot: testRoot,
	}
	return i
}

func TestBoundStandsBetweenTheReservationAndTheGrant(t *testing.T) {
	feed := openFeed(t)
	g := New(newScorer(), feed, idempotency.NewStore())
	i := unitIntent("seed-bound")
	r := mustAuthorize(t, g, i)

	recs := feed.ByIntent(i.ID())
	tail := recs[len(recs)-3:]
	if tail[0].Type != "IDEMPOTENCY_RESERVED" || tail[1].Type != "BOUND" || tail[2].Type != "ACHIEVED" {
		t.Fatalf("the grant ends in %s, %s, %s", tail[0].Type, tail[1].Type, tail[2].Type)
	}
	want := `{"binding_version":2,"intent_spec_hash":"` + strings.Repeat("11", 32) +
		`","rule_artifact_hash":"rule-` + strings.Repeat("11", 32) +
		`","approving_keyid":"approver","unit":"desk-one","unit_version":2,"unit_record":"` + strings.Repeat("22", 32) +
		`","owner_keyid":"owner","action_digest":"` + strings.Repeat("ab", 32) +
		`","trust_root":"` + strings.Repeat("33", 32) + `","scorer_says_given":[["alpha","unsaid",""]]}`
	if tail[1].Detail != want {
		t.Fatalf("BOUND holds\n%s\nwant\n%s", tail[1].Detail, want)
	}
	if n := len(boundOf(recs)); n != 1 {
		t.Fatalf("%d BOUND records, want 1", n)
	}
	assertTerminalHash(t, feed, i.ID(), "ACHIEVED", r) // the hash covers the text
}

func TestBoundWritesWhatDoesNotApplyAsEmpty(t *testing.T) {
	feed := openFeed(t)
	g := New(newScorer(), feed, idempotency.NewStore())
	i := mkIntent("seed-plain", "key-plain", "hash-plain", crit("alpha", intent.Stable))
	i.RuleArtifactHash = ""
	mustAuthorize(t, g, i)
	want := `{"binding_version":2,"intent_spec_hash":"hash-plain","rule_artifact_hash":"","approving_keyid":"test-key",` +
		`"unit":"","unit_version":0,"unit_record":"","owner_keyid":"","action_digest":"",` +
		`"trust_root":"` + testRoot + `","scorer_says_given":[["alpha","unsaid",""]]}`
	if got := boundOf(feed.ByIntent(i.ID())); len(got) != 1 || got[0].Detail != want {
		t.Fatalf("BOUND records %+v\nwant one that holds\n%s", got, want)
	}
}

func TestNothingIsBoundWithoutAGrant(t *testing.T) {
	feed := openFeed(t)
	fs := newScorer()
	fs.Results[scoring.ScoreKey{Criterion: "fail-alpha", Phase: intent.Declaration}] = scoring.Fail
	fs.Results[scoring.ScoreKey{Criterion: "drift-gamma", Phase: intent.Dispatch}] = scoring.Fail
	g := New(fs, feed, idempotency.NewStore())
	mustAuthorize(t, g, mkIntent("first", "taken", "h", crit("alpha", intent.Stable)))

	shadow := unitIntent("shadow")
	shadow.Spec.Posture = intent.PostureShadow
	revoked := unitIntent("revoked")
	revoked.Resolution = intent.Resolution{RevokedRef: "why"}
	for _, i := range []intent.Intent{
		shadow, revoked,
		mkIntent("failed", "k1", "h", crit("fail-alpha", intent.Stable)),
		mkIntent("drift", "k2", "h", crit("drift-gamma", intent.Volatile)),
		mkIntent("collide", "taken", "h", crit("alpha", intent.Stable)),
		mkIntent("thin", "k3", "h"),
	} {
		r := mustAuthorize(t, g, i)
		if n := len(boundOf(feed.ByIntent(i.ID()))); r.Terminal == "ACHIEVED" || n != 0 {
			t.Errorf("%s ended %s with %d BOUND records, want none and no grant", i.EpisodeSeed, r.Terminal, n)
		}
	}
}
