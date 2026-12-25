package unitrecord_test

import (
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/planetable/unitrecord"
)

// Every member of a statement is required. These are the forms TestStatementShape
// leaves out, each refused by the check that names it.
func TestStatementRequiredMembers(t *testing.T) {
	const answers, amplifier = "want the three answers", "an amplifier needs a name"
	for _, tc := range []struct {
		name    string
		version int
		text    string
		says    string
	}{
		{"chooses_own_steps is missing", 1, with(t, `"chooses_own_steps": true, `, ``), answers},
		{"chooses_own_steps is null", 1, with(t, `"chooses_own_steps": true`, `"chooses_own_steps": null`), answers},
		{"pursues_goal_with_tools is missing", 1, with(t, `, "pursues_goal_with_tools": true`, ``), answers},
		{"pursues_goal_with_tools is null", 1, with(t, `"pursues_goal_with_tools": true`, `"pursues_goal_with_tools": null`), answers},
		{"issued_on is missing", 1, with(t, `"issued_on": "2026-12-23", `, ``), "want issued_on"},
		{"an amplifier with no name", 1, with(t, `"amplifiers": []`, `"amplifiers": [{"reason": "two agents hand work over"}]`), amplifier},
		{"previous_record in upper-case hex", 2, with(t, `"previous_record": ""`, `"previous_record": "`+strings.Repeat("A", 64)+`"`), "64 lower-case hex"},
	} {
		_, err := unitrecord.StatementOf(payload(tc.version, tc.text))
		if err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: err = %v, want one that says %q", tc.name, err, tc.says)
		}
	}
}

// Draft holds its own output to the plane's parser, and that parser refuses
// bytes that are not valid UTF-8. This package has no check of its own for it.
func TestDraftRefusesAStatementThatIsNotUTF8(t *testing.T) {
	specs := []string{strings.Repeat("a", 64)}
	if _, err := unitrecord.Draft("desk-1", 1, "k", specs, []byte(good)); err != nil {
		t.Fatalf("the good statement: %v", err)
	}
	text := with(t, `"head of cash desk"`, "\"head of cash desk\xff\"")
	if _, err := unitrecord.Draft("desk-1", 1, "k", specs, []byte(text)); err == nil || !strings.Contains(err.Error(), "not valid UTF-8") {
		t.Errorf("a title that holds the byte 0xFF: err = %v, want one that says not valid UTF-8", err)
	}
}
