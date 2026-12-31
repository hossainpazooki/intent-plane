package main

// A used key stays used (CONTRACT.md §7.2; §5.4 claim 28), with the real stores and
// the real handlers. The gate keeps its keys in idempotency.jsonl, "the list" here,
// and in the feed. Losses of power, damage, cuts and copies come over the two files
// in every order, with starts of the gate in between.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hossainpazooki/intent-plane/core/internal/durable"
	"github.com/hossainpazooki/intent-plane/core/internal/idempotency"
	"github.com/hossainpazooki/intent-plane/core/internal/intent"
	"github.com/hossainpazooki/intent-plane/core/internal/lifecycle"
	"github.com/hossainpazooki/intent-plane/core/internal/scoring"
	"github.com/hossainpazooki/intent-plane/plane"
)

// twoFiles are the bytes of the list and of the feed. A nil one is missing.
type twoFiles struct{ list, feed []byte }

// anOrder is what happened so far, and what it left.
type anOrder struct {
	twoFiles
	events   []string
	saved    *twoFiles // the backup that was taken
	answered []string  // the keys of the approvals that a declarant was told of
	made     int       // declarations so far; each has a seed and a key of its own
	faults   int       // of the files, a loss of power is none
	nul      bool      // a loss of power left NUL bytes in the list
	down     bool      // the gate was not started after the last event
}

func (o anOrder) String() string { return strings.Join(o.events, " > ") }

// --- a reader of the test's own ---

// smallLetters writes the letters of a name as §9.1 folds them.
var smallLetters = strings.NewReplacer("\u017f", "s", "\u212a", "k")

// written is a line of the list as the gate writes one, whatever its two texts are.
var written = regexp.MustCompile(`(?s)^\{"key":"(?:[^"\\]|\\.)*","id":"(?:[^"\\]|\\.)*"\}$`)

// begun says whether something behind the line makes it one of these.
func begun(line string) bool {
	const form = `{"key":"","id":""}`
	for n := range form {
		if written.MatchString(line+form[n:]) || written.MatchString(line+"n"+form[n:]) { // or within an escape
			return true
		}
	}
	return false
}

// readLine gives the texts that a line shows under each of the names, up to where
// it ends or is damaged, and whether it is one whole object or the beginning of a
// line of the list.
func readLine(line string, names ...string) (texts map[string][]string, whole, piece bool) {
	texts = map[string][]string{}
	if !strings.HasPrefix(line, "{") {
		return texts, false, false
	}
	whole = json.Valid([]byte(line))
	piece = !whole && begun(line) && json.NewDecoder(strings.NewReader(line)).Decode(new(any)) == io.ErrUnexpectedEOF
	dec := json.NewDecoder(strings.NewReader(line))
	_, _ = dec.Token() // the brace
	for {
		member, err := dec.Token()
		name, isName := member.(string)
		if err != nil || !isName {
			return texts, whole, piece
		}
		var value any
		if dec.Decode(&value) != nil {
			return texts, whole, piece
		}
		name = strings.ToLower(smallLetters.Replace(name))
		if text, ok := value.(string); ok && text != "" && slices.Contains(names, name) {
			texts[name] = append(texts[name], text)
		}
	}
}

// readList gives the keys that a list still shows, and the list without the lines
// that stop a start: neither whole with a key nor the beginning of a line.
func readList(list []byte) (keys []string, cleared []byte, stops int) {
	var left []string
	for _, line := range strings.Split(string(list), "\n") {
		texts, whole, piece := readLine(line, "key")
		shown := texts["key"]
		keys = append(keys, shown...)
		if strings.Trim(line, " \t\r") == "" || piece || whole && len(shown) > 0 {
			left = append(left, line)
		} else {
			stops++
		}
	}
	return keys, []byte(strings.Join(left, "\n")), stops
}

