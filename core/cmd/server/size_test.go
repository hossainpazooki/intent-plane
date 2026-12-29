package main

// The size of a declaration (CONTRACT.md §2.2).

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// sizedBody is a declaration of exactly size bytes.
func sizedBody(t *testing.T, seed, key, specHash string, size int) string {
	t.Helper()
	body := fmt.Sprintf(`{"episode_seed":%q,"idempotency_key":%q,"intent_spec_hash":%q,"spec":{"idempotency_scope":"s"},"rule_artifact_hash":""}`, seed, key, specHash)
	body = strings.Replace(body, `hash":""`, `hash":"`+strings.Repeat("a", size-len(body))+`"`, 1)
	if len(body) != size {
		t.Fatalf("%d bytes, want %d", len(body), size)
	}
	return body
}

func TestADeclarationThatIsTooLargeIs400(t *testing.T) {
	url, asked := passScorer(t)
	t.Setenv("INTENT_SCORER_URL", url)
	ts := boot(t, t.TempDir())
	hash := ts.attestVolatileAlpha()

	rr := ts.do(http.MethodPost, "/v2/intents", sizedBody(t, "seed", "key", hash, 1<<20+1))
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "1048576") {
		t.Fatalf("one byte too many: status %d (%s), want a 400 that names the limit", rr.Code, rr.Body)
	}
	if n := len(ts.getEvents("").Events); n != 0 || len(*asked) != 0 {
		t.Fatalf("after the 400: %d records in the feed and %d questions to the scorer, want none", n, len(*asked))
	}
	// Neither the seed nor the key was spent, and the limit itself is allowed.
	if resp := ts.postIntent(sizedBody(t, "seed", "key", hash, 1<<20)); resp.Terminal != "ACHIEVED" {
		t.Fatalf("exactly the limit: %q %q", resp.Terminal, resp.Reason)
	}
}

// A client that sends all of its body before it reads has to get the 400: a
// server that stops reading closes the connection under it.
func TestADeclarationThatIsTooLargeIsReadToItsEnd(t *testing.T) {
	ts := boot(t, t.TempDir())
	const size = 24 << 20 // more than the buffers between the two hold
	body := sizedBody(t, "seed", "key", ts.attestVolatileAlpha(), size)
	rest := strings.NewReader(body)
	if _, err := readDeclaration(rest); err == nil || rest.Len() != 0 {
		t.Fatalf("%v, with %d bytes not read", err, rest.Len())
	}

	srv := httptest.NewServer(ts.mux)
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(conn, "POST /v2/intents HTTP/1.1\r\nHost: gate\r\nContent-Length: %d\r\n\r\n", size); err != nil {
		t.Fatal(err)
	}
	const part = 1 << 20
	for sent := 0; sent < size; sent += part {
		if _, err := conn.Write([]byte(body[sent : sent+part])); err != nil {
			t.Fatalf("after %d of %d bytes: %v", sent, size, err)
		}
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	defer resp.Body.Close()
	why, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(why), "1048576") {
		t.Fatalf("status %d (%s, %v), want a 400 that names the limit", resp.StatusCode, why, err)
	}
}
