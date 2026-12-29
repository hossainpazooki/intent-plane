package main

import (
	"encoding/json"
	"testing"

	"github.com/hossainpazooki/intent-plane/core/internal/lifecycle"
	"github.com/hossainpazooki/intent-plane/plane"
)

// A revocation signed without a reason is still a revocation, and the record
// says so (CONTRACT.md §2.6). It was refused as unattested-spec, which hid that
// the specification had been revoked.
func TestARevocationWithoutAReasonIsRecordedAsRevoked(t *testing.T) {
	for name, ref := range map[string]string{"empty": "", "spaces": "  "} {
		t.Run(name, func(t *testing.T) {
			ts := boot(t, t.TempDir())
			hash := ts.attestVolatileAlpha()
			payload, err := json.Marshal(plane.RevocationPayload{Revoke: hash, Ref: ref})
			if err != nil {
				t.Fatal(err)
			}
			env, err := ts.key.sign(plane.RevocationPayloadType, payload)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ts.specs.Revoke(env); err != nil {
				t.Fatal(err)
			}
			resp := ts.postIntent(intentBodyNoForce("seed-unnamed", "key-unnamed", hash))
			if resp.Terminal != string(lifecycle.Failed) || resp.Reason != "revoked:no-reason-given" {
				t.Fatalf("%q %q, want FAILED revoked:no-reason-given", resp.Terminal, resp.Reason)
			}
		})
	}
}