// readFeed gives the keys that a feed still shows, and how many of its lines are
// whole records and how many are something else.
func readFeed(feed []byte) (keys []string, records, others int) {
	for _, line := range strings.Split(string(feed), "\n") {
		if line == "" {
			continue
		}
		texts, whole, _ := readLine(line, "type", "detail", "idempotency_key")
		if whole {
			records++
		} else {
			others++
		}
		if slices.Contains(texts["type"], "IDEMPOTENCY_RESERVED") {
			keys = append(keys, texts["detail"]...)
		}
		if slices.Contains(texts["type"], "ACHIEVED") {
			keys = append(keys, texts["idempotency_key"]...)
		}
	}
	return keys, records, others
}

// --- the gate over the two files ---

// aGate starts gates over files that the test lays into one folder.
type aGate struct {
	dir    string
	specs  *plane.Store
	live   scoring.Scorer
	hash   string // an enforced specification with one criterion
	starts *atomic.Int64

	mux    *http.ServeMux
	feed   *durable.Store
	istore *idempotency.Store
}

// start does what main does: it opens the feed, then the list, and then it serves.
// The error is the one that keeps main from it.
func (g *aGate) start(f twoFiles) error {
	for name, text := range map[string][]byte{"idempotency.jsonl": f.list, "events.jsonl": f.feed} {
		path, err := filepath.Join(g.dir, name), error(nil)
		if text != nil {
			err = os.WriteFile(path, text, 0o644)
		} else if err = os.Remove(path); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			panic(err)
		}
	}
	g.starts.Add(1)
	var err error
	if g.feed, err = durable.Open(g.dir); err != nil {
		return err
	}
	if g.istore, err = idempotency.OpenStore(g.dir); err != nil {
		_ = g.feed.Close()
		return err
	}
	g.mux = newMux(g.feed, g.istore, g.live, g.specs, true)
	return nil
}

func (g *aGate) stop() {
	_ = g.feed.Close()
	_ = g.istore.Close()
}

// files are the bytes as they stand in the folder now.
func (g *aGate) files() (f twoFiles) {
	for name, text := range map[string]*[]byte{"idempotency.jsonl": &f.list, "events.jsonl": &f.feed} {
		raw, err := os.ReadFile(filepath.Join(g.dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			panic(err)
		}
		*text = raw
	}
	return f
}

// declare sends one declaration through the handlers.
func (g *aGate) declare(seed, key, score string) (string, error) {
	rr := httptest.NewRecorder()
	g.mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v2/intents", strings.NewReader(intentBody(seed, key, g.hash, score, score))))
	var resp intentResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); rr.Code != http.StatusOK || err != nil {
		return "", fmt.Errorf("status %d: %s", rr.Code, rr.Body)
	}
	return resp.Terminal + " " + resp.Reason, nil
}

// --- the events ---

// Each event has more than one form, and a place in a line that it takes from the
// random numbers of its order: the same ones in every run.

// atWork are the events while the gate runs: a declaration, and how far it came.
var atWork = []string{
	"an approval", "a refusal",
	"power lost, the list broke off", "power lost, only the list's line end missing",
	"power lost, the feed broke off", "power lost, both broke off", "power lost, NUL bytes in the list",
}

