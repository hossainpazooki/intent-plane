package durable

// A line of the feed has one reading (CONTRACT.md §2.3, §9.1; §5.4 claim 27).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// byExactNames reads a line as the verifiers do: a map has a member only under
// its exact name. Of two with one name it has the last; they refute such a line.
func byExactNames(t *testing.T, line string) Record {
	t.Helper()
	var members map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &members); err != nil {
		t.Fatalf("%v in %s", err, line)
	}
	number := func(name string) int {
		n, err := strconv.Atoi(string(members[name]))
		if err != nil {
			t.Fatalf("%s: %v in %s", name, err, line)
		}
		return n
	}
	text := func(name string) (s string) {
		if raw, ok := members[name]; ok {
			if err := json.Unmarshal(raw, &s); err != nil {
				t.Fatalf("%s: %v in %s", name, err, line)
			}
		}
		return s
	}
	return Record{
		GlobalSeq: number("seq"), IntentSeq: number("intent_seq"), IntentID: text("intent_id"),
		Type: text("type"), Detail: text("detail"), ScorerID: text("scorer_id"),
		IdempotencyKey: text("idempotency_key"), RuleArtifactHash: text("rule_artifact_hash"),
		IntentSpecHash: text("intent_spec_hash"), TrajectoryHash: text("trajectory_hash"),
	}
}

// recovered is what a store gives after it opened on a feed of these lines.
func recovered(t *testing.T, lines ...string) []Record {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := mustOpen(t, dir)
	defer s.Close()
	return s.Since(-1, "") // a record that was given the number 0 too
}

// Beside a record's own members stands one that is nested so deep. The verifiers have
// the same rows (§9.1): at 100 levels they read the line, and at 101 they do not.
func TestALineTooDeepIsPassedOver(t *testing.T) {
	line := func(levels int, open, end, inside string) string {
		return `{"seq":7,"intent_seq":3,"intent_id":"id","type":"ACHIEVED","less":[[],{"a":[]}],"more":` + strings.Repeat(open, levels-1) + inside + strings.Repeat(end, levels-1) + `}`
	}
	for name, c := range map[string]struct{ open, end, inside string }{
		"lists":                {`[`, `]`, `1`},
		"objects":              {`{"a":`, `}`, `1`},
		"brackets in a text":   {`[`, `]`, `"[[{{"`},
		"behind escaped marks": {`[`, `]`, `"\\\"[[","\\\\",1`},
	} {
		if got := recovered(t, line(100, c.open, c.end, c.inside)); len(got) != 1 {
			t.Errorf("%s, 100 levels: the store gives %d records, want the one", name, len(got))
		}
		deep, after := line(101, c.open, c.end, c.inside), line(1, "", "", "1")
		for where, text := range map[string]string{"in the middle": deep + "\n" + after + "\n", "at the end": after + "\n" + deep} {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			s := mustOpen(t, dir)
			if got, odd := s.Since(-1, ""), s.NotReadInFull(); len(got) != 1 || len(odd) != 1 || !strings.Contains(odd[0], "(does not parse)") {
				t.Errorf("%s, 101 levels, %s: the store gives %d records and names %q, want the other one and this line", name, where, len(got), odd)
			}
			s.Close()
		}
	}
}

// ofALine is a report's line that says something of one line of the feed.
var ofALine = regexp.MustCompile(`(?m)^feed [A-Z]+ (unparseable-line|bad-record|member-name):([0-9]+)$`)

