package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hossainpazooki/intent-plane/core/internal/lifecycle"
)

// One declaration per episode seed (CONTRACT.md §2.2), over the wire.

// countingScorer answers PASS and counts what it is asked.
func countingScorer(t *testing.T) *atomic.Int64 {
	t.Helper()
	asked := new(atomic.Int64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"PASS","basis":"test scorer"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("INTENT_SCORER_URL", srv.URL)
	return asked
}

func (ts *testServer) wantDeclaredBefore(body string) {
	ts.t.Helper()
	before := len(ts.getEvents("?since=0").Events)
	rr := ts.do("POST", "/v2/intents", body)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "episode seed was declared before") {
		ts.t.Fatalf("status %d body %q, want a 400 that names the episode seed", rr.Code, rr.Body.String())
	}
	if after := len(ts.getEvents("?since=0").Events); after != before {
		ts.t.Fatalf("a refused declaration wrote %d records", after-before)
	}
}

func TestASeedIsDeclaredOnceOverWire(t *testing.T) {
	asked := countingScorer(t)
	dir := t.TempDir()
	ts := boot(t, dir)
	hash := ts.attestVolatileAlpha()

	if got := ts.postIntent(intentBodyNoForce("seed-1", "key-1", hash)); got.Terminal != string(lifecycle.Achieved) {
		t.Fatalf("first declaration: %+v, want ACHIEVED", got)
	}
	scored := asked.Load()
	// Same key or another one: the seed decides.
	ts.wantDeclaredBefore(intentBodyNoForce("seed-1", "key-1", hash))
	ts.wantDeclaredBefore(intentBodyNoForce("seed-1", "key-2", hash))
	if asked.Load() != scored {
		t.Fatal("a refused declaration was scored")
	}
	// It reserved nothing: the key it carried is free for a new seed.
	if got := ts.postIntent(intentBodyNoForce("seed-2", "key-2", hash)); got.Terminal != string(lifecycle.Achieved) {
		t.Fatalf("key-2 under a new seed: %+v, want ACHIEVED", got)
	}

	ts.close() // simulated process exit
	ts = boot(t, dir)
	ts.wantDeclaredBefore(intentBodyNoForce("seed-1", "key-3", hash))
}

func TestARefusedIntentIsDeclaredAgainUnderANewSeed(t *testing.T) {
	countingScorer(t)
	ts := boot(t, t.TempDir())
	unattested := strings.Repeat("1", 64)
	if got := ts.postIntent(intentBodyNoForce("seed-1", "key-1", unattested)); got.Terminal != string(lifecycle.Failed) {
		t.Fatalf("unattested declaration: %+v, want FAILED", got)
	}
	hash := ts.attestVolatileAlpha()
	ts.wantDeclaredBefore(intentBodyNoForce("seed-1", "key-1", hash))
	if got := ts.postIntent(intentBodyNoForce("seed-2", "key-1", hash)); got.Terminal != string(lifecycle.Achieved) {
		t.Fatalf("a new seed for the same action: %+v, want ACHIEVED", got)
	}
}

func TestTwoDeclarationsOfOneSeedAtOnceRunOne(t *testing.T) {
	countingScorer(t)
	ts := boot(t, t.TempDir())
	hash := ts.attestVolatileAlpha()
	const callers = 8
	codes := make([]int, callers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for n := 0; n < callers; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			// A key each, so that the key cannot be what refuses.
			codes[n] = ts.do("POST", "/v2/intents", intentBodyNoForce("seed-1", "key-"+string(rune('a'+n)), hash)).Code
		}()
	}
	close(start)
	wg.Wait()
	count := map[int]int{}
	for _, code := range codes {
		count[code]++
	}
	if count[http.StatusOK] != 1 || count[http.StatusBadRequest] != callers-1 {
		t.Fatalf("status codes %v, want one 200 and %d 400s", count, callers-1)
	}
	if ach := ts.getEvents("?type=ACHIEVED"); len(ach.Events) != 1 {
		t.Fatalf("%d ACHIEVED records, want 1", len(ach.Events))
	}
}