// work runs one of them. Its bytes are those that the gate wrote, cut where the
// power was lost.
func (g *aGate) work(o *anOrder, event string, r *rand.Rand) error {
	if err := g.start(o.twoFiles); err != nil {
		return fmt.Errorf("the gate stops though it went on over the same files before: %w", err)
	}
	defer g.stop()
	before := g.files()
	o.made++
	seed, key := fmt.Sprintf("seed-%d", o.made), fmt.Sprintf("rel-%d", o.made)
	score, want := "PASS", string(lifecycle.Achieved)+" "
	if event == "a refusal" {
		score, want = "FAIL", string(lifecycle.Failed)+" alpha"
	}
	if got, err := g.declare(seed, key, score); err != nil || got != want {
		return fmt.Errorf("a declaration with a new key gives %q (%v), want %q", got, err, want)
	}
	o.twoFiles = g.files()
	if event == "a refusal" {
		return nil
	}
	if event == "an approval" {
		o.answered = append(slices.Clone(o.answered), key)
		return nil
	}

	line, listOnly := bytes.CutPrefix(o.list, before.list)
	records, feedOnly := bytes.CutPrefix(o.feed, before.feed)
	if !listOnly || !feedOnly || len(line) < 3 || len(records) < 3 {
		return errors.New("an approval did not only add to the two files")
	}
	reserved := bytes.LastIndexByte(records[:bytes.Index(records, []byte(`"IDEMPOTENCY_RESERVED"`))], '\n') + 1
	scored := slices.Concat(before.feed, records[:reserved]) // the list is synced before the reservation's record
	cut := 1 + r.IntN(len(line)-2)                           // at least one byte is there, and one is missing beside the line end
	switch event {
	case "power lost, the list broke off":
		o.twoFiles = twoFiles{slices.Concat(before.list, line[:cut]), scored}
	case "power lost, only the list's line end missing":
		o.twoFiles = twoFiles{slices.Concat(before.list, line[:len(line)-1]), scored}
	case "power lost, both broke off": // the feed at the first record of another declaration
		first := bytes.IndexByte(records[1:], '\n') // from the second byte: the first can be a line end
		o.twoFiles = twoFiles{slices.Concat(before.list, line[:cut]), slices.Concat(scored, records[:1+r.IntN(first)])}
	case "power lost, NUL bytes in the list":
		o.twoFiles = twoFiles{slices.Concat(before.list, line[:cut], make([]byte, len(line)-cut)), scored}
		o.nul = true
	case "power lost, the feed broke off":
		cut = 1 + r.IntN(len(records)-1)
		o.feed = slices.Concat(before.feed, records[:cut])
		if cut <= reserved {
			o.list = before.list
		}
	}
	return nil
}

// atRest are the events while the gate is stopped. It answers false if nothing changed.
var atRest = map[string]func(o *anOrder, r *rand.Rand) bool{
	"the list deleted":   func(o *anOrder, _ *rand.Rand) bool { was := o.list; o.list = nil; return was != nil },
	"the feed set aside": func(o *anOrder, _ *rand.Rand) bool { was := o.feed; o.feed = nil; return was != nil },
	"the list damaged": func(o *anOrder, r *rand.Rand) bool {
		if len(o.list) == 0 {
			return false
		}
		at := r.IntN(len(o.list))
		if end := bytes.IndexByte(o.list[at:], '\n'); end >= 0 && r.IntN(4) == 0 { // one in four at a line end
			at += end
		}
		o.list = damaged(o.list, at, r)
		return true
	},
	// Each record that shows the first key, or the last one.
	"the feed damaged at a key": func(o *anOrder, r *rand.Rand) bool {
		keys, _, _ := readFeed(o.feed)
		if len(keys) == 0 {
			return false
		}
		key := keys[r.IntN(2)*(len(keys)-1)]
		begin := 0
		for _, line := range bytes.SplitAfter(o.feed, []byte("\n")) {
			if shown, _, _ := readFeed(bytes.TrimSuffix(line, []byte("\n"))); slices.Contains(shown, key) {
				o.feed = damaged(o.feed, begin+r.IntN(len(line)), r)
			}
			begin += len(line)
		}
		return true
	},
	"the list cut in a line": func(o *anOrder, r *rand.Rand) bool {
		return cutLast(&o.list, func(line []byte) int { return 1 + r.IntN(len(line)-1) })
	},
	"the list cut in a key": func(o *anOrder, r *rand.Rand) bool {
		return cutLast(&o.list, func(line []byte) int { return bytes.Index(line, []byte(`"rel-`)) + 1 + r.IntN(5) })
	},
	"the feed cut in a line": func(o *anOrder, r *rand.Rand) bool {
		return cutLast(&o.feed, func(line []byte) int { return 1 + r.IntN(len(line)-1) })
	},
	"the list cut between lines": func(o *anOrder, _ *rand.Rand) bool {
		return cutLast(&o.list, func([]byte) int { return 0 })
	},
	// Before the last reservation, or the last record where there is none.
	"the feed cut between lines": func(o *anOrder, _ *rand.Rand) bool {
		if at := bytes.LastIndex(o.feed, []byte(`"type":"IDEMPOTENCY_RESERVED"`)); at >= 0 {
			o.feed = o.feed[:bytes.LastIndexByte(o.feed[:at], '\n')+1]
			return true
		}
		return cutLast(&o.feed, func([]byte) int { return 0 })
	},
	"a backup taken": func(o *anOrder, _ *rand.Rand) bool {
		if o.saved != nil && same(o.list, o.saved.list) && same(o.feed, o.saved.feed) {
			return false
		}
		o.saved = &twoFiles{o.list, o.feed}
		return true
	},
	"the older list laid back": func(o *anOrder, _ *rand.Rand) bool {
		if o.saved == nil || same(o.list, o.saved.list) {
			return false
		}
		o.list = o.saved.list
		return true
	},
	"the older feed laid back": func(o *anOrder, _ *rand.Rand) bool {
		if o.saved == nil || same(o.feed, o.saved.feed) {
			return false
		}
		o.feed = o.saved.feed
		return true
	},
}

