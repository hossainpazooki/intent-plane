package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/hossainpazooki/intent-plane/core/internal/lifecycle"
)

// A tombstone the gate cannot read refuses, at declaration and at the dispatch
// edge (CONTRACT.md §2.6), and reserves no key: the same key is granted once
// the file is gone.
func TestATombstoneTheGateCannotReadRefuses(t *testing.T) {
	const reason = "revoked:unreadable-tombstone"
	calls := 0
	var onDispatch func()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct {
			Phase string `json:"phase"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Phase == "dispatch" && onDispatch != nil {
			onDispatch()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"PASS","basis":"test scorer"}`))
	}))
	defer srv.Close()
	t.Setenv("INTENT_SCORER_URL", srv.URL)
	dir := t.TempDir()
	ts := boot(t, dir)
	hash := ts.attestVolatileAlpha()
	file := filepath.Join(dir, "specs", hash+".revoked.json")
	tear := func() {
		if err := os.WriteFile(file, []byte(`{"payloadType"`), 0o644); err != nil {
			t.Error(err)
		}
	}

	tear()
	resp := ts.postIntent(intentBodyNoForce("seed-torn-1", "key-torn", hash))
	if resp.Terminal != string(lifecycle.Failed) || resp.Reason != reason || calls != 0 {
		t.Fatalf("at declaration: %q %q after %d scorer calls, want FAILED %s and none", resp.Terminal, resp.Reason, calls, reason)
	}

	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	onDispatch = tear
	resp = ts.postIntent(intentBodyNoForce("seed-torn-2", "key-torn", hash))
	if resp.Terminal != string(lifecycle.FailedAtDispatch) || resp.Reason != reason {
		t.Fatalf("at the edge: %q %q, want FAILED_AT_DISPATCH %s", resp.Terminal, resp.Reason, reason)
	}
	if ach := ts.getEvents("?type=ACHIEVED"); len(ach.Events) != 0 {
		t.Fatalf("granted: %+v", ach.Events)
	}

	onDispatch = nil
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	resp = ts.postIntent(intentBodyNoForce("seed-torn-3", "key-torn", hash))
	if resp.Terminal != string(lifecycle.Achieved) {
		t.Fatalf("with the same key afterwards: %q %q, want ACHIEVED", resp.Terminal, resp.Reason)
	}
}
