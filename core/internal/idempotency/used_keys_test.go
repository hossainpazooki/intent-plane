package idempotency

// Used keys at a start (CONTRACT.md §7.2; §5.4 claim 28). OpenStore takes them
// from idempotency.jsonl, "the list" here, and from the feed beside it. Where one
// may be lost it returns an error, and the gate does not start.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/hossainpazooki/intent-plane/core/internal/intent"
)

// oddKey has all that a key's text can be made of in the file: a capital letter, a
// space at each end, characters of two and of four bytes, two control characters,
// and the escapes of a quote, a backslash, a line end and a letter that Go writes
// as \u003c.
const oddKey = " R\u00e9l\u0001\u007f\"<\U0001f511\\\n-2 "

// --- the two files, as the gate writes them ---

// listOf is the list that Reserve writes for these keys.
func listOf(t *testing.T, keys ...string) []byte {
	t.Helper()
	dir := t.TempDir()
	s := mustOpen(t, dir)
	for n, key := range keys {
		if !s.Reserve(fmt.Sprintf("%016x", n+1), intent.IdempotencyKey(key)) {
			t.Fatalf("a new key of %d bytes is refused", len(key))
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return readStoreFile(t, dir)
}

// frozenFeed is a feed that the gate wrote: core/internal/gate drives it anew and
// compares each byte.
func frozenFeed(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "contract", "feed", "events-good.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(raw), "\n")
	return lines[:len(lines)-1] // behind the last line end stands nothing
}

// feedOf is the feed of an approval for each key: the frozen feed's first
// approval with this key, an intent id of its own and the numbers going on.
func feedOf(t *testing.T, keys ...string) []byte {
	t.Helper()
	const recordsOfOne, id, key = 10, "fb854994e0408042", `"key-achieved"`
	approval := frozenFeed(t)[:recordsOfOne]
	var out strings.Builder
	for n, k := range keys {
		named := 0
		for i, line := range approval {
			seq, rest, _ := strings.Cut(line, ",")
			if seq != fmt.Sprintf(`{"seq":%d`, i+1) {
				t.Fatalf("the frozen feed begins otherwise: %s", line)
			}
			named += strings.Count(rest, key)
			rest = strings.ReplaceAll(strings.ReplaceAll(rest, id, fmt.Sprintf("%016x", n+1)), key, jsonText(t, k))
			fmt.Fprintf(&out, `{"seq":%d,%s`, n*recordsOfOne+i+1, rest)
		}
		if named != 2 {
			t.Fatalf("%d records of an approval hold the key, want 2", named)
		}
	}
	return []byte(out.String())
}

func jsonText(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// recordOf is the one line of a feed with this type.
func recordOf(t *testing.T, feed []byte, typ string) string {
	t.Helper()
	var found []string
	for _, line := range strings.SplitAfter(string(feed), "\n") {
		if strings.Contains(line, `"type":"`+typ+`"`) {
			found = append(found, line)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d records of the type %s, want 1", len(found), typ)
	}
	return found[0]
}

// edited is a text with one place changed.
func edited(t *testing.T, text, old, new string) string {
	t.Helper()
	if strings.Count(text, old) != 1 {
		t.Fatalf("%q stands %d times in %q, want once", old, strings.Count(text, old), text)
	}
	return strings.Replace(text, old, new, 1)
}

func feedFile(dir string) string { return filepath.Join(dir, "events.jsonl") }

// lay makes the folder hold these two files and nothing else. A nil one is missing.
func lay(t *testing.T, dir string, list, feed []byte) {
	t.Helper()
	if err := layIn(dir, list, feed); err != nil {
		t.Fatal(err)
	}
}

func layIn(dir string, list, feed []byte) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	files := map[string][]byte{"idempotency.jsonl": list, "events.jsonl": feed}
	for _, e := range entries {
		if files[e.Name()] == nil || !e.Type().IsRegular() {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	for name, text := range files {
		if text != nil {
			if err := os.WriteFile(filepath.Join(dir, name), text, 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// --- a reader of the test's own ---

// textsOf gives each text that a line shows under a name, up to where the line
// ends or is damaged. The letters of a name are folded as in §9.1.
func textsOf(line, name string) (texts []string) {
	dec := json.NewDecoder(strings.NewReader(line))
	if first, err := dec.Token(); err != nil || first != json.Delim('{') {
		return nil
	}
	for {
		member, err := dec.Token()
		if _, isName := member.(string); err != nil || !isName {
			return texts
		}
		var value any
		if err := dec.Decode(&value); err != nil {
			return texts
		}
		if text, ok := value.(string); ok && text != "" && foldedName(member.(string)) == name {
			texts = append(texts, text)
		}
	}
}

func foldedName(name string) string {
	return strings.Map(func(c rune) rune {
		switch {
		case 'A' <= c && c <= 'Z':
			return c + 'a' - 'A'
		case c == '\u017f':
			return 's'
		case c == '\u212a':
			return 'k'
		}
		return c
	}, name)
}

// written is a line as the gate writes one, with any escape of JSON in its texts.
var written = regexp.MustCompile(strings.ReplaceAll(`^\{"key":"T*","id":"T*"\}$`, "T", `(?:[^"\\\x00-\x1f]|\\(?:["\\/bfnrt]|u[0-9a-fA-F]{4}))`))

// begun says whether something behind the line makes it one of these.
func begun(line string) bool {
	const form = `{"key":"","id":""}`
	for _, escape := range []string{"", "n", "0", "00", "000", "0000"} { // it ends within an escape
		for n := range form {
			if written.MatchString(line + escape + form[n:]) {
				return true
			}
		}
	}
	return false
}

// readsAs is what the rule makes of a line of the list: the keys that it shows,
// and whether it stops the start. A line of white space does neither.
func readsAs(line string) (keys []string, stops bool) {
	line = strings.Trim(line, " \t\r")
	if line == "" {
		return nil, false
	}
	keys = textsOf(line, "key")
	if json.Valid([]byte(line)) {
		return keys, line[0] != '{' || len(keys) == 0 || !utf8.ValidString(line)
	}
	// The beginning of a line of the gate, with nothing wrong up to where it ends. It
	// can end within a character.
	for n := 1; n <= min(utf8.UTFMax, len(line)); n++ {
		if last := line[len(line)-n:]; utf8.RuneStart(last[0]) {
			if !utf8.FullRuneInString(last) {
				line = line[:len(line)-n]
			}
			break
		}
	}
	return keys, !utf8.ValidString(line) || !begun(line)
}

// sortOut gives the keys on the lines of a list that stop nothing, and the numbers
// of the lines that do.
func sortOut(list []byte) (keys []string, stops []int) {
	for n, line := range strings.Split(string(list), "\n") {
		shown, bad := readsAs(line)
		if bad {
			stops = append(stops, n+1)
		} else {
			keys = append(keys, shown...)
		}
	}
	return keys, stops
}

// takeOut does what the owner is told to do last: it takes the lines out that
// stop the start.
func takeOut(dir string) error {
	list, err := os.ReadFile(storeFile(dir))
	if err != nil {
		return err
	}
	var left []string
	for _, line := range strings.Split(string(list), "\n") {
		if _, bad := readsAs(line); !bad {
			left = append(left, line)
		}
	}
	return os.WriteFile(storeFile(dir), []byte(strings.Join(left, "\n")), 0o644)
}

// settle is takeOut in a test that needs it to go well.
func settle(t *testing.T, dir string) {
	t.Helper()
	if err := takeOut(dir); err != nil {
		t.Fatal(err)
	}
}

// --- what is asked of a start ---

// failures counts what went wrong in many cases and keeps the first five.
type failures struct {
	mu    sync.Mutex
	count int
	first []string
}

func (f *failures) add(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.count++; len(f.first) < 5 {
		f.first = append(f.first, fmt.Sprintf(format, args...))
	}
}

// tryAll runs the cases 0 to n-1, several at once and each in one of several
// folders. A start waits for the disk, so of its syncs here one in 16 is real:
// these cases ask what a start reads. What it syncs is asked in synced_test.go.
func tryAll(t *testing.T, n int, try func(dir string, i int, f *failures)) {
	t.Helper()
	var syncs atomic.Int64
	was := syncFile
	defer func() { syncFile = was }()
	syncFile = func(f *os.File) error {
		if syncs.Add(1)%16 != 0 {
			return nil
		}
		return was(f)
	}
	var f failures
	var next atomic.Int64
	var wg sync.WaitGroup
	for range 16 {
		dir := t.TempDir()
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
				try(dir, i, &f)
			}
		})
	}
	wg.Wait()
	t.Logf("%d cases", n)
	if n == 0 || f.count > 0 {
		t.Errorf("%d failures in %d cases, the first of them:\n%s", f.count, n, strings.Join(f.first, "\n"))
	}
}

// lostOf reads many lines as one list, once: a line is read by itself. It gives
// those that neither stop the start nor give their key. Where a line has no key,
// it has to stop the start.
func lostOf(t *testing.T, dir string, lines [][]byte, keyOf func(n int) string) (lost []string) {
	t.Helper()
	var all []byte
	first := []int{1} // the number of each one's first line: it can hold a line end
	for _, line := range lines {
		all = append(append(all, line...), '\n')
		first = append(first, first[len(first)-1]+bytes.Count(line, []byte("\n"))+1)
	}
	lay(t, dir, all, nil)
	read, err := readUsedKeys(storeFile(dir), feedFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	damaged, taken := map[string]bool{}, map[string]bool{}
	for _, n := range read.damaged {
		damaged[n] = true
	}
	for _, key := range read.others {
		taken[key] = true
	}
	for key := range read.onWholeLine {
		taken[string(key)] = true
	}
	for i, line := range lines {
		held := taken[keyOf(i)]
		for n := first[i]; n < first[i+1]; n++ {
			held = held || damaged[strconv.Itoa(n)]
		}
		if !held {
			lost = append(lost, string(line))
		}
	}
	t.Logf("%d lines", len(lines))
	return lost
}

// free gives those of the keys that an open store still grants.
func free(s *Store, keys ...string) (granted []string) {
	for _, key := range keys {
		if s.Reserve("another-intent", intent.IdempotencyKey(key)) {
			granted = append(granted, key)
		}
	}
	return granted
}

// starts opens the store, which has to go on, and closes it with the test.
func starts(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("the store does not open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var errStops = errors.New("the store does not open")

// opens is a start among many: nil if the store opens and refuses the used keys.
func opens(dir string, used []string) error {
	s, err := OpenStore(dir)
	if err != nil {
		return fmt.Errorf("%w: %v", errStops, err)
	}
	defer s.Close()
	if got := free(s, used...); len(got) > 0 {
		return fmt.Errorf("used keys are granted again: %.40q", got)
	}
	return nil
}

// startsWith opens the store and asks for used keys, which it has to refuse, and
// closes it again.
func startsWith(t *testing.T, dir string, used ...string) {
	t.Helper()
	s := starts(t, dir)
	if got := free(s, used...); len(got) > 0 {
		t.Errorf("used keys are granted again: %.40q", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// theSteps are what an owner has to do, in their order: get a whole copy where a
// file was copied or restored, compare and write the missing keys, look for a key on
// the lines that stands on no other whole one, take them out from the last to the first.
var theSteps = regexp.MustCompile(`(?is)(copy|copied|restor).*\bother ones\b.*compar.*\{"key":.*\blook\b.*\bread\b.*\bwhole line that is not named\b.*(\btak\w+\b.*\bout\b|remov|delet).*\bfrom the last to the first\b`)

// doesNotStart opens the store, which has to stop and to say so: the file, the
// number of each line in question and the steps, and no key. It gives what
// was said.
func doesNotStart(t *testing.T, dir string, keys []string, lines ...int) string {
	t.Helper()
	s, err := OpenStore(dir)
	if err == nil {
		s.Close()
		t.Fatal("the store opens where a used key may be lost")
	}
	said := strings.ReplaceAll(err.Error(), dir, "")
	if !strings.Contains(said, "idempotency.jsonl") {
		t.Errorf("the error does not name the file:\n%s", said)
	}
	for _, n := range lines {
		if !hasNumber(strings.ReplaceAll(said, "UTF-8", ""), n) {
			t.Errorf("the error does not name line %d:\n%s", n, said)
		}
	}
	if !theSteps.MatchString(said) {
		t.Errorf("the error does not say the steps in their order:\n%s", said)
	}
	holdsNoKey(t, said, keys)
	return said
}

func hasNumber(text string, n int) bool {
	return regexp.MustCompile(`\b` + strconv.Itoa(n) + `\b`).MatchString(text)
}

func holdsNoKey(t *testing.T, text string, keys []string) {
	t.Helper()
	for _, key := range keys {
		written := jsonText(t, key)
		if strings.Contains(text, key) || strings.Contains(text, written[1:len(written)-1]) {
			t.Errorf("the used key %q stands in\n%s", key, text)
		}
	}
}

// notice is what the store says of its start.
func notice(t *testing.T, s *Store) string {
	t.Helper()
	says, ok := any(s).(interface{ Notice() string })
	if !ok {
		t.Fatal("the store has no Notice, so it says nothing of what it made good or could not read")
	}
	said := says.Notice()
	if strings.ContainsAny(said, "\r\n") {
		t.Errorf("the notice has more than one line: %q", said)
	}
	return said
}

// spellings are the ways to write a name that count as the same (§9.1): an escape
// for one of its letters, capitals, U+017F for an s and U+212A for a k.
func spellings(name string) []string {
	out := []string{fmt.Sprintf(`\u%04x`, name[0]) + name[1:], strings.ToUpper(name), strings.ToUpper(name[:1]) + name[1:]}
	for i, c := range name {
		switch c {
		case 's':
			out = append(out, name[:i]+"\u017f"+name[i+1:], name[:i]+`\u017f`+name[i+1:])
		case 'k':
			out = append(out, name[:i]+"\u212a"+name[i+1:], name[:i]+`\u212A`+name[i+1:])
		}
	}
	return out
}

func TestUsedKeysComeFromBothFiles(t *testing.T) {
	keys := []string{"rel-1", oddKey, "rel-3"}
	list, feed := listOf(t, keys...), feedOf(t, keys...)
	listLines := strings.SplitAfter(string(list), "\n")
	one := feedOf(t, "rel-1")
	reserved, achieved := recordOf(t, one, "IDEMPOTENCY_RESERVED"), recordOf(t, one, "ACHIEVED")
	without := func(typ string) []byte {
		var left strings.Builder
		for _, line := range strings.SplitAfter(string(feed), "\n") {
			if !strings.Contains(line, `"type":"`+typ+`"`) {
				left.WriteString(line)
			}
		}
		return []byte(left.String())
	}

	type row struct {
		name       string
		list, feed []byte
		used, free []string
	}
	rows := []row{
		{"both files are whole", list, feed, keys, []string{"rel-4"}},
		{"the feed is missing", list, nil, keys, []string{"rel-4"}},
		{"the feed is empty", list, []byte{}, keys, []string{"rel-4"}},
		{"the list was cut before its first line", []byte{}, feed, keys, []string{"rel-4"}},
		{"the list was cut between two lines", []byte(listLines[0]), feed, keys, nil},
		{"a line in the middle of the list is gone", []byte(listLines[0] + listLines[2]), feed, keys, nil},
		{"the list and the feed hold other keys", []byte(listLines[2]), feedOf(t, "rel-1", oddKey), keys, nil},
		{"only the reservations are left in the feed", []byte{}, without("ACHIEVED"), keys, nil},
		{"only the approvals are left in the feed", []byte{}, without("IDEMPOTENCY_RESERVED"), keys, nil},
		// Of the frozen feed: three approvals, and beside them a shadow run, four
		// refusals and the details of other records. These reserved nothing.
		{"a feed with each kind of ending", []byte{}, []byte(strings.Join(frozenFeed(t), "")),
			[]string{"key-achieved", "key-no-rule", "per-actor:run-1:release:" + strings.Repeat("ab", 32)},
			[]string{"key-shadow", "key-failed", "key-drift", "key-thin", "alpha:PASS", "fail-alpha", "idempotency-collision", "fb854994e0408042"}},
	}

	// A line of the feed gives its key also where something else on it is odd.
	feedRow := func(name, line string, more ...string) {
		rows = append(rows, row{"in the feed, " + name, []byte{}, []byte(line), append([]string{"rel-1"}, more...), nil})
	}
	for _, line := range []string{reserved, achieved} {
		at := func(member string) string { return strings.TrimSuffix(line, "}\n") + "," + member + "}\n" }
		inFront := func(member string) string { return "{" + member + "," + line[1:] }
		typ, name, value := "IDEMPOTENCY_RESERVED", "detail", `"detail":"rel-1"`
		if line == achieved {
			typ, name, value = "ACHIEVED", "idempotency_key", `"idempotency_key":"rel-1"`
		}
		is := `"type":"` + typ + `"`
		seq, _, _ := strings.Cut(line, ",")
		feedRow(typ+": its number is a text", edited(t, line, seq, `{"seq":"8"`))
		feedRow(typ+": its number is larger than any number", edited(t, line, seq, `{"seq":1e999`))
		feedRow(typ+": its number is a list", edited(t, line, seq, `{"seq":[8]`))
		feedRow(typ+": its intent id is a number", edited(t, line, `"intent_id":"0000000000000001"`, `"intent_id":7`))
		feedRow(typ+": its type stands last", strings.TrimSuffix(edited(t, line, is+",", ""), "}\n")+","+is+"}\n")
		feedRow(typ+": another type behind it", at(`"type":"SCORED"`))
		feedRow(typ+": another type before it", inFront(`"type":"SHADOW_RECORDED"`))
		feedRow(typ+": another type in other letters", at(`"TYPE":"SCORED"`))
		feedRow(typ+": another key behind it", at(`"`+name+`":"other"`), "other")
		feedRow(typ+": another key before it", inFront(`"`+name+`":"other"`), "other")
		feedRow(typ+": null behind the key", at(`"`+name+`":null`))
		feedRow(typ+": an empty text behind the key", at(`"`+name+`":""`))
		feedRow(typ+": white space and CR LF behind it", strings.TrimSuffix(line, "\n")+" \t\r\n")
		for _, odd := range spellings("type") {
			feedRow(typ+": its type under "+odd, edited(t, line, `"type"`, `"`+odd+`"`))
		}
		for _, odd := range spellings(name) {
			feedRow(typ+": the key under "+odd, edited(t, line, value, `"`+odd+`":"rel-1"`))
			feedRow(typ+": another key under "+odd, at(`"`+odd+`":"other"`), "other")
		}
		// It broke off, the key's text is whole.
		for _, end := range []string{value, value + ","} {
			if cut := strings.Index(line, end); cut >= 0 {
				feedRow(typ+": it breaks off behind "+end, line[:cut+len(end)])
			}
		}
	}

	// Two records that lost the line end between them: each gives its key.
	rows = append(rows, row{"in the feed, a reservation and an approval on one line", []byte{},
		[]byte(`{"type":"IDEMPOTENCY_RESERVED","detail":"rel-1"}{"type":"ACHIEVED","idempotency_key":"other"}` + "\n"), []string{"rel-1", "other"}, nil})

	// A line of the list too, and the feed is not there to help.
	line := string(listOf(t, "rel-1"))
	listRow := func(name, line string, used, free []string) {
		rows = append(rows, row{"in the list, " + name, []byte(line), nil, used, free})
	}
	first, other := []string{"rel-1"}, []string{"rel-1", "other"}
	at := func(member string) string { return strings.TrimSuffix(line, "}\n") + "," + member + "}\n" }
	id := `"id":"0000000000000001"`
	listRow("its id is a number", edited(t, line, id, `"id":7`), first, nil)
	listRow("its id is null", edited(t, line, id, `"id":null`), first, nil)
	listRow("its id holds a key", edited(t, line, id, `"id":{"key":"other"}`), first, []string{"other"})
	listRow("a number behind the key", at(`"key":7`), first, nil)
	listRow("two keys", at(`"key":"other"`), other, nil)
	listRow("two keys, the other before it", `{"key":"other",`+line[1:], other, nil)
	for _, odd := range spellings("key") {
		listRow("the key under "+odd, edited(t, line, `"key"`, `"`+odd+`"`), first, nil)
		listRow("another key under "+odd, at(`"`+odd+`":"other"`), other, nil)
	}
	listRow("a line that an owner wrote", line+`{"key":"other"}`+"\n", other, nil)
	listRow("lines that end in CR LF", strings.TrimSuffix(line, "\n")+"\r\n"+`{"key":"other"}`+"\r\n", other, nil)
	listRow("white space in and behind a line", line+"{ \"key\" :\t\"other\" } \t\n", other, nil)
	listRow("white space before the object", line+" \t{\"key\":\"other\"}\n", other, nil)
	listRow("white space before a piece", line+` {"key":"other","i`, other, nil)
	listRow("a piece with an escape that Go wrote before 1.22", line+`{"key":"o\u0008\u000c","i`, []string{"rel-1", "o\b\f"}, nil)
	listRow("a piece with quotes and backslashes in the key", line+`{"key":"\\\",\"id\":\"\\","id":"`, []string{"rel-1", `\","id":"\`}, nil)
	listRow("empty lines", "\n"+line+"\n\r\n"+`{"key":"other"}`+"\n \t\n", other, nil)
	listRow("the last line without its end", line+`{"key":"other"}`, other, nil)
	listRow("a mark at the start of the file", "\ufeff"+line+`{"key":"other"}`+"\n", other, nil)
	listRow("a mark before a piece", "\ufeff"+`{"key":"rel-1","i`, first, nil)
	listRow("a mark and nothing else", "\ufeff", nil, first)

	dir := t.TempDir()
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			lay(t, dir, r.list, r.feed)
			s := starts(t, dir)
			defer s.Close()
			if got := free(s, r.used...); len(got) > 0 {
				t.Errorf("used keys are granted again: %q", got)
			}
			if got := free(s, r.free...); len(got) != len(r.free) {
				t.Errorf("of the keys that nothing reserved %q only %q are free", r.free, got)
			}
		})
	}

	// One byte of the feed can be anything: the list is whole.
	t.Run("a byte of the feed is another one", func(t *testing.T) {
		begin := bytes.Index(feed, []byte(`"type":"IDEMPOTENCY_RESERVED","detail":"rel-3"`))
		begin = bytes.LastIndexByte(feed[:begin], '\n') + 1
		values := []byte{0, '"', 'x', '\n'} // two of them at each byte
		change := func(i int) (at int, b byte, damaged []byte) {
			at, b, damaged = begin+i/2, values[(i+i/2)%len(values)], bytes.Clone(feed)
			damaged[at] = b
			return at, b, damaged
		}
		// Every changed line in one feed, and each seventh change in a feed of its own.
		all := bytes.Clone(feed)
		for i := range (len(feed) - begin) * 2 {
			at, _, damaged := change(i)
			from := bytes.LastIndexByte(feed[:at], '\n') + 1
			to := at + bytes.IndexByte(feed[at:], '\n') + 1
			all = append(append(all, damaged[from:to]...), '\n')
		}
		lay(t, dir, list, all)
		startsWith(t, dir, keys...)
		tryAll(t, (len(feed)-begin)*2/7, func(dir string, i int, f *failures) {
			at, b, damaged := change(i * 7)
			if err := layIn(dir, list, damaged); err != nil {
				f.add("%v", err)
				return
			}
			s, err := OpenStore(dir)
			if err != nil {
				f.add("byte %d is %q: %v", at, b, err)
				return
			}
			defer s.Close()
			if got := free(s, keys...); len(got) > 0 {
				f.add("byte %d is %q: used keys are granted again: %q", at, b, got)
			}
		})
	})
}

func TestAStartStopsOnALineItCannotRead(t *testing.T) {
	keys := []string{"rel-1", oddKey, "rel-3"}
	list, feed := listOf(t, keys...), feedOf(t, keys...)
	second := bytes.IndexByte(list, '\n') + 1
	third := second + bytes.IndexByte(list[second:], '\n') + 1
	dir := t.TempDir()

	// What a line can be that is neither whole with a key nor the beginning of a
	// line. It stands as the fifth of seven, and as the last with nothing behind it.
	t.Run("a line of each kind", func(t *testing.T) {
		seven := []string{"rel-1", oddKey, "rel-3", "rel-4", "rel-5", "rel-6", "rel-7"}
		lines, feed := strings.SplitAfter(string(listOf(t, seven...)), "\n"), feedOf(t, seven...)
		for name, bad := range map[string]string{
			"it says why the list was missing":    `stop: this list was missing beside a feed with 53 records`,
			"no key":                              `{"id":"0000000000000005"}`,
			"no member":                           `{}`,
			"a letter of the name damaged":        `{"kay":"rel-5","id":"0000000000000005"}`,
			"a number for a key":                  `{"key":7}`,
			"null for a key":                      `{"key":null}`,
			"an empty key":                        `{"key":""}`,
			"a key in a member's value":           `{"id":{"key":"rel-5"}}`,
			"a list":                              `["key","rel-5"]`,
			"a good line within a list":           `[{"key":"rel-5","id":"0000000000000005"}]`,
			"a text":                              `"rel-5"`,
			"the beginning of a text":             `"rel-5`,
			"a number":                            `7`,
			"null":                                `null`,
			"no JSON":                             `rel-5`,
			"two objects":                         `{"key":"rel-5"}{"key":"rel-6"}`,
			"two objects, white space in between": `{"key":"rel-5"} {"key":"rel-6"}`,
			"an object and the beginning of one":  `{"key":"rel-5"}{"ke`,
			"a word behind the object":            `{"key":"rel-5"} x`,
			"a brace behind the object":           `{"key":"rel-5"}}`,
			"a comma behind the last member":      `{"key":"rel-5",}`,
			"a line end lost in the key":          `rel-5","id":"0000000000000005"}`,
			"white space that JSON does not have": "\v\f",
			"the same before the object":          "\f" + `{"key":"rel-5"}`,
			"a mark that is not at the start":     "\ufeff" + `{"key":"rel-5"}`,
			"half of such a mark":                 "\xef\xbb" + `{"key":"rel-5"}`,
			"NUL bytes alone":                     strings.Repeat("\x00", 40),
			"a NUL byte before the object":        "\x00" + `{"key":"rel-5"}`,
			"a NUL byte behind the object":        `{"key":"rel-5"}` + "\x00",
			"NUL bytes behind a piece":            `{"key":"rel-5","i` + strings.Repeat("\x00", 40),
			"NUL bytes within the key":            `{"key":"re` + strings.Repeat("\x00", 40),
			"a byte that is no UTF-8 in the key":  "{\"key\":\"rel\xff5\"}",
			"the same in a piece":                 "{\"key\":\"rel\xff5\",\"i",
			// It ends too early, and no write of the gate began it so.
			"a damaged name, and its end cut":         `{"kex":"rel-5","id":"000000000`,
			"a damaged name, and its last quote":      `{"kex":"rel-5","id":"0000000000000005x}`,
			"a damaged second name, and its end cut":  `{"key":"rel-5","ie":"000000`,
			"its name in capitals, and its end cut":   `{"KEY":"rel-5","id":"000000`,
			"its id first, and its end cut":           `{"id":"0000000000000005","key":"rel-5"`,
			"white space in it, and its end cut":      `{"key": "rel-5","id":"000000`,
			"a comma for its last brace":              `{"key":"rel-5","id":"0000000000000005",`,
			"a number for its id, and its end cut":    `{"key":"rel-5","id":5`,
			"a piece that lost its line end":          `{"key":{"key":"rel-5","id":"0000000000000005"}`,
			"the same behind the beginning of a text": `{"key":"re{"key":"rel-5","id":"0000000000000005"}`,
		} {
			for where, text := range map[string]string{
				"in the middle": strings.Join(lines[:4], "") + bad + "\n" + strings.Join(lines[5:], ""),
				"at the end":    strings.Join(lines[:4], "") + bad,
			} {
				t.Run(name+", "+where, func(t *testing.T) {
					lay(t, dir, []byte(text), feed)
					doesNotStart(t, dir, seven, 5)
					once := string(readStoreFile(t, dir))
					if !strings.HasPrefix(once, text) {
						t.Errorf("a line that stood there was changed:\n%q\nwas\n%q", once, text)
					}
					doesNotStart(t, dir, seven, 5) // a gate that is started again by itself
					if now := string(readStoreFile(t, dir)); now != once {
						t.Errorf("a second stop changed the list:\n%q\nwas\n%q", now, once)
					}
					settle(t, dir)
					startsWith(t, dir, seven...)
				})
			}
		}
		// As >> of Windows PowerShell 5 adds an owner's line: each character is two bytes.
		t.Run("a line in UTF-16", func(t *testing.T) {
			var wide []byte
			for _, c := range []byte("{\"key\":\"rel-8\",\"id\":\"\"}\r\n") {
				wide = append(wide, c, 0)
			}
			lay(t, dir, append([]byte(strings.Join(lines, "")), wide...), feed)
			doesNotStart(t, dir, seven, 8, 9) // half of its line end begins one more
			settle(t, dir)
			startsWith(t, dir, seven...)
		})
		t.Run("two marks at the start", func(t *testing.T) {
			lay(t, dir, []byte("\ufeff\ufeff"+strings.Join(lines, "")), feed)
			doesNotStart(t, dir, seven, 1)
		})
		t.Run("more than one", func(t *testing.T) {
			text := []byte(strings.Join(lines[:4], "") + "\x00\n" + lines[5] + "{}\n" + lines[6])
			lay(t, dir, text, feed)
			doesNotStart(t, dir, seven, 5, 7)
			lay(t, dir, text, nil)
			doesNotStart(t, dir, seven, 5, 7)
		})
	})

	// Each byte of a line in the middle and of the last one, its line end too.
	// Beside a whole feed the key is refused, or the store does not open.
	t.Run("a byte is another one", func(t *testing.T) {
		values := []byte{0, 1, '\n', '\r', ' ', '"', ',', '\\', 'x', '}', 0xff}
		change := func(i int) (at int, b byte, damaged []byte) {
			at, b, damaged = second+i/len(values), values[i%len(values)], bytes.Clone(list)
			damaged[at] = b
			return at, b, damaged
		}
		// All of these lists behind one another: the same lines stop as by the test's own reader.
		var all []byte
		for i := range (len(list) - second) * len(values) {
			_, _, damaged := change(i)
			all = append(append(all, damaged...), '\n')
		}
		lay(t, dir, all, nil)
		read, err := readUsedKeys(storeFile(dir), feedFile(dir))
		if err != nil {
			t.Fatal(err)
		}
		if _, stops := sortOut(all); strings.Join(read.damaged, " ") != strings.Trim(fmt.Sprint(stops), "[]") || len(stops) == 0 {
			t.Errorf("%d lines stop the start, want %d", len(read.damaged), len(stops))
		}
		for name, beside := range map[string][]byte{"beside a whole feed": feed, "and the feed was set aside": nil} {
			t.Run(name, func(t *testing.T) {
				const each = 5 // of these a start is made
				tryAll(t, (len(list)-second)*len(values)/each, func(dir string, i int, f *failures) {
					at, b, damaged := change(i * each)
					if err := layIn(dir, damaged, beside); err != nil {
						f.add("%v", err)
						return
					}
					// Without the feed a key whose own text was changed is lost. That is a
					// limit; what the list still shows is refused.
					used, stops := sortOut(damaged)
					if beside != nil {
						used = keys
					}
					if err := opens(dir, used); len(stops) == 0 && err != nil {
						f.add("byte %d is %q, and no line is damaged: %q: %v", at, b, damaged, err)
					} else if !errors.Is(err, errStops) && err != nil {
						f.add("byte %d is %q: %v", at, b, err)
					} else if len(stops) > 0 && err == nil {
						f.add("byte %d is %q: the store opens on a list with a damaged line: %q", at, b, damaged)
					}
					if beside == nil || len(stops) == 0 {
						return
					}
					if err := takeOut(dir); err != nil {
						f.add("%v", err)
					} else if err := opens(dir, keys); err != nil {
						f.add("byte %d is %q, after the line was taken out: %v", at, b, err)
					}
				})
			})
		}
	})

	// The first object of such a line still reads, and Go's json.Decoder takes it for all.
	t.Run("a damaged line end joins two lines", func(t *testing.T) {
		for _, beside := range [][]byte{feed, nil} {
			tryAll(t, 256, func(dir string, i int, f *failures) {
				joined := bytes.Clone(list)
				if joined[third-1] = byte(i); i == '\n' { // that would be no damage: it is gone here
					joined = slices.Delete(joined, third-1, third)
				}
				if err := layIn(dir, joined, beside); err != nil {
					f.add("%v", err)
				} else if err := opens(dir, nil); err == nil {
					f.add("the line end is %q: the store opens (feed: %d bytes)", byte(i), len(beside))
				}
			})
		}
	})

	// The guide: the keys that the feed holds are back before the owner takes the
	// line out. So the feed can be lost from then on. The key that the damaged line
	// shows is one of them, though it stands in the list already.
	t.Run("the feed's keys stand there before the line is taken out", func(t *testing.T) {
		for name, damaged := range map[string][]byte{
			"a line that shows no key":  slices.Concat(list[:second], []byte{0}, list[second+1:]),
			"a line that shows its key": slices.Concat(list[:third-2], []byte{0}, list[third-1:]),
			"two lines joined":          slices.Concat(list[:third-1], []byte{'x'}, list[third:]),
			"a list without the others": slices.Concat(list[:second], []byte("\x00\n")),
			"no line end behind it":     slices.Concat(list[:second], []byte{0}), // the first key back may not join it
		} {
			t.Run(name, func(t *testing.T) {
				lay(t, dir, damaged, feed)
				doesNotStart(t, dir, keys)
				settle(t, dir)
				remove(t, feedFile(dir))
				startsWith(t, dir, keys...)
			})
		}
	})

	// Nor does a key go with the line where no feed holds it.
	t.Run("what a line still shows is back before it is taken out", func(t *testing.T) {
		for name, tc := range map[string]struct {
			line  string
			shows []string
		}{
			"a comma behind the last member": {`{"key":"rel-2","Key":"rel-3",}`, []string{"rel-2", "rel-3"}},
			"cut by a NUL byte":              {`{"id":7,"key":"rel-2","i` + "\x00", []string{"rel-2"}},
			"a word behind the object":       {`{"key":"rel-2","id":"1"} x`, []string{"rel-2"}},
			"two objects":                    {`{"key":"rel-2","id":"1"}{"key":"rel-3","id":"2"}`, []string{"rel-2", "rel-3"}},
			"an object and a piece":          {`{"key":"rel-2","id":"1"}{"key":"rel-3","i`, []string{"rel-2", "rel-3"}},
		} {
			for _, end := range []string{"\n", ""} {
				lay(t, dir, []byte(string(list[:second])+tc.line+end), nil)
				doesNotStart(t, dir, append([]string{"rel-1"}, tc.shows...), 2)
				settle(t, dir)
				t.Run(name, func(t *testing.T) { startsWith(t, dir, append([]string{"rel-1"}, tc.shows...)...) })
			}
		}
		// The same of a piece, which an owner may take for one of these lines.
		lay(t, dir, []byte(string(list[:second])+`{"key":"rel-2","i`+"\n"), nil)
		startsWith(t, dir, "rel-1", "rel-2")
		lay(t, dir, []byte(edited(t, string(readStoreFile(t, dir)), `{"key":"rel-2","i`+"\n", "")), nil)
		startsWith(t, dir, "rel-1", "rel-2")
	})

	// A key's text is not the last one on its line, so no one byte at its end makes the
	// line pass for a piece that shows no key.
	t.Run("a byte behind a key is another one", func(t *testing.T) {
		lay(t, dir, []byte{}, feedOf(t, "rel-1"))
		startsWith(t, dir, "rel-1")
		keyOf := func(n int) string { return fmt.Sprintf("r%04d", n) }
		for name, line := range map[string][]byte{"on a line that was written back": readStoreFile(t, dir), "on a line of Reserve": listOf(t, "rel-1")} {
			t.Run(name, func(t *testing.T) {
				var lines [][]byte
				for at := bytes.Index(line, []byte(`rel-1"`)) + len("rel-1"); at < len(line); at++ {
					for b := range 256 {
						damaged := bytes.Replace(line, []byte("rel-1"), []byte(keyOf(len(lines))), 1)
						damaged[at] = byte(b)
						lines = append(lines, damaged)
					}
				}
				if lost := lostOf(t, dir, lines, keyOf); len(lost) > 0 {
					t.Errorf("the start does not stop and the key is free on %d lines, the first %q", len(lost), lost[0])
				}
			})
		}
	})

	// Two faults on one line, and no feed: any two bytes but those of the key's own text,
	// or a byte and then a cut behind the key. The start stops, or the key is taken. The
	// limit is a cut behind a key whose last quote was damaged. All of these lines stand
	// in one list, each with a key of its own; a line is read by itself.
	t.Run("two faults on one line", func(t *testing.T) {
		const signs = "{}[]\",:\\ \n\t\x00\xffxku0"
		const keyAt, keyEnds = len(`{"key":"`), len(`{"key":"r000000`)
		var lines [][]byte
		keyOf := func(n int) string { return fmt.Sprintf("r%06d", n) }
		next := func() []byte { return []byte(`{"key":"` + keyOf(len(lines)) + `","id":"01"}` + "\n") }
		size := len(next())
		for i := range size {
			for _, a := range []byte(signs) {
				if keyAt <= i && i < keyEnds {
					continue
				}
				for end := max(i, keyEnds) + 1; end < size && i != keyEnds; end++ {
					line := next()
					line[i] = a
					lines = append(lines, line[:end])
				}
				for j := i + 1; j < size; j++ {
					for _, b := range []byte(signs) {
						if keyAt <= j && j < keyEnds {
							continue
						}
						line := next()
						line[i], line[j] = a, b
						lines = append(lines, line)
					}
				}
			}
		}
		if lost := lostOf(t, dir, lines, keyOf); len(lost) > 0 {
			t.Errorf("the start does not stop and the key is free on %d lines, the first %q", len(lost), lost[0])
		}
	})

	seven := []string{"rel-1", oddKey, "rel-3", "rel-4", "rel-5", "rel-6", "rel-7"}
	// Anything in the feed says that there was a gate.
	t.Run("the list is missing beside a feed that shows no record", func(t *testing.T) {
		for _, feed := range []string{`{"seq":1,"intent_s`, "\x00", "x\n", "\n{}\n", "x\n\n", "{}\n \r\n"} {
			lay(t, dir, nil, []byte(feed))
			doesNotStart(t, dir, nil, 1)
			wantStopLine(t, readStoreFile(t, dir), nil)
		}
		lay(t, dir, nil, []byte("\n\r\n"))
		startsWith(t, dir)
	})
	t.Run("a line that is nested deep shows its key", func(t *testing.T) {
		nested := func(line string, levels int) string {
			return strings.TrimSuffix(strings.TrimSpace(line), "}") + `,"more":` + strings.Repeat("[", levels) + strings.Repeat("]", levels) + "}\n"
		}
		list, feed := string(listOf(t, "rel-1")), string(feedOf(t, "rel-2"))
		last := strings.LastIndexByte(strings.TrimSpace(feed), '\n') + 1
		lay(t, dir, []byte(nested(list, 200)), []byte(feed[:last]+nested(feed[last:], 200)))
		startsWith(t, dir, "rel-1", "rel-2")
		lay(t, dir, []byte(nested(list, 20000)), nil) // no JSON reader of Go's goes there
		doesNotStart(t, dir, []string{"rel-1"}, 1)
		settle(t, dir)
		startsWith(t, dir, "rel-1")
	})
	t.Run("the line that says why is damaged", func(t *testing.T) {
		lay(t, dir, nil, feedOf(t, "rel-1"))
		doesNotStart(t, dir, []string{"rel-1"}, 2)
		made := readStoreFile(t, dir)
		line := bytes.IndexByte(made, '\n') + 1
		stop := made[line:] // and its line end
		var lines [][]byte
		for i := range len(stop) * 256 { // each byte is each value
			damaged := bytes.Clone(stop)
			damaged[i/256] = byte(i)
			lines = append(lines, damaged)
		}
		if lost := lostOf(t, dir, lines, func(int) string { return "" }); len(lost) > 0 {
			t.Errorf("the start does not stop on %d lines, the first %q", len(lost), lost[0])
		}
		// Through a start, as the last line: cut behind each byte, and one value for each.
		tryAll(t, len(stop)*2, func(dir string, i int, f *failures) {
			text := made[:line+1+i/2]
			if i%2 == 1 {
				text = bytes.Clone(made)
				text[line+i/2] = "{\x00\n\" "[i/2%5]
			}
			if err := layIn(dir, text, nil); err != nil {
				f.add("%v", err)
			} else if err := opens(dir, []string{"rel-1"}); err == nil {
				f.add("the store opens on %q", text[line:])
			}
		})
	})
	t.Run("the list is missing beside a feed with records", func(t *testing.T) {
		lay(t, dir, nil, feedOf(t, seven...))
		var made []byte
		for n := range 3 {
			doesNotStart(t, dir, seven, 8)
			now := readStoreFile(t, dir)
			if n == 0 {
				made = now
				wantStopLine(t, made, seven)
			} else if !bytes.Equal(now, made) {
				t.Fatalf("start %d changed the list:\n%s\nwas\n%s", n+1, now, made)
			}
		}
		settle(t, dir)
		startsWith(t, dir, seven...)
		remove(t, feedFile(dir)) // from here on the list alone holds them
		startsWith(t, dir, seven...)
		startsWith(t, dir, seven...)
	})
	// Such a feed can have been begun anew. It says nothing of the older keys.
	t.Run("the list is missing beside a feed that holds no key", func(t *testing.T) {
		all := frozenFeed(t)
		for name, feed := range map[string]string{"a refusal": strings.Join(all[10:16], ""), "a shadow run": strings.Join(all[29:35], "")} {
			lay(t, dir, nil, []byte(feed))
			doesNotStart(t, dir, []string{"key-shadow"})
			wantStopLine(t, readStoreFile(t, dir), nil)
			doesNotStart(t, dir, []string{"key-shadow"})
			settle(t, dir)
			s := starts(t, dir)
			if got := free(s, "key-shadow"); len(got) != 1 {
				t.Errorf("%s: a key that nothing reserved is refused", name)
			}
			s.Close()
		}
	})
	t.Run("the feed cannot be read", func(t *testing.T) {
		for _, before := range [][]byte{nil, list} {
			lay(t, dir, before, nil)
			if err := os.Mkdir(feedFile(dir), 0o755); err != nil {
				t.Fatal(err)
			}
			if s, err := OpenStore(dir); err == nil {
				s.Close()
				t.Errorf("the store opens without a look at the feed, on a list of %d bytes", len(before))
			}
			// A list that was made before this was known would pass for a whole one.
			if now, _ := os.ReadFile(storeFile(dir)); !bytes.Equal(now, before) || (now == nil) != (before == nil) {
				t.Errorf("the list was made or changed though nothing was decided: %q, was %q", now, before)
			}
		}
	})
	// Nor where it may not be opened: a link that leads to itself.
	t.Run("the feed cannot be opened", func(t *testing.T) {
		lay(t, dir, list, nil)
		if err := os.Symlink("events.jsonl", feedFile(dir)); err != nil {
			t.Skip("no such link can be made here")
		}
		defer remove(t, feedFile(dir))
		if s, err := OpenStore(dir); err == nil {
			s.Close()
			t.Error("the store opens on a feed that it could not open")
		}
	})
	t.Run("the list is written under another name", func(t *testing.T) { writtenAside(t, seven) })
}

// wantStopLine: the list holds these keys, and as its last line one that says why
// in words and holds no key.
func wantStopLine(t *testing.T, list []byte, keys []string) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(string(list), "\n"), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "stop: ") || !strings.HasSuffix(string(list), "\n") {
		t.Fatalf("the last line of the list does not say why: %s", last)
	}
	holdsNoKey(t, last, keys)
	var held []string
	for _, line := range lines[:len(lines)-1] {
		shown, bad := readsAs(line)
		if bad {
			t.Fatalf("a second line stops the start: %s", line)
		}
		held = append(held, shown...)
	}
	slices.Sort(held)
	want := slices.Sorted(slices.Values(keys))
	if !slices.Equal(slices.Compact(held), want) {
		t.Fatalf("before the last line stand the keys %q, want %q", held, want)
	}
}

// writtenAside: a list that was missing comes into its place whole, so whatever
// ends the write leaves it missing or whole, and the next start stops either way.
func writtenAside(t *testing.T, seven []string) {
	dir := t.TempDir()
	missingOrWhole := func(t *testing.T, whole []byte) {
		t.Helper()
		now, err := os.ReadFile(storeFile(dir))
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		if err != nil || !bytes.Equal(sortedLines(now), sortedLines(whole)) {
			t.Fatalf("the list is there and not whole (%v): %d bytes, want %d", err, len(now), len(whole))
		}
	}
	stops := func(t *testing.T) {
		t.Helper()
		if s, err := OpenStore(dir); err == nil {
			s.Close()
			t.Fatal("the store opens on a list that was missing")
		}
	}

	// Look at the folder while a long list is written: neither a file without its
	// lines nor a part of them may stand under the list's own name.
	var big []string
	for n := range 4 {
		big = append(big, strings.Repeat("<", 50_000)+strconv.Itoa(n))
	}
	aside := map[string]bool{} // the other names that were seen
	feed := feedOf(t, big...)
	for range 5 {
		lay(t, dir, nil, feed)
		sizes := map[int64]bool{}
		done, looked := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(looked)
			for {
				select {
				case <-done:
					return
				default:
				}
				if entries, err := os.ReadDir(dir); err == nil {
					for _, e := range entries {
						aside[e.Name()] = true
					}
				}
				if info, err := os.Stat(storeFile(dir)); err == nil {
					sizes[info.Size()] = true
				}
			}
		}()
		s, err := OpenStore(dir)
		close(done)
		<-looked
		if err == nil {
			s.Close()
			t.Fatal("the store opens on a list that was missing")
		}
		whole := readStoreFile(t, dir)
		if delete(sizes, int64(len(whole))); len(sizes) > 0 {
			t.Fatalf("a list of %d bytes stood under its own name before it was whole, with %d other sizes", len(whole), len(sizes))
		}
	}
	delete(aside, "idempotency.jsonl")
	delete(aside, "events.jsonl")

	feed = feedOf(t, seven...)
	lay(t, dir, nil, feed)
	stops(t)
	whole := readStoreFile(t, dir)
	wantStopLine(t, whole, seven)

	// A half of it, left behind under the other name, or under one that may be it.
	names := []string{"idempotency.jsonl.tmp", "idempotency.jsonl.new", "idempotency.tmp", ".idempotency.jsonl.tmp"}
	for name := range aside {
		names = append(names, name)
	}
	t.Logf("other names seen while the list was written: %d", len(aside))
	left := [][]byte{slices.Concat(whole, whole)} // one can be longer, too: the feed was another one
	for n := 0; n <= len(whole); n += 1 + len(whole)/12 {
		left = append(left, whole[:n])
	}
	for _, name := range names {
		for _, text := range left {
			lay(t, dir, nil, feed)
			if err := os.WriteFile(filepath.Join(dir, name), text, 0o644); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				stops(t)
				missingOrWhole(t, whole)
			}
			if _, err := os.Stat(storeFile(dir)); err != nil {
				t.Fatalf("%d bytes left under %s: the list is not made: %v", len(text), name, err)
			}
		}
	}
	// It cannot be written there: a folder has the name. Or its sync fails: the name
	// leads to the null device.
	for name := range aside {
		lay(t, dir, nil, feed)
		if err := os.MkdirAll(filepath.Join(dir, name, "more"), 0o755); err != nil {
			t.Fatal(err)
		}
		stops(t)
		missingOrWhole(t, whole)

		lay(t, dir, nil, feed)
		if nullDeviceAt(t, filepath.Join(dir, name)) {
			stops(t)
			missingOrWhole(t, whole)
			stops(t)
		}
	}
}

func sortedLines(text []byte) []byte {
	return bytes.Join(slices.SortedFunc(slices.Values(bytes.Split(text, []byte("\n"))), bytes.Compare), []byte("\n"))
}

// nullDeviceAt puts a link to the null device at path. It reads as empty and
// takes every write, and a sync of it fails. It answers false where a link cannot
// be made or the device syncs.
func nullDeviceAt(t *testing.T, path string) bool {
	t.Helper()
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	defer null.Close()
	return null.Sync() != nil && filepath.IsAbs(os.DevNull) && os.Symlink(os.DevNull, path) == nil
}

func TestAPieceOfALineStopsNothing(t *testing.T) {
	keys := []string{"rel-1", oddKey}
	list, feed := listOf(t, keys...), feedOf(t, keys...)
	third := listOf(t, "rel-1", oddKey, oddKey+"3")[len(list):] // the line that broke off
	const textBehind = `,"id"`
	complete := bytes.Index(third, []byte(textBehind))
	if complete < 0 {
		t.Fatalf("no %s in %s", textBehind, third)
	}
	dir := t.TempDir()

	// It broke off at each byte, within an escape and within a character too. The
	// key is taken if its text is whole. Nobody was told of the approval, so
	// otherwise it is free. Then the gate goes on, and the piece stands in the middle.
	t.Run("in the list", func(t *testing.T) {
		for _, beside := range [][]byte{feed, nil} {
			tryAll(t, len(third), func(dir string, n int, f *failures) {
				if err := layIn(dir, slices.Concat(list, third[:n]), beside); err != nil {
					f.add("%v", err)
					return
				}
				for start := range 3 {
					s, err := OpenStore(dir)
					if err != nil {
						f.add("%d of %d bytes, start %d: %v", n, len(third), start+1, err)
						return
					}
					if got := free(s, keys...); len(got) > 0 {
						f.add("%d of %d bytes, start %d: used keys are granted again: %q", n, len(third), start+1, got)
					}
					// Asked at the first start: the question reserves a key that is free.
					if got := free(s, oddKey+"3"); (len(got) == 1) != (start == 0 && n < complete) {
						f.add("%d of %d bytes, start %d: the key of the line is free: %v, its text ends at byte %d", n, len(third), start+1, len(got) == 1, complete)
					}
					if got := free(s, "next"); (len(got) == 1) != (start == 0) {
						f.add("%d of %d bytes, start %d: the next key is free: %v", n, len(third), start+1, len(got) == 1)
					}
					s.Close()
				}
			})
		}
	})
	// A loss of power can leave NUL bytes in place of what was not written.
	t.Run("NUL bytes behind it", func(t *testing.T) {
		more := []int{1, 3, 4096}
		tryAll(t, (len(third)+1)*len(more), func(dir string, i int, f *failures) {
			n, nul := i/len(more), more[i%len(more)]
			if err := layIn(dir, slices.Concat(list, third[:n], make([]byte, nul)), feed); err != nil {
				f.add("%v", err)
			} else if err := opens(dir, nil); err == nil {
				f.add("%d of %d bytes and %d NUL bytes: the store opens", n, len(third), nul)
			}
		})
	})
	// In the feed nothing stops the start, with NUL bytes or without. The approval
	// that broke off is the third there; the list holds its key, or its line broke off too.
	t.Run("in the feed", func(t *testing.T) {
		all := feedOf(t, "rel-1", oddKey, "rel-3")
		whole := listOf(t, "rel-1", oddKey, "rel-3")
		// Each of them in one feed, and each fifth as the end of a feed of its own.
		var cut []byte
		for n := len(feed); n < len(all); n++ {
			cut = append(append(cut, all[bytes.LastIndexByte(all[:n], '\n')+1:n]...), "\x00\x00\n"[2*(n%2):]...)
		}
		lay(t, dir, whole, cut)
		startsWith(t, dir, "rel-1", oddKey, "rel-3")
		tryAll(t, (len(all)-len(feed))/5, func(dir string, i int, f *failures) {
			i *= 5
			n, nul := len(feed)+i, 7*(i%2)
			before, used := whole, []string{"rel-1", oddKey, "rel-3"}
			if i%4 >= 2 {
				before, used = slices.Concat(list, third[:n%len(third)]), keys
			}
			if err := layIn(dir, before, slices.Concat(all[:n], make([]byte, nul))); err != nil {
				f.add("%v", err)
			} else if err := opens(dir, used); err != nil {
				f.add("the feed breaks off at byte %d of %d, %d NUL bytes behind it: %v", n, len(all), nul, err)
			}
		})
	})

	// The limit: a copy of the list that broke off looks the same, and what stood
	// behind the break is gone from it. If the feed was set aside, nothing holds these
	// keys any more. The store opens, and says so.
	t.Run("a copy that broke off, and no feed", func(t *testing.T) {
		lay(t, dir, list[:len(`{"key":"re`)], nil)
		s := starts(t, dir)
		defer s.Close()
		// Three things leave such a line: a write, a copy, and a person who did not finish it.
		if said := notice(t, s); !hasNumber(said, 1) || !regexp.MustCompile(`write.*by hand.*copy`).MatchString(said) {
			t.Errorf("the notice names no line 1, or not what can have left it: %q", said)
		}
		if got := free(s, keys...); len(got) != 2 {
			t.Errorf("free are %q", got)
		}
	})
	t.Run("what the store says of pieces", func(t *testing.T) {
		var text strings.Builder
		var used []string
		pieces := []string{`{`, `{"key":"re`, `{"key":"half-3"`, `{"key":"half-4","id":"1`, `{"k`, `{"key":"half-6",`, `{"key":"\u00`}
		for n := range 9 { // so that the numbers of the lines are not the numbers of anything else
			used = append(used, fmt.Sprintf("early-%d", n))
			text.Write(listOf(t, used[n]))
		}
		// An empty line is counted too.
		text.WriteString("\n")
		for n, piece := range pieces { // as lines 11, 13, and so on to 23
			used = append(used, fmt.Sprintf("late-%d", n))
			text.WriteString(piece + "\n")
			text.Write(listOf(t, used[len(used)-1]))
		}
		used = append(used, "half-3", "half-4", "half-6")
		lay(t, dir, []byte(text.String()), nil)
		s := starts(t, dir)
		defer s.Close()
		said := notice(t, s)
		for _, n := range []int{len(pieces), 11, 13, 15, 17, 19} {
			if !hasNumber(said, n) {
				t.Errorf("the notice does not have the number %d, of %d pieces and the first five lines: %q", n, len(pieces), said)
			}
		}
		for _, n := range []int{21, 23} {
			if hasNumber(said, n) {
				t.Errorf("the notice names line %d, a sixth: %q", n, said)
			}
		}
		holdsNoKey(t, said, used)
		if got := free(s, used...); len(got) > 0 {
			t.Errorf("used keys are granted again: %q", got)
		}
		s.Close()

		// The owner takes out what the error names, so it names the damaged line alone.
		lay(t, dir, []byte(text.String()+"\x00"), nil)
		said = doesNotStart(t, dir, used, 25)
		for n := 10; n < 25; n++ {
			if hasNumber(said, n) {
				t.Errorf("the error names line %d, which stops nothing:\n%s", n, said)
			}
		}
	})

	// If the key's text broke off too, nobody can tell which key the last piece had.
	t.Run("whether the last piece shows its key", func(t *testing.T) {
		for _, first := range []string{`{"key":"first"`, `{"key":"first`} { // another piece before it changes nothing
			var said []string
			for _, piece := range []string{`{"key":"half"`, `{"key":"half`} {
				// The keys stand on whole lines too, so that none is written back.
				lay(t, dir, slices.Concat(list, listOf(t, "first", "half"), []byte(first+"\n"+piece)), feed)
				s := starts(t, dir)
				said = append(said, notice(t, s))
				s.Close()
			}
			if !strings.Contains(said[0], "of them shows its key") || !strings.Contains(said[1], "of them does not show its key") {
				t.Errorf("behind %s the store says with the whole key %q, and without it %q", first, said[0], said[1])
			}
		}
	})

	t.Run("nothing to say", func(t *testing.T) {
		for name, c := range map[string]struct{ list, feed, after []byte }{
			"a first start in an empty folder":              {nil, nil, []byte{}},
			"a first start, and the feed was made before":   {nil, []byte{}, []byte{}},
			"a gate that only refused":                      {[]byte{}, []byte(strings.Join(frozenFeed(t)[10:16], "")), []byte{}},
			"a clean pair of files":                         {list, feed, list},
			"a clean list whose feed was set aside":         {list, nil, list},
			"a clean pair, and an owner's line in the list": {append([]byte("{\"key\":\"other\"}\r\n\n"), list...), feed, append([]byte("{\"key\":\"other\"}\r\n\n"), list...)},
		} {
			lay(t, dir, c.list, c.feed)
			for n := range 2 {
				s := starts(t, dir)
				if said := notice(t, s); said != "" {
					t.Errorf("%s, start %d: the store says %q", name, n+1, said)
				}
				s.Close()
				if now := readStoreFile(t, dir); !bytes.Equal(now, c.after) {
					t.Errorf("%s, start %d: the list is\n%q\nwant\n%q", name, n+1, now, c.after)
				}
				if now, err := os.ReadFile(feedFile(dir)); c.feed != nil && (err != nil || !bytes.Equal(now, c.feed)) {
					t.Errorf("%s, start %d: the feed was changed (%v)", name, n+1, err)
				}
			}
		}
	})
}

func TestReturnedKeysAreSynced(t *testing.T) {
	long := func(n int) string { return strings.Repeat("<", n) } // six bytes each in the files
	keys := []string{"rel-1", oddKey, "rel-3", long(30_000), "rel-5"}
	list, feed := listOf(t, keys[0]), feedOf(t, keys...)
	dir := t.TempDir()

	// Also behind a piece, which they may not join.
	for name, before := range map[string][]byte{
		"behind a line":                 list,
		"behind a line without its end": list[:len(list)-1],
		"behind a piece":                append(bytes.Clone(list), `{"key":"half`...),
		"behind a piece with a key":     append(bytes.Clone(list), `{"key":"half","i`...),
		"in a list that is empty":       {},
		"behind two keys on one line":   []byte(`{"key":"rel-1","Key":"rel-3"}` + "\n"),
	} {
		t.Run(name, func(t *testing.T) {
			keys, feed := slices.Clone(keys), feed
			if name == "behind a line" { // once with the longest that fits into a declaration
				keys[3] = long(900_000)
				feed = feedOf(t, keys...)
			}
			lay(t, dir, before, feed)
			s := starts(t, dir)
			// One more in the same run, which may not join them.
			keys = append(keys, "next")
			if got := free(s, keys...); !slices.Equal(got, []string{"next"}) {
				t.Errorf("of the used keys and a new one these are granted: %.40q", got)
			}
			s.Close()
			after := readStoreFile(t, dir)
			if !bytes.HasPrefix(after, before) {
				t.Fatal("what stood in the list was changed")
			}
			// They stand in the file, each on a line that can be read.
			held, stops := sortOut(after)
			for _, key := range keys {
				if !slices.Contains(held, key) {
					t.Errorf("a key of %d bytes was not written back: %.40q", len(key), key)
				}
			}
			if len(stops) > 0 {
				t.Errorf("the lines %d of the list stop the next start", stops)
			}
			// So they are held without the feed, and are not written a second time.
			startsWith(t, dir, keys...)
			remove(t, feedFile(dir))
			startsWith(t, dir, keys...)
			if now := readStoreFile(t, dir); !bytes.Equal(now, after) {
				t.Errorf("later starts changed the list: %d bytes, then %d", len(after), len(now))
			}
		})
	}
	// An older gate reads no key on the first line behind a mark. So that line's key
	// comes back too, once; the mark stays, since no line is changed.
	t.Run("behind a mark at the start of the file", func(t *testing.T) {
		for name, first := range map[string]string{"a whole line": `{"key":"rel-1","id":"1"}` + "\n", "a piece": `{"key":"rel-1","i` + "\n"} {
			before := "\ufeff" + first + `{"key":"rel-3","id":"3"}` + "\n"
			lay(t, dir, []byte(before), nil)
			s := starts(t, dir)
			if said := notice(t, s); !strings.Contains(said, "1 used key(s) written back") {
				t.Errorf("%s: the store says %q", name, said)
			}
			s.Close()
			after := readStoreFile(t, dir)
			if want := before + `{"key":"rel-1","id":""}` + "\n"; string(after) != want {
				t.Errorf("%s: the list is\n%q\nwant\n%q", name, after, want)
			}
			startsWith(t, dir, "rel-1", "rel-3")
			if now := readStoreFile(t, dir); !bytes.Equal(now, after) {
				t.Errorf("%s: a second start changed the list: %q", name, now)
			}
		}
	})
	// Each key of that line, where its name stands twice in other letters.
	t.Run("behind a mark, two keys on one line", func(t *testing.T) {
		before := "\ufeff" + `{"key":"rel-1","KEY":"rel-2","id":""}` + "\n"
		lay(t, dir, []byte(before), nil)
		startsWith(t, dir, "rel-1", "rel-2")
		after := string(readStoreFile(t, dir))
		for _, key := range []string{"rel-1", "rel-2"} {
			if !strings.HasPrefix(after, before) || strings.Count(after, `{"key":"`+key+`","id":""}`+"\n") != 1 {
				t.Errorf("%s has no line of its own, or not one alone: %q", key, after)
			}
		}
		startsWith(t, dir, "rel-1", "rel-2")
		if now := string(readStoreFile(t, dir)); now != after {
			t.Errorf("a second start changed the list: %q", now)
		}
	})
	t.Run("the store says how many", func(t *testing.T) {
		// Two pieces stand there as well, as the lines 8 and 9.
		lay(t, dir, append(bytes.Clone(list), strings.Repeat("\n", 6)+`{"key":"half`+"\n"+`{"key":"half`...), feed)
		s := starts(t, dir)
		defer s.Close()
		said := notice(t, s)
		for _, n := range []int{len(keys) - 1, 2, 8, 9} {
			if !hasNumber(said, n) {
				t.Errorf("%d keys came back, and the lines 8 and 9 are 2 pieces. The notice does not have the number %d: %q", len(keys)-1, n, said)
			}
		}
		holdsNoKey(t, said, keys)
	})
	// A line without a key would stop the next start.
	t.Run("an empty key does not come back", func(t *testing.T) {
		one := string(feedOf(t, "rel-1"))
		one = edited(t, edited(t, one, `"detail":"rel-1"`, `"detail":""`), `"idempotency_key":"rel-1"`, `"idempotency_key":""`)
		lay(t, dir, []byte{}, []byte(one))
		for range 2 {
			startsWith(t, dir)
			if now := readStoreFile(t, dir); len(now) != 0 {
				t.Fatalf("the list holds %q", now)
			}
		}
	})

	// A key that did not reach the disk is held by no file for certain, so the gate
	// may not answer anything.
	// A list that cannot be read is not a missing one: it can hold keys that the feed lacks.
	for name, mode := range map[string]os.FileMode{"the list takes no write": 0o444, "the list cannot be read": 0} {
		t.Run(name, func(t *testing.T) {
			lay(t, dir, list, feed)
			if err := os.Chmod(storeFile(dir), mode); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(storeFile(dir), 0o644)
			if f, err := os.OpenFile(storeFile(dir), os.O_WRONLY, 0); err == nil {
				f.Close()
				t.Skip("this account writes to files that are read-only")
			}
			if s, err := OpenStore(dir); err == nil {
				s.Close()
				t.Errorf("the store opens though %s", name)
			}
			if err := os.Chmod(storeFile(dir), 0o644); err != nil {
				t.Fatal(err)
			}
			if now := readStoreFile(t, dir); !bytes.Equal(now, list) {
				t.Errorf("the list was changed: %.200q, was %q", now, list)
			}
		})
	}
	// The disk is full: the file opens, and takes a part of the write. That start is a
	// process of its own, in which a file can have no more than 512 or 1024 bytes.
	for name, before := range map[string][]byte{"the disk is full": list, "the disk is full and the list is missing": nil} {
		t.Run(name, func(t *testing.T) {
			const inFolder = "START_ON_A_FULL_DISK"
			if full := os.Getenv(inFolder); full != "" {
				_, err := OpenStore(full)
				t.Fatalf("the start says: %v", err)
			}
			if runtime.GOOS == "windows" {
				t.Skip("no such limit here")
			}
			lay(t, dir, before, feed)
			start := exec.Command("sh", "-c", `ulimit -f 1 && exec "$0" "$1"`, os.Args[0], "-test.run=^TestReturnedKeysAreSynced$/^the_disk_is_full$")
			start.Env = append(os.Environ(), inFolder+"="+dir)
			out, _ := start.CombinedOutput()
			if _, said, ran := strings.Cut(string(out), "the start says: "); !ran || strings.HasPrefix(said, "<nil>") {
				t.Errorf("the store opens though the keys were not written:\n%s", out)
			}
			// Later there is room again.
			if before == nil {
				doesNotStart(t, dir, keys)
			} else {
				startsWith(t, dir, keys...)
			}
		})
	}
	// With nothing to write as well: the sync of an earlier start can have failed
	// although all bytes can be read.
	for name, feed := range map[string][]byte{"the sync of returned keys fails": feed, "the sync fails and no key came back": nil} {
		t.Run(name, func(t *testing.T) {
			lay(t, dir, nil, feed)
			if !nullDeviceAt(t, storeFile(dir)) {
				t.Skip("no file here takes a write and no sync")
			}
			if s, err := OpenStore(dir); err == nil {
				s.Close()
				t.Fatal("the store opens though the list was not synced")
			}
		})
	}
}
