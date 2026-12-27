package durable

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func declared(id string) Record { return Record{IntentID: id, Type: "DECLARED", Detail: id} }

// TestAnIntentIsDeclaredOnce (CONTRACT.md §2.3): the second DECLARED record of
// an intent id is refused and leaves the file as it was, in the same process
// and after a restart; everything else is appended as before.
func TestAnIntentIsDeclaredOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	s := mustOpen(t, dir)
	mustAppend(t, s, declared("a"))
	mustAppend(t, s, Record{IntentID: "a", IntentSeq: 1, Type: "SCORED", Detail: "alpha:PASS"})

	refused := func(s *Store) {
		t.Helper()
		before, _ := os.ReadFile(path)
		if _, err := s.Append(declared("a")); !errors.Is(err, ErrDeclaredBefore) {
			t.Fatalf("second declaration: err = %v, want ErrDeclaredBefore", err)
		}
		if after, _ := os.ReadFile(path); string(after) != string(before) {
			t.Fatal("a refused declaration wrote to the feed")
		}
	}
	refused(s)
	if got := mustAppend(t, s, declared("b")); got.GlobalSeq != 3 {
		t.Fatalf("another intent got seq %d, want 3: a refusal took a number", got.GlobalSeq)
	}
	_ = s.Close()

	s = mustOpen(t, dir)
	defer s.Close()
	refused(s)
}

// TestTwoDeclarationsAtOnceWriteOne: the check and the write are one step.
func TestTwoDeclarationsAtOnceWriteOne(t *testing.T) {
	s := mustOpen(t, t.TempDir())
	defer s.Close()
	const callers = 16
	errs := make([]error, callers)
	var ready, wg sync.WaitGroup
	start := make(chan struct{})
	for n := 0; n < callers; n++ {
		ready.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready.Done()
			<-start
			_, errs[n] = s.Append(declared("a"))
		}()
	}
	ready.Wait()
	close(start)
	wg.Wait()
	written := 0
	for _, err := range errs {
		if err == nil {
			written++
		} else if !errors.Is(err, ErrDeclaredBefore) {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if written != 1 || len(s.ByIntent("a")) != 1 {
		t.Fatalf("%d of %d declarations were written, want 1", written, callers)
	}
}

// TestAFailedFirstWriteSpendsTheSeed: a write that answers an error may still
// have reached the file, so the id counts as declared while this process runs.
func TestAFailedFirstWriteSpendsTheSeed(t *testing.T) {
	dir := t.TempDir()
	s := mustOpen(t, dir)
	_ = s.f.Close()
	if _, err := s.Append(declared("a")); err == nil || errors.Is(err, ErrDeclaredBefore) {
		t.Fatalf("append to a closed file: err = %v, want a write error", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	s.f = f
	defer s.Close()
	if _, err := s.Append(declared("a")); !errors.Is(err, ErrDeclaredBefore) {
		t.Fatalf("same id after a failed write: err = %v, want ErrDeclaredBefore", err)
	}
}

// TestAFeedThatHoldsARepeatStillOpens: a feed written before the rule keeps
// both runs of a repeated id and reads as it did.
func TestAFeedThatHoldsARepeatStillOpens(t *testing.T) {
	dir := t.TempDir()
	old := `{"seq":1,"intent_seq":0,"intent_id":"a","type":"DECLARED","detail":"a"}` + "\n" +
		`{"seq":2,"intent_seq":0,"intent_id":"a","type":"DECLARED","detail":"a"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	s := mustOpen(t, dir)
	defer s.Close()
	if got := s.ByIntent("a"); len(got) != 2 {
		t.Fatalf("the old feed reads %d records of the id, want 2", len(got))
	}
	if got := mustAppend(t, s, declared("b")); got.GlobalSeq != 3 {
		t.Fatalf("next seq = %d, want 3", got.GlobalSeq)
	}
}
