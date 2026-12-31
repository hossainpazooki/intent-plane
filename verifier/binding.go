package verifier

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// The detail of a grant's BOUND record has one form (CONTRACT.md §2.3), and
// this pattern is that form, character by character: the Python twin holds the
// same text, so the two cannot take a sloppy one differently, as two JSON
// parsers would.
const (
	// Printable ASCII as it is, '"' and '\' with a backslash, and every other
	// character as \u and four digits, two of them for one beyond U+FFFF.
	textChar = `(?:[ !#-\[\]-~]|\\["\\]|\\u(?:00(?:[01][0-9a-f]|7f|[89a-f][0-9a-f])|0[1-9a-f][0-9a-f]{2}|` +
		`[1-9abcef][0-9a-f]{3}|d[0-7][0-9a-f]{2}|d[89ab][0-9a-f]{2}\\ud[c-f][0-9a-f]{2}))`
	// One entry of scorer_says_given: a name, and the words of the two phases.
	entryForm = `\["(` + textChar + `+)","(yes|no|unsaid|forced)","((?:yes|no|unsaid|forced)?)"\]`
	// Version 1 ends behind the digest.
	boundForm = `\A\{"binding_version":([12])` +
		`,"intent_spec_hash":"(` + textChar + `*)"` +
		`,"rule_artifact_hash":"(` + textChar + `*)"` +
		`,"approving_keyid":"` + textChar + `*"` +
		`,(?:"unit":"","unit_version":0,"unit_record":"","owner_keyid":""` +
		`|"unit":"[a-z0-9][a-z0-9-]{0,62}","unit_version":([1-9][0-9]{0,9}),"unit_record":"[0-9a-f]{64}","owner_keyid":"` + textChar + `+")` +
		`,"action_digest":"((?:[0-9a-f]{64})?)"` +
		`(?:,"trust_root":"[0-9a-f]{64}","scorer_says_given":(\[` + entryForm + `(?:,` + entryForm + `)*\]))?\}\z`
)

var (
	entryRe     = regexp.MustCompile(entryForm)
	boundFormRe = regexp.MustCompile(boundForm)
	// A version above 2, told by its digits: it can be greater than a number holds.
	laterVersionRe = regexp.MustCompile(`\A\{"binding_version":(?:[3-9]|[1-9][0-9]+),`)
)

// maxUnitVersion is the greatest version a unit can have (§2.6).
const maxUnitVersion = 2147483647

// The word behind the verdict on a verified grant's line: how much of the grant
// its BOUND record covers. One of version 2 has a second word (scorerSays.word).
const (
	grantUnbound     = "grant:unbound"      // no BOUND: from before 2026-12-29
	grantBound       = "grant:bound"        // no digest of the action in it
	grantBoundAction = "grant:bound-action" // the action's digest too
)