// same tells an empty file from a missing one.
func same(a, b []byte) bool { return bytes.Equal(a, b) && (a == nil) == (b == nil) }

// damaged is a text with another byte at one place, also in place of a line end.
func damaged(text []byte, at int, r *rand.Rand) []byte {
	out := bytes.Clone(text)
	for out[at] == text[at] {
		out[at] = "\x00\x00\x01x \"\\}\n"[r.IntN(9)]
	}
	return out
}

// cutLast cuts a file within its last line, or before it where keep gives 0.
func cutLast(text *[]byte, keep func(line []byte) int) bool {
	end := bytes.TrimRight(*text, "\n")
	begin := bytes.LastIndexByte(end, '\n') + 1
	line := end[begin:]
	if len(line) < 2 {
		return false
	}
	n := keep(line)
	if n >= len(line) {
		return false
	}
	*text = (*text)[: begin+n : begin+n]
	return true
}

// --- what has to hold at each start ---

// check starts the gate over what an order left, and gives back the files as that
// start leaves them. Where the gate does not start, the lines that stop it are
// taken out, and it is started again.
func (g *aGate) check(o *anOrder, overHTTP bool) error {
	used, cleared, stops := readList(o.list)
	inFeed, records, others := readFeed(o.feed)
	missing := o.list == nil && records > 0
	// Beside a missing list a feed without one whole record may stop it or not.
	unsaid := o.list == nil && records == 0 && others > 0

	err := g.start(o.twoFiles)
	switch {
	case err == nil && missing:
		g.stop()
		return errors.New("the gate starts though the list is missing beside a feed with records")
	case err == nil && stops > 0:
		g.stop()
		return fmt.Errorf("the gate starts on a list with %d damaged lines", stops)
	case err != nil && stops == 0 && !missing && !unsaid:
		return fmt.Errorf("the gate does not start, and the list shows no loss: %w", err)
	case err != nil && o.faults == 0 && !o.nul:
		return fmt.Errorf("losses of power alone stop the gate: %w", err)
	}
	if err != nil {
		stopped := g.files()
		if g.start(stopped) == nil {
			g.stop()
			return errors.New("the gate stops once, and starts when it is started again")
		}
		if used, cleared, stops = readList(g.files().list); stops == 0 {
			return errors.New("the gate stops, and the list shows no line that an owner could take out")
		}
		used, _, _ = readList(cleared)
		if err := g.start(twoFiles{cleared, g.files().feed}); err != nil {
			return fmt.Errorf("the gate does not start after the lines were taken out: %w", err)
		}
		o.events = append(slices.Clone(o.events), "the lines taken out")
	}
	defer g.stop()
	o.twoFiles = g.files()

	used = append(used, inFeed...)
	inList, _, _ := readList(o.list)
	for _, key := range used {
		if !slices.Contains(inList, key) {
			return fmt.Errorf("the gate goes on, and the used key %q does not stand in the list", key)
		}
	}
	if overHTTP && len(used) > 0 {
		key := used[len(o.events)%len(used)]
		if got, err := g.declare("another seed", key, "PASS"); err != nil || got != string(lifecycle.FailedAtDispatch)+" idempotency-collision" {
			return fmt.Errorf("the used key %q is declared again and gives %q (%v)", key, got, err)
		}
	}
	for _, key := range used {
		if g.istore.Reserve("another-intent", intent.IdempotencyKey(key)) {
			return fmt.Errorf("the used key %q is granted again, and one of the files shows it", key)
		}
	}
	for _, key := range o.answered {
		if !slices.Contains(used, key) && g.istore.Reserve("another-intent", intent.IdempotencyKey(key)) && o.faults < 2 {
			return fmt.Errorf("the used key %q is granted again after %d faults", key, o.faults)
		}
	}
	return nil
}

