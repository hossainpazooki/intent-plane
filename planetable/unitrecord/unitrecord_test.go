package unitrecord_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/unitrecord"
)

const good = `{
  "accountable": {"title": "head of cash desk", "organization": "Example Bank"},
  "previous_record": "",
  "classification": {"chooses_own_steps": true, "acts_without_a_human": true, "pursues_goal_with_tools": true,
    "operating_model": "agentic"},
  "permitted": ["report valuations for the desk's own trades"],
  "risk": {"agents": [{"name": "reporter", "tier": 2}, {"name": "checker", "tier": 3}], "unit_tier": 3, "amplifiers": []},
  "validity": {"issued_on": "2026-12-23", "valid_until": "2027-06-30"}
}`

// payload is a record payload whose statement is text, for version.
func payload(version int, text string) plane.UnitRecordPayload {
	return plane.UnitRecordPayload{RecordVersion: 1, Unit: "desk-1", Version: version, OwnerKeyID: "k",
		Specs: []string{strings.Repeat("a", 64)}, Statement: json.RawMessage(text)}
}

// with returns the good statement with one piece of its text replaced.
func with(t *testing.T, old, new string) string {
	t.Helper()
	if strings.Count(good, old) != 1 {
		t.Fatalf("%q is not once in the good statement", old)
	}
	return strings.Replace(good, old, new, 1)
}

func TestStatementShape(t *testing.T) {
	s, err := unitrecord.StatementOf(payload(1, good))
	if err != nil {
		t.Fatalf("the good statement: %v", err)
	}
	if s.Accountable.Title != "head of cash desk" || s.Risk.UnitTier != 3 || !*s.Classification.ChoosesOwnSteps {
		t.Fatalf("read as %+v", s)
	}
	for name, text := range map[string]string{
		"an answer of false":           with(t, `"chooses_own_steps": true`, `"chooses_own_steps": false`),
		"a unit tier above its agents": with(t, `"unit_tier": 3, "amplifiers": []`, `"unit_tier": 4, "amplifiers": [{"name": "coordination", "reason": "two agents hand work over"}]`),
		"validity that is not a date":  with(t, `"2027-06-30"`, `"until the desk closes"`),
	} {
		if _, err := unitrecord.StatementOf(payload(1, text)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, text := range map[string]string{
		"an empty object":                 `{}`,
		"an unknown member":               with(t, `"previous_record": ""`, `"previous_record": "", "extra": 1`),
		"an unknown inner member":         with(t, `"unit_tier": 3`, `"unit_tier": 3, "score": 9`),
		"a repeated member":               with(t, `"previous_record": ""`, `"previous_record": "", "previous_record": ""`),
		"a repeated inner member":         with(t, `"unit_tier": 3`, `"unit_tier": 4, "unit_tier": 3`),
		"a mis-cased member":              with(t, `"permitted"`, `"Permitted"`),
		"a member in another alphabet":    with(t, `"risk"`, `"ri\u017fk"`),
		"no accountable title":            with(t, `"head of cash desk"`, `""`),
		"no accountable organization":     with(t, `, "organization": "Example Bank"`, ``),
		"no previous_record":              with(t, `"previous_record": "",`, ``),
		"a null previous_record":          with(t, `"previous_record": ""`, `"previous_record": null`),
		"version 1 with a version before": with(t, `"previous_record": ""`, `"previous_record": "`+strings.Repeat("a", 64)+`"`),
		"an unanswered question":          with(t, `"acts_without_a_human": true, `, ``),
		"a null answer":                   with(t, `"acts_without_a_human": true`, `"acts_without_a_human": null`),
		"no operating model":              with(t, `"agentic"`, `""`),
		"an empty permitted set":          with(t, `["report valuations for the desk's own trades"]`, `[]`),
		"an empty permitted entry":        with(t, `["report valuations for the desk's own trades"]`, `[""]`),
		"no agents":                       with(t, `[{"name": "reporter", "tier": 2}, {"name": "checker", "tier": 3}]`, `[]`),
		"an agent with no name":           with(t, `"name": "reporter"`, `"name": ""`),
		"two agents of one name":          with(t, `"name": "reporter"`, `"name": "checker"`),
		"agent tier 0":                    with(t, `"tier": 2`, `"tier": 0`),
		"agent tier 5":                    with(t, `"tier": 2`, `"tier": 5`),
		"unit tier 0":                     with(t, `"unit_tier": 3`, `"unit_tier": 0`),
		"unit tier 5":                     with(t, `"unit_tier": 3`, `"unit_tier": 5`),
		"a unit tier below an agent's":    with(t, `"unit_tier": 3`, `"unit_tier": 2`),
		"no amplifiers member":            with(t, `, "amplifiers": []`, ``),
		"an amplifier with no reason":     with(t, `"amplifiers": []`, `"amplifiers": [{"name": "coordination", "reason": ""}]`),
		"no valid_until":                  with(t, `, "valid_until": "2027-06-30"`, ``),
		"a date that is a number":         with(t, `"2026-12-23"`, `20261223`),
	} {
		if _, err := unitrecord.StatementOf(payload(1, text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestVersionBeforeIsAnAddressAfterVersionOne(t *testing.T) {
	addressed := with(t, `"previous_record": ""`, `"previous_record": "`+strings.Repeat("a", 64)+`"`)
	if _, err := unitrecord.StatementOf(payload(2, addressed)); err != nil {
		t.Errorf("version 2 with an address: %v", err)
	}
	for name, text := range map[string]string{
		"no address":  good,
		"a short one": with(t, `"previous_record": ""`, `"previous_record": "abc"`),
	} {
		if _, err := unitrecord.StatementOf(payload(2, text)); err == nil {
			t.Errorf("version 2 with %s: accepted", name)
		}
	}
}