// checkBinding compares what an intent's records say of each other (§9.1), once
// its hash recomputed. sorted is not empty and ends in its terminal record.
func checkBinding(id string, sorted []record) Finding {
	n := len(sorted)
	last := sorted[n-1]
	for i, r := range sorted {
		if r.Type == "BOUND" && (last.Type != "ACHIEVED" || i != n-2) {
			return Finding{id, Refuted, "bound-misplaced"}
		}
	}
	if last.Type != "ACHIEVED" {
		return Finding{id, Verified, ""}
	}
	before := sorted[:n-1]
	bound := before[len(before)-1].Type == "BOUND"
	if bound {
		before = before[:len(before)-1]
	}
	reserved := before[len(before)-1] // DECLARED is first, so there is one
	if reserved.Type != "IDEMPOTENCY_RESERVED" || reserved.Detail != last.IdempotencyKey {
		return Finding{id, Refuted, "key-not-reserved"}
	}
	if !bound {
		return Finding{id, Verified, grantUnbound}
	}

	text := sorted[n-2].Detail
	if laterVersionRe.MatchString(text) {
		return Finding{id, Unverifiable, "bound-version"}
	}
	m := boundFormRe.FindStringSubmatch(text)
	if m == nil {
		return Finding{id, Refuted, "bound-form"}
	}
	version, spec, rule, unitVersion, digest, entries := m[1], m[2], m[3], m[4], m[5], m[6]
	says, ok := readEntries(entries)
	if v, _ := strconv.ParseInt(unitVersion, 10, 64); !ok || v > maxUnitVersion || (version == "2") != (entries != "") {
		return Finding{id, Refuted, "bound-form"}
	}
	if spec != quoted(last.IntentSpecHash) {
		return Finding{id, Refuted, "bound-spec-mismatch"}
	}
	if rule != quoted(last.RuleArtifactHash) {
		return Finding{id, Refuted, "bound-rule-mismatch"}
	}
	covers := grantBoundAction
	if digest == "" {
		covers = grantBound
	} else if !strings.HasSuffix(last.IdempotencyKey, ":"+digest) {
		return Finding{id, Refuted, "bound-digest-mismatch"}
	}
	if version == "1" {
		return Finding{id, Verified, covers}
	}
	if fault := says.compare(sorted); fault != "" {
		return Finding{id, Refuted, fault}
	}
	return Finding{id, Verified, covers + " " + says.word()}
}

// scorerSays is what the entries of scorer_says_given say.
type scorerSays struct {
	details map[string][]string // by type, the details that the intent's records have to have, in this order
	words   map[string]bool     // the words that stand in it, the empty one left out
}

// readEntries reads entries that have their form, and checks what the form does
// not show: a name with a colon or twice, and forced beside another word.
func readEntries(entries string) (says scorerSays, ok bool) {
	says = scorerSays{map[string][]string{}, map[string]bool{}}
	names := map[string]bool{}
	for _, e := range entryRe.FindAllStringSubmatch(entries, -1) {
		name, declared, dispatched := e[1], e[2], e[3]
		if names[name] || strings.Contains(name, ":") {
			return says, false
		}
		names[name] = true
		says.details["SCORED"] = append(says.details["SCORED"], name+":PASS")
		says.words[declared] = true
		if dispatched != "" {
			says.details["RECHECK"] = append(says.details["RECHECK"], name+":PASS")
			says.words[dispatched] = true
		}
	}
	return says, !says.words["forced"] || len(says.words) == 1
}

// compare holds the intent's records against the entries. fault is why they
// contradict them, or "": the criteria go before the labels.
func (says scorerSays) compare(sorted []record) (fault string) {
	label := "live"
	if says.words["forced"] {
		label = "forced"
	}
	details := map[string][]string{}
	for _, r := range sorted {
		if r.Type != "SCORED" && r.Type != "RECHECK" {
			continue
		}
		details[r.Type] = append(details[r.Type], quoted(r.Detail))
		if r.ScorerID != label {
			fault = "bound-scorer-id"
		}
	}
	if !maps.EqualFunc(details, says.details, slices.Equal) {
		return "bound-criteria-mismatch"
	}
	return fault
}

// word is what the scorer said of the action's bytes, for the grant's line.
func (says scorerSays) word() string {
	switch {
	case says.words["forced"]:
		return "scorer-says:forced"
	case says.words["yes"] && len(says.words) == 1:
		return "scorer-says:given"
	case says.words["yes"]:
		return "scorer-says:part-given"
	case says.words["no"]:
		return "scorer-says:not-given"
	}
	return "scorer-says:nothing"
}

// quoted is s as the form of §2.3 writes it between its quotation marks.
func quoted(s string) string {
	var b strings.Builder
	for _, c := range s {
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteRune(c)
		case c >= 0x20 && c < 0x7f:
			b.WriteRune(c)
		default:
			for _, unit := range utf16.Encode([]rune{c}) {
				fmt.Fprintf(&b, `\u%04x`, unit)
			}
		}
	}
	return b.String()
}