func TestAUsedKeyStaysUsedInEveryOrderOfFaults(t *testing.T) {
	ts := boot(t, t.TempDir())
	alpha := []plane.CriterionSpec{{Name: "alpha", Threshold: 1, Volatility: "stable"}}
	enforced := ts.attest(plane.SpecPayload{Criteria: alpha})
	shadow := ts.attest(plane.SpecPayload{Criteria: alpha, Posture: plane.PostureShadow})
	var starts atomic.Int64
	newGate := func() *aGate {
		return &aGate{dir: t.TempDir(), specs: ts.specs, live: scorerFromEnv(), hash: enforced, starts: &starts}
	}

	// A key that only a shadow run or a refusal named was not used, whichever file is
	// lost. And a gate that refused, and approved nothing, starts again.
	t.Run("a key that reserved nothing stays free", func(t *testing.T) {
		g := newGate()
		if err := g.start(twoFiles{}); err != nil {
			t.Fatal(err)
		}
		if got, err := g.declare("seed-1", "key-refused", "FAIL"); err != nil || got != "FAILED alpha" {
			t.Fatalf("the refusal: %q (%v)", got, err)
		}
		g.hash = shadow
		if got, err := g.declare("seed-2", "key-shadow", "PASS"); err != nil || got != string(lifecycle.ShadowRecorded)+" " {
			t.Fatalf("the shadow run: %q (%v)", got, err)
		}
		g.hash = enforced
		wrote := g.files()
		g.stop()
		for name, f := range map[string]twoFiles{
			"both files are whole": wrote,
			"the feed set aside":   {wrote.list, nil},
			"the list was missing and the line that says so taken out": {[]byte{}, wrote.feed},
		} {
			if err := g.start(f); err != nil {
				t.Errorf("%s: the gate does not start: %v", name, err)
				continue
			}
			for n, key := range []string{"key-refused", "key-shadow"} {
				if got, err := g.declare(fmt.Sprintf("seed-%d", 3+n), key, "PASS"); err != nil || got != "ACHIEVED " {
					t.Errorf("%s: %q gives %q (%v)", name, key, got, err)
				}
			}
			g.stop()
		}
	})

	// An event while the gate is stopped is followed by a start or by one more such
	// event. Two orders that left the same bytes are one from there on.
	type step struct {
		from  anOrder
		event string
		again bool // the gate is started after it
	}
	steps := func(from []anOrder) (next []step) {
		for _, o := range from {
			if !o.down {
				for _, event := range atWork {
					next = append(next, step{o, event, true})
				}
			}
			for _, event := range slices.Sorted(maps.Keys(atRest)) {
				next = append(next, step{o, event, true}, step{o, event, false})
			}
		}
		return next
	}

	begun := time.Now()
	var mu sync.Mutex
	var failures []string
	failed, orders, restarted := 0, 0, 0
	run := func(all []step, overHTTP func(n int) bool) []anOrder {
		left := make([]*anOrder, len(all))
		var next atomic.Int64
		var wg sync.WaitGroup
		for range 16 {
			g := newGate()
			wg.Go(func() {
				for n := int(next.Add(1)) - 1; n < len(all); n = int(next.Add(1)) - 1 {
					s := all[n]
					o := s.from
					o.events = append(slices.Clone(o.events), s.event)
					seed := fnv.New64a()
					fmt.Fprint(seed, o, s.again)
					r := rand.New(rand.NewPCG(seed.Sum64(), 28))
					var err error
					if happens := atRest[s.event]; happens == nil {
						err = g.work(&o, s.event, r)
					} else if !happens(&o, r) {
						continue
					} else if s.event != "a backup taken" {
						o.faults++
					}
					if o.down = !s.again; err == nil && s.again {
						err = g.check(&o, overHTTP(n))
					}
					if err != nil {
						mu.Lock()
						if failed++; len(failures) < 10 {
							failures = append(failures, fmt.Sprintf("%s:\n    %v", o, err))
						}
						mu.Unlock()
						continue
					}
					left[n] = &o
				}
			})
		}
		wg.Wait()
		seen := map[string]bool{}
		var out []anOrder
		for n, o := range left {
			if o == nil {
				continue
			}
			if orders++; all[n].again {
				restarted++
			}
			state := fmt.Sprintf("%q %q %v %q %v %v %v", o.list, o.feed, o.list == nil, o.answered, o.down, min(o.faults, 2), o.nul)
			if o.saved != nil {
				state += fmt.Sprintf("%q %q", o.saved.list, o.saved.feed)
			}
			if !seen[state] {
				seen[state] = true
				out = append(out, *o)
			}
		}
		return out
	}
	empty := anOrder{twoFiles: twoFiles{[]byte{}, []byte{}}} // as a first start leaves them

	// Longer orders that a rule has to stand, each with a start after every event.
	for _, events := range [][]string{
		{"an approval", "the feed set aside", "a refusal", "the list deleted"}, // the new feed says nothing of the older key
		{"an approval", "the list deleted", "the feed set aside", "an approval", "the list damaged"},
		{"an approval", "the list damaged", "the feed set aside", "a refusal"},
		{"an approval", "the list cut in a key", "the feed set aside", "an approval", "the list damaged"},
		{"an approval", "power lost, both broke off", "power lost, both broke off", "an approval", "power lost, the feed broke off"},
		{"a refusal", "power lost, the list broke off", "an approval", "the list deleted", "the list deleted"},
	} {
		at := []anOrder{empty}
		for _, event := range events {
			before := failed
			if at = run([]step{{at[0], event, true}}, func(int) bool { return true }); len(at) == 1 {
				continue
			}
			if failed == before {
				t.Fatalf("%q: here %q changes nothing", events, event)
			}
			break // it went wrong, and stands among the failures
		}
	}

	level := []anOrder{empty}
	for depth := 1; depth <= 3; depth++ {
		all := steps(level)
		level = run(all, func(n int) bool { return depth < 3 || n%8 == 0 })
		t.Logf("orders of %d events: %d tried, %d left different files", depth, len(all), len(level))
	}
	// Of the orders of four events a fixed part.
	all := steps(level)
	const part = 23 // no divisor of the number of events, so each of them has its turn
	var some []step
	for n := 0; n < len(all); n += part {
		some = append(some, all[n])
	}
	run(some, func(n int) bool { return n%8 == 0 })
	t.Logf("%d orders, %d of them end in a start; %d starts in all, %v; of the %d orders of four events one in %d",
		orders, restarted, starts.Load(), time.Since(begun).Round(time.Second), len(all), part)
	if failed > 0 || restarted == 0 {
		slices.Sort(failures)
		t.Errorf("%d orders go wrong, some of them:\n%s", failed, strings.Join(failures, "\n"))
	}
}
