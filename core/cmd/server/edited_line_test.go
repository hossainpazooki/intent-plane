package main

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/core/internal/lifecycle"
	"github.com/hossainpazooki/intent-plane/plane"
)

// TestAnEditedLineGivesNoApproval (CONTRACT.md §2.3, §5.4 claim 27): a member in
// other letters, added to a line of the feed, changes nothing of what consumers
// get, while the gate runs and after its next start.
func TestAnEditedLineGivesNoApproval(t *testing.T) {
	for _, c := range []struct {
		name string
		on   string // the type of the record whose line is edited
		more string // the member added at its end
	}{
		{"no line edited", "", ""},
		{"a shadow run as an approval", "SHADOW_RECORDED", `"TYPE":"ACHIEVED"`},
		{"an approval under another key", "ACHIEVED", "\"idempotency_\u212aey\":\"another-key\""},
		{"an approval of another policy", "ACHIEVED", "\"intent_\u017fpec_hash\":\"" + strings.Repeat("33", 32) + `"`},
		{"an approval of another intent", "ACHIEVED", `"INTENT_ID":"ffffffffffffffff"`},
		{"an approval as a shadow run", "ACHIEVED", `"TYPE":"SHADOW_RECORDED"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			ts := boot(t, dir)
			alpha := []plane.CriterionSpec{{Name: "alpha", Threshold: 1, Volatility: "stable"}}
			enforced := ts.attest(plane.SpecPayload{Criteria: alpha})
			shadow := ts.attest(plane.SpecPayload{Criteria: alpha, Posture: plane.PostureShadow})
			if r := ts.postIntent(intentBody("seed-approved", "key-approved", enforced, "PASS", "PASS")); r.Terminal != string(lifecycle.Achieved) {
				t.Fatalf("the approval: %+v", r)
			}
			if r := ts.postIntent(intentBody("seed-shadow", "key-shadow", shadow, "PASS", "PASS")); r.Terminal != string(lifecycle.ShadowRecorded) {
				t.Fatalf("the shadow run: %+v", r)
			}
			got := ts.getEvents("?type=ACHIEVED").Events
			if len(got) != 1 || got[0].IntentID != intentID("seed-approved") || got[0].IdempotencyKey != "key-approved" || got[0].IntentSpecHash != enforced {
				t.Fatalf("approvals before any edit: %+v", got)
			}

			reads := []string{"/v2/events?type=ACHIEVED", "/v2/events?type=SHADOW_RECORDED", "/v2/events",
				"/v2/intents/" + intentID("seed-approved") + "/events", "/v2/intents/" + intentID("seed-shadow") + "/events"}
			honest := map[string]string{}
			for _, read := range reads {
				honest[read] = ts.do(http.MethodGet, read, "").Body.String()
			}
			same := func(when string) {
				t.Helper()
				for _, read := range reads {
					if got := ts.do(http.MethodGet, read, "").Body.String(); got != honest[read] {
						t.Errorf("%s, %s gives\n%swant\n%s", when, read, got, honest[read])
					}
				}
			}

			if c.on != "" {
				addToLine(t, filepath.Join(dir, "events.jsonl"), `"type":"`+c.on+`"`, c.more)
			}
			same("before a restart")
			ts.close()
			ts = boot(t, dir)
			same("after a restart")
		})
	}
}

// addToLine adds a member to the one line of a feed that holds the text.
func addToLine(t *testing.T, path, text, member string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	edited := 0
	for n, line := range lines {
		if strings.Contains(line, text) {
			lines[n] = strings.TrimSuffix(line, "}") + "," + member + "}"
			edited++
		}
	}
	if edited != 1 {
		t.Fatalf("%d lines hold %s, want 1", edited, text)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestTheServerSaysWhichLinesItDidNotRead (CONTRACT.md §2.3, §5.4 claim 27): the
// server's own log has one line at its start that names the feed. It says how many
// lines were not read in full, and then of the first five the number and why.
func TestTheServerSaysWhichLinesItDidNotRead(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "gate.exe")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	const (
		good   = `{"seq":1,"intent_seq":0,"intent_id":"i","type":"SCORED","detail":"alpha:PASS"}`
		broken = `{"seq":2,"intent_`
	)
	more := func(member string) string { return strings.TrimSuffix(good, "}") + "," + member + "}" }
	number := strings.Replace(good, `"SCORED"`, "7", 1)
	numberAndWhy := regexp.MustCompile(`([0-9]+)[^0-9]*?(does not parse|a value of the wrong kind|a known name in other letters)`)

	for _, c := range []struct {
		name  string
		lines []string
		end   string
		want  []string // of the first five
		count string
	}{
		{"nothing to say: a blank line, a plain edit, the exact name twice, names that nobody knows, a known one inside a value", []string{
			good, "", strings.Replace(good, "SCORED", "ACHIEVED", 1), more(`"type":"ACHIEVED"`), more(`"more":1,"MORE":2`), more(`"more":{"TYPE":1}`),
		}, "\n", nil, ""},
		{"one line of each kind", []string{good, broken, "", number, good, more(`"TYPE":"ACHIEVED"`)}, "\n",
			[]string{"2 does not parse", "4 a value of the wrong kind", "6 a known name in other letters"}, "3"},
		{"a null is of the wrong kind", []string{good, strings.Replace(good, `"alpha:PASS"`, "null", 1)}, "\n",
			[]string{"2 a value of the wrong kind"}, "1"},
		{"a last line that broke off", []string{good, good, broken}, "", []string{"3 does not parse"}, "1"},
		{"more than five", []string{
			good, "null", more(`"scorer_id":7`), more("\"\u017feq\":1000"), more("\"idempotency_\u212aey\":\"other\""), more(`"TYPE":7`), broken, number,
		}, "\n", []string{"2 does not parse", "3 a value of the wrong kind", "4 a known name in other letters",
			"5 a known name in other letters", "6 a known name in other letters"}, "7"},
	} {
		dir := t.TempDir()
		for name, text := range map[string]string{"events.jsonl": strings.Join(c.lines, "\n") + c.end, "idempotency.jsonl": ""} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(bin)
		// There is no such port, so the server ends where it would begin to listen.
		cmd.Env = append(os.Environ(), "INTENT_DATA_DIR="+dir, "INTENT_ADDR=127.0.0.1:99999", "INTENT_SPEC_DIR=", "INTENT_TRUST_ROOT=")
		raw, _ := cmd.CombinedOutput()
		out := strings.ReplaceAll(string(raw), dir, "")
		if !strings.Contains(out, "listening on") {
			t.Fatalf("%s: the server did not come so far:\n%s", c.name, out)
		}

		var notices []string
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "feed") {
				notices = append(notices, line)
			}
		}
		if c.want == nil && len(notices) == 0 {
			continue
		}
		if c.want == nil || len(notices) != 1 {
			t.Errorf("%s: %d lines of the log name the feed %q, want %d", c.name, len(notices), notices, min(1, len(c.want)))
			continue
		}
		var got []string
		for _, m := range numberAndWhy.FindAllStringSubmatch(notices[0], -1) {
			got = append(got, m[1]+" "+m[2])
		}
		before := numberAndWhy.Split(notices[0], 2)[0]
		if !strings.Contains(notices[0], "A write that broke off leaves only lines that do not parse; a verifier checks the file") {
			t.Errorf("%s: %q\ndoes not say what a write that broke off leaves, and that a verifier checks the file", c.name, notices[0])
		}
		if !slices.Equal(got, c.want) || !regexp.MustCompile(`\b`+c.count+`\b`).MatchString(before) {
			t.Errorf("%s: %q\nsays of single lines %q\nwant %q, and before them that it is %s in all", c.name, notices[0], got, c.want, c.count)
		}
	}

	// What the store of used keys has to say stands in the same log (§7.2).
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "idempotency.jsonl"), []byte("{\"key\":\"half"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "INTENT_DATA_DIR="+dir, "INTENT_ADDR=127.0.0.1:99999", "INTENT_SPEC_DIR=", "INTENT_TRUST_ROOT=")
	if out, _ := cmd.CombinedOutput(); !strings.Contains(string(out), "1 line(s) of idempotency.jsonl broke off") {
		t.Errorf("the log does not say that a line of idempotency.jsonl broke off:\n%s", out)
	}
}
