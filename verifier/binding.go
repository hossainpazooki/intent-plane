package verifier

import (
	"fmt"
	"regexp"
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
	boundForm = `\A\{"binding_version":1` +
		`,"intent_spec_hash":"(` + textChar + `*)"` +
		`,"rule_artifact_hash":"(` + textChar + `*)"` +
		`,"approving_keyid":"` + textChar + `*"` +
		`,(?:"unit":"","unit_version":0,"unit_record":"","owner_keyid":""` +
		`|"unit":"[a-z0-9][a-z0-9-]{0,62}","unit_version":([1-9][0-9]{0,9}),"unit_record":"[0-9a-f]{64}","owner_keyid":"` + textChar + `+")` +
		`,"action_digest":"((?:[0-9a-f]{64})?)"\}\z`
)

var (
	boundFormRe    = regexp.MustCompile(boundForm)
	boundVersionRe = regexp.MustCompile(`\A\{"binding_version":([1-9][0-9]*),`)
)

// maxUnitVersion is the greatest version a unit can have (§2.6).
const maxUnitVersion = 2147483647

// The word at the end of a verified grant's line: how much of the grant its
// BOUND record covers.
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
	if m := boundVersionRe.FindStringSubmatch(text); m != nil && m[1] != "1" {
		return Finding{id, Unverifiable, "bound-version"}
	}
	m := boundFormRe.FindStringSubmatch(text)
	if m == nil {
		return Finding{id, Refuted, "bound-form"}
	}
	spec, rule, version, digest := m[1], m[2], m[3], m[4]
	if v, _ := strconv.ParseInt(version, 10, 64); v > maxUnitVersion {
		return Finding{id, Refuted, "bound-form"}
	}
	if spec != quoted(last.IntentSpecHash) {
		return Finding{id, Refuted, "bound-spec-mismatch"}
	}
	if rule != quoted(last.RuleArtifactHash) {
		return Finding{id, Refuted, "bound-rule-mismatch"}
	}
	if digest == "" {
		return Finding{id, Verified, grantBound}
	}
	if !strings.HasSuffix(last.IdempotencyKey, ":"+digest) {
		return Finding{id, Refuted, "bound-digest-mismatch"}
	}
	return Finding{id, Verified, grantBoundAction}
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
