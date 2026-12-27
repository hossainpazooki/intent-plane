package declarant

import (
	"context"
	"testing"
)

// TestDeclare400IsNotFollowedByAFeedRead: a seed that was declared before is a
// 400 (CONTRACT.md §2.2), and the feed holds the first declaration's ACHIEVED
// under the same intent id. Read, it would authorize a call that was refused.
func TestDeclare400IsNotFollowedByAFeedRead(t *testing.T) {
	id := IntentID("golden-episode")
	feed := `{"intent_id":"` + id + `","events":[` +
		`{"seq":1,"intent_seq":0,"intent_id":"` + id + `","type":"DECLARED","detail":"` + id + `"},` +
		`{"seq":2,"intent_seq":1,"intent_id":"` + id + `","type":"ACHIEVED","detail":"` + id + `","idempotency_key":"k","intent_spec_hash":"h","trajectory_hash":"th"}]}`
	srv, calls := gateStub(t, 400, "bad request: this episode seed was declared before", 200, feed)
	res, err := (&Client{BaseURL: srv.URL}).Declare(context.Background(), goldenRequest())
	if err != nil {
		t.Fatal(err)
	}
	if res.Class != SDKBug || res.FeedConsulted || res.Terminal != nil {
		t.Fatalf("a refused declaration was answered from the feed: %+v", res)
	}
	if len(*calls) != 1 || (*calls)[0] != "POST /v2/intents" {
		t.Fatalf("calls = %v, want the declaration alone", *calls)
	}
}