func TestRecoveryReadsWhatTheVerifiersRead(t *testing.T) {
	folder := filepath.Join("..", "..", "contract", "feed")
	feeds, err := filepath.Glob(filepath.Join(folder, "events-*.jsonl"))
	if err != nil || len(feeds) < 9 {
		t.Fatalf("%d frozen feeds (%v), want 9 or more", len(feeds), err)
	}
	for _, feed := range feeds {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(feed), "events-"), ".jsonl")
		t.Run("the frozen feed "+name, func(t *testing.T) {
			raw, err := os.ReadFile(feed)
			if err != nil {
				t.Fatal(err)
			}
			report, err := os.ReadFile(filepath.Join(folder, "report-"+name+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			found := map[string]bool{}
			for _, m := range ofALine.FindAllStringSubmatch(string(report), -1) {
				found[m[2]] = true
				n, _ := strconv.Atoi(m[2])
				if got := recovered(t, strings.Split(string(raw), "\n")[n-1]); m[1] == "unparseable-line" && len(got) != 0 {
					t.Errorf("line %d, which the verifiers do not read: the store gives %+v", n, got)
				}
			}
			var lines []string
			var want []Record
			for n, line := range strings.Split(string(raw), "\n") {
				if line != "" && !found[strconv.Itoa(n+1)] {
					lines = append(lines, line)
					want = append(want, byExactNames(t, line))
				}
			}
			got := recovered(t, lines...)
			if len(want) == 0 || len(got) != len(want) {
				t.Fatalf("the store gives %d records of %d lines", len(got), len(want))
			}
			for n := range want {
				if got[n] != want[n] {
					t.Fatalf("%s\nthe store gives  %+v\nthe verifiers read %+v", lines[n], got[n], want[n])
				}
			}
		})
	}

	want := Record{
		GlobalSeq: 7, IntentSeq: 3, IntentID: "id", Type: "SCORED", Detail: "alpha:PASS", ScorerID: "live",
		IdempotencyKey: "key", RuleArtifactHash: "rule", IntentSpecHash: "spec", TrajectoryHash: "hash",
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	line := string(raw)
	first := func(member string) string { return "{" + member + "," + line[1:] }
	last := func(member string) string { return line[:len(line)-1] + "," + member + "}" }

	shape := reflect.TypeOf(want)
	for n := range shape.NumField() {
		name, _, _ := strings.Cut(shape.Field(n).Tag.Get("json"), ",")
		value, other := `"other"`, "1000"
		if shape.Field(n).Type.Kind() == reflect.Int {
			value, other = other, value
		}

		t.Run(name+" in other letters", func(t *testing.T) {
			for _, odd := range otherSpellings(name) {
				// The value of another kind may not cost the record either.
				for _, v := range []string{value, other, "null"} {
					member := `"` + odd + `":` + v
					for _, line := range []string{first(member), last(member)} {
						if got := recovered(t, line); len(got) != 1 || got[0] != want {
							t.Fatalf("%s\nthe store gives %+v\nwant the one record %+v", line, got, want)
						}
					}
				}
			}
		})

		t.Run(name+" twice", func(t *testing.T) {
			for _, exact := range []string{name, escaped(name)} {
				// The last one counts, whatever stood in the first.
				for _, line := range []string{first(`"` + exact + `":` + value), first(`"` + exact + `":` + other), last(`"` + exact + `":` + value)} {
					if got, want := recovered(t, line), byExactNames(t, line); len(got) != 1 || got[0] != want {
						t.Fatalf("%s\nthe store gives %+v\nthe verifiers read %+v", line, got, want)
					}
				}
			}
		})

		// Such a line is passed over whole, and the next one is read.
		t.Run(name+" with a value of another kind", func(t *testing.T) {
			member := regexp.MustCompile(`"` + name + `":("[^"]*"|[0-9]+)`)
			kinds := []string{other, "1.5", "7.0", "7e0", "true", "{}", "[]", "null"}
			if value == "1000" {
				kinds = append(kinds, `"7"`)
			}
			for _, v := range kinds {
				odd := member.ReplaceAllString(line, `"`+name+`":`+v)
				if got := recovered(t, odd, line); odd == line || len(got) != 1 || got[0] != want {
					t.Fatalf("%s\nand a good line: the store gives %+v\nwant the good one alone", odd, got)
				}
			}
		})
	}

	t.Run("a number that a float64 does not hold", func(t *testing.T) {
		line := strings.Replace(line, `"seq":7`, `"seq":9007199254740993`, 1)
		if got := recovered(t, line); strconv.IntSize == 64 && (len(got) != 1 || int64(got[0].GlobalSeq) != 9007199254740993) {
			t.Errorf("%s\nthe store gives %+v", line, got)
		}
	})

	t.Run("each line that was not read in full has its number", func(t *testing.T) {
		text, want := line+"\n", []string(nil)
		for n := range 7 {
			text += "\n" + last(`"TYPE":"other"`) + "\n"
			want = append(want, fmt.Sprintf("line %d (a known name in other letters)", 2*n+3))
		}
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		s := mustOpen(t, dir)
		defer s.Close()
		if got := s.NotReadInFull(); !slices.Equal(got, want) {
			t.Errorf("not read in full are %q, want %q", got, want)
		}
	})

	// Without the exact name beside it: what may be missing is then missing.
	t.Run("in other letters alone", func(t *testing.T) {
		for _, name := range []string{"type", "detail", "scorer_id", "idempotency_key", "rule_artifact_hash", "intent_spec_hash", "trajectory_hash"} {
			for _, odd := range otherSpellings(name) {
				line := strings.Replace(line, `"`+name+`"`, `"`+odd+`"`, 1)
				if got, want := recovered(t, line), byExactNames(t, line); len(got) != 1 || got[0] != want {
					t.Fatalf("%s\nthe store gives %+v\nthe verifiers read %+v", line, got, want)
				}
			}
		}
	})
}

// otherSpellings are names that Go's decoder takes for this one: in capitals,
// with one capital, with U+017F for an s and with U+212A for a k, each as it is
// and with that letter as an escape.
func otherSpellings(name string) []string {
	out := []string{strings.ToUpper(name), strings.ToUpper(name[:1]) + name[1:], escaped(strings.ToUpper(name))}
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

// escaped is an ASCII name with its first letter as a JSON escape.
func escaped(name string) string {
	return `\u00` + strconv.FormatInt(int64(name[0]), 16) + name[1:]
}
