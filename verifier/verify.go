// Package verifier is the independent ex-post examiner of the durable feed
// (CONTRACT.md §1.1 verifier role, §9.1). It re-derives every commitment the
// feed makes — per-intent trajectory hashes, sequence contiguity, the
// exactly-one-ACHIEVED discipline — WITHOUT trusting the gate: this tree
// imports nothing from the module outside itself (§7.1), so its reading of
// the §6 hash encoding and the §2.3 record shape is a genuinely second
// implementation. Its Python twin (pyverifier/verify.py) is held to the same
// reading by the §9.1 feed fixtures.
//
// Verdicts are tri-state like the gate it audits: VERIFIED / REFUTED /
// UNVERIFIABLE, and unevaluable never collapses into pass — an empty feed, an
// unparseable non-trailing line, an unknown event type, or a run that holds no
// hash and no approval is UNVERIFIABLE, never VERIFIED. REFUTED is reserved for
// what contradicts itself (a committed hash that fails recomputation, an approval
// without one, a sequence gap, a hash on a non-terminal record, a duplicated
// ACHIEVED, a grant whose records disagree on what it was made under).
package verifier

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Verdict is the tri-state outcome of one check scope.
type Verdict string

const (
	Verified     Verdict = "VERIFIED"
	Refuted      Verdict = "REFUTED"
	Unverifiable Verdict = "UNVERIFIABLE"
)

// record mirrors the §2.3 wire shape by a SECOND declaration — deliberately
// not imported from core/internal/durable. Unknown fields are ignored
// (forward-compatible read); missing detail decodes as "".
type record struct {
	Seq              int64
	IntentSeq        int64
	IntentID         string
	Type             string
	Detail           string
	ScorerID         string
	IdempotencyKey   string
	RuleArtifactHash string
	IntentSpecHash   string
	TrajectoryHash   string
}

// knownMembers are the names of §2.3. One that is added there is added here and
// in the twin, and is none of the others in other letters.
var knownMembers = map[string]bool{
	"seq": true, "intent_seq": true, "intent_id": true, "type": true, "detail": true,
	"scorer_id": true, "idempotency_key": true, "rule_artifact_hash": true,
	"intent_spec_hash": true, "trajectory_hash": true,
}

// knownTypes is the closed §4.2 event-type set; anything else is
// UNVERIFIABLE (never VERIFIED — the verifier does not guess).
var knownTypes = map[string]bool{
	"DECLARED": true, "RESOLVING": true, "ACTIVE": true, "VERIFYING": true,
	"SCORED": true, "RECHECK": true, "UNEVALUABLE": true, "REVOKED": true,
	"IDEMPOTENCY_RESERVED": true, "BOUND": true, "ACHIEVED": true, "FAILED": true,
	"FAILED_AT_DISPATCH": true, "SHADOW_RECORDED": true,
}

// terminalTypes are the record types that may legally sit in terminal
// position carrying the trajectory hash (§2.3 refusal-hash commitment).
var terminalTypes = map[string]bool{
	"ACHIEVED": true, "SHADOW_RECORDED": true, "FAILED": true,
	"FAILED_AT_DISPATCH": true, "UNEVALUABLE": true, "REVOKED": true,
}

// traceTypes are the record types required to carry the three provenance
// fields (§2.3).
var traceTypes = map[string]bool{"ACHIEVED": true, "SHADOW_RECORDED": true}

// Finding is one reported line: a scope ("feed" or an intent id), a verdict,
// and a closed-vocabulary reason. For VERIFIED it is "", or on a grant the words
// that say how much of it is bound and what the scorer said (binding.go).
type Finding struct {
	Scope   string
	Verdict Verdict
	Reason  string
}

// Report is the full result of one verification run.
type Report struct {
	Feed    []Finding // feed-level findings, detection order; empty = clean
	Intents []Finding // one per intent, first-appearance order
	Overall Verdict
}

// trajectoryHash recomputes the §6 canonical encoding over (seq, type,
// detail) triples: <len>:<bytes>\n per field, SHA-256, lowercase hex. Byte
// lengths — Go strings decoded from JSON are UTF-8, so len(s) IS the byte
// length.
func trajectoryHash(recs []record) string {
	h := sha256.New()
	writeField := func(s string) {
		h.Write([]byte(strconv.Itoa(len(s))))
		h.Write([]byte{':'})
		h.Write([]byte(s))
		h.Write([]byte{'\n'})
	}
	for _, r := range recs {
		writeField(strconv.FormatInt(r.IntentSeq, 10))
		writeField(r.Type)
		writeField(r.Detail)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// intField extracts a required integer-LITERAL field ("3", never "3.0" —
// both twins reject non-integer literals identically) with a minimum value.
func intField(m map[string]json.RawMessage, key string, min int64) (int64, bool) {
	raw, ok := m[key]
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n < min {
		return 0, false
	}
	return n, true
}

// strField extracts an optional string field; a present non-string value is a
// shape violation (ok=false). Absent yields "".
func strField(m map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := m[key]
	if !ok {
		return "", true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil || string(raw) == "null" {
		return "", false
	}
	return s, true
}

// foldName takes the letters of a name as §9.1 does, and no others: what a
// library calls lower case or case folding is another set.
func foldName(name string) string {
	return strings.Map(func(c rune) rune {
		switch {
		case 'A' <= c && c <= 'Z':
			return c - 'A' + 'a'
		case c == '\u017f':
			return 's'
		case c == '\u212a':
			return 'k'
		}
		return c
	}, name)
}

// oneReading reports whether every reader takes the names of an object's own
// members alike: none is a known one in other letters, and no two are the same
// but for their letters. The line is an object that parsed; a map would not show
// a name that stands twice.
func oneReading(line string) bool {
	dec := json.NewDecoder(strings.NewReader(line))
	if _, err := dec.Token(); err != nil { // the opening brace
		return false
	}
	seen := map[string]bool{}
	for dec.More() {
		member, err := dec.Token()
		if err != nil {
			return false
		}
		name := member.(string)
		folded := foldName(name)
		if seen[folded] || (knownMembers[folded] && name != folded) {
			return false
		}
		seen[folded] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return false
		}
	}
	return true
}

// parseLine decodes one JSONL line in three phases — parse, the members' names,
// the form of their values — so the twins classify malformed lines identically.
// fault is the reason of the first that failed, or "".
func parseLine(trimmed string) (r record, fault string) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil || m == nil {
		return record{}, "unparseable-line"
	}
	if !oneReading(trimmed) {
		return record{}, "member-name"
	}
	var ok bool
	if r.Seq, ok = intField(m, "seq", 1); !ok {
		return record{}, "bad-record"
	}
	if r.IntentSeq, ok = intField(m, "intent_seq", 0); !ok {
		return record{}, "bad-record"
	}
	for _, f := range []struct {
		key      string
		dst      *string
		required bool
	}{
		{"intent_id", &r.IntentID, true},
		{"type", &r.Type, true},
		{"detail", &r.Detail, false},
		{"scorer_id", &r.ScorerID, false},
		{"idempotency_key", &r.IdempotencyKey, false},
		{"rule_artifact_hash", &r.RuleArtifactHash, false},
		{"intent_spec_hash", &r.IntentSpecHash, false},
		{"trajectory_hash", &r.TrajectoryHash, false},
	} {
		s, ok := strField(m, f.key)
		if !ok || (f.required && s == "") {
			return record{}, "bad-record"
		}
		*f.dst = s
	}
	return r, ""
}

// maxDepth is how deep a line may be nested. A record is flat; the limit is for
// members that a later gate may add, and keeps the answer from depending on how
// deep a language's JSON reader goes.
const maxDepth = 100

func tooDeep(line string) bool {
	depth, inText := 0, false
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case inText && c == '\\':
			i++
		case c == '"':
			inText = !inText
		case inText:
		case c == '{' || c == '[':
			if depth++; depth > maxDepth {
				return true
			}
		case c == '}' || c == ']':
			depth--
		}
	}
	return false
}

// parseFeed splits raw events.jsonl bytes into records, reproducing the §2.3
// read tolerance exactly: lines split on '\n', trailing '\r'/'\n' trimmed,
// blank lines skipped, a torn TRAILING line (nonblank, unparseable, no final
// newline) tolerated. An unparseable line anywhere else, and any line with an odd
// name or of a wrong shape, is a feed-level finding.
func parseFeed(raw []byte) ([]record, []Finding) {
	var recs []record
	var findings []Finding
	lines := strings.Split(string(raw), "\n")
	for idx, line := range lines {
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			continue
		}
		lineno := idx + 1
		tornTail := idx == len(lines)-1 // no final newline: a torn last write
		deep := tooDeep(trimmed)
		r, fault := record{}, "unparseable-line"
		if !deep {
			r, fault = parseLine(trimmed)
		}
		if fault == "" {
			recs = append(recs, r)
			continue
		}
		verdict := Refuted
		if fault == "unparseable-line" {
			if tornTail && !deep {
				continue
			}
			verdict = Unverifiable
		}
		findings = append(findings, Finding{"feed", verdict, fault + ":" + strconv.Itoa(lineno)})
	}
	return recs, findings
}

// verifyIntent runs the per-intent checks in their FIXED order (the twins
// must agree on order, or their first-finding verdicts diverge). recs are the
// intent's records in file order.
func verifyIntent(id string, recs []record) Finding {
	sorted := make([]record, len(recs))
	copy(sorted, recs)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].IntentSeq < sorted[j].IntentSeq })

	// 1. intent_seq contiguity: gap-free 0..n, no duplicates.
	for i, r := range sorted {
		if r.IntentSeq != int64(i) {
			if i > 0 && r.IntentSeq == sorted[i-1].IntentSeq {
				return Finding{id, Refuted, "intent-seq-dup:" + strconv.FormatInt(r.IntentSeq, 10)}
			}
			return Finding{id, Refuted, fmt.Sprintf("intent-seq-gap:%d:%d", r.IntentSeq, i)}
		}
	}
	// 1b. The file holds them in that order.
	for i, r := range recs {
		if r.IntentSeq != int64(i) {
			return Finding{id, Refuted, "intent-seq-order:" + strconv.Itoa(i)}
		}
	}
	// 2. DECLARED first, detail = intent id (the declaration binding).
	if sorted[0].Type != "DECLARED" {
		return Finding{id, Refuted, "missing-declared"}
	}
	if sorted[0].Detail != id {
		return Finding{id, Refuted, "declared-detail-mismatch"}
	}
	// 3. Closed event-type set.
	for _, r := range sorted {
		if !knownTypes[r.Type] {
			return Finding{id, Unverifiable, "unknown-event-type:" + shown(r.Type)}
		}
	}
	// 4. Hash placement: only the terminal-position record may carry one.
	last := sorted[len(sorted)-1]
	for _, r := range sorted[:len(sorted)-1] {
		if r.TrajectoryHash != "" {
			return Finding{id, Refuted, "hash-on-nonterminal:" + strconv.FormatInt(r.IntentSeq, 10)}
		}
	}
	// 5. Terminal hash present (absence = pre-amendment or torn intent:
	// honest abstention, never a pass). No gate since v0.1.0 writes an
	// approval without its hash, so with one the intent is no torn one.
	if last.TrajectoryHash == "" {
		if slices.ContainsFunc(sorted, func(r record) bool { return r.Type == "ACHIEVED" }) {
			return Finding{id, Refuted, "achieved-without-hash"}
		}
		return Finding{id, Unverifiable, "no-terminal-hash"}
	}
	if !terminalTypes[last.Type] {
		return Finding{id, Refuted, "terminal-type:" + last.Type}
	}
	// 6. ACHIEVED discipline: at most one, terminal-position, provenance
	// fields present (same for SHADOW_RECORDED's provenance).
	achieved := 0
	for _, r := range sorted {
		if r.Type == "ACHIEVED" {
			achieved++
		}
	}
	if achieved > 1 {
		return Finding{id, Refuted, "duplicate-achieved"}
	}
	if achieved == 1 && last.Type != "ACHIEVED" {
		return Finding{id, Refuted, "achieved-not-terminal"}
	}
	if traceTypes[last.Type] {
		// Only the fields the gate STRUCTURALLY guarantees: an empty key is
		// refused at declaration and an unresolved spec never reaches
		// ACHIEVED, so these two are nonempty on every grant.
		// rule_artifact_hash is an opaque artifact-plane passthrough that a
		// deployment may legitimately omit — absence is not contradiction
		// (learned live: the verifier's first live run refuted a
		// correct feed on it).
		// Fixed field order — the twins' first-missing-field reasons must
		// agree byte-for-byte, so no map iteration here.
		for _, fv := range [][2]string{
			{"idempotency_key", last.IdempotencyKey},
			{"intent_spec_hash", last.IntentSpecHash},
		} {
			if fv[1] == "" {
				return Finding{id, Refuted, "trace-field-missing:" + last.Type + ":" + fv[0]}
			}
		}
	}
	// 7. The commitment itself: the committed hash must recompute from the
	// records alone.
	if got := trajectoryHash(sorted); got != last.TrajectoryHash {
		return Finding{id, Refuted, "hash-mismatch"}
	}
	// 8. What the committed records say of each other.
	return checkBinding(id, sorted)
}

// Verify runs the full §9.1 check set over raw events.jsonl bytes.
func Verify(raw []byte) Report {
	recs, feedFindings := parseFeed(raw)
	rep := Report{Feed: feedFindings}

	if len(recs) == 0 {
		rep.Feed = append(rep.Feed, Finding{"feed", Unverifiable, "empty"})
	}

	// Global seq: strictly ascending, gap-free from 1, in file order.
	for i, r := range recs {
		if r.Seq != int64(i+1) {
			rep.Feed = append(rep.Feed, Finding{"feed", Refuted, fmt.Sprintf("seq-gap:%d:%d", r.Seq, i+1)})
			break // one report; everything after the first gap is suspect
		}
	}
	// Exactly-one-ACHIEVED per idempotency key, feed-wide.
	seenKey := map[string]bool{}
	for _, r := range recs {
		if r.Type != "ACHIEVED" || r.IdempotencyKey == "" {
			continue
		}
		if seenKey[r.IdempotencyKey] {
			rep.Feed = append(rep.Feed, Finding{"feed", Refuted, "duplicate-achieved-key:" + shown(r.IdempotencyKey)})
		}
		seenKey[r.IdempotencyKey] = true
	}

	// Per-intent checks, first-appearance order.
	byIntent := map[string][]record{}
	var order []string
	for _, r := range recs {
		if _, ok := byIntent[r.IntentID]; !ok {
			order = append(order, r.IntentID)
		}
		byIntent[r.IntentID] = append(byIntent[r.IntentID], r)
	}
	for _, id := range order {
		rep.Intents = append(rep.Intents, verifyIntent(id, byIntent[id]))
	}

	// Aggregate: REFUTED beats UNVERIFIABLE beats VERIFIED.
	rep.Overall = Verified
	for _, f := range append(append([]Finding{}, rep.Feed...), rep.Intents...) {
		switch f.Verdict {
		case Refuted:
			rep.Overall = Refuted
		case Unverifiable:
			if rep.Overall != Refuted {
				rep.Overall = Unverifiable
			}
		}
	}
	return rep
}

// shown writes a text of the feed in printed signs alone, so that none can hide a
// part of the report on a terminal or add a line to it.
func shown(text string) string {
	var b strings.Builder
	for _, c := range text {
		switch {
		case c == '\\':
			b.WriteString(`\\`)
		case '!' <= c && c <= '~':
			b.WriteRune(c)
		default:
			for _, half := range utf16.AppendRune(nil, c) {
				fmt.Fprintf(&b, `\u%04x`, half)
			}
		}
	}
	return b.String()
}

// Render prints the canonical report — the byte surface the twins are held
// to: feed findings first, then one line per intent in first-appearance
// order, then the RESULT line. LF line endings; a reason stands as it is.
func Render(rep Report) string {
	var b strings.Builder
	line := func(f Finding) {
		b.WriteString(f.Scope)
		b.WriteString(" ")
		b.WriteString(string(f.Verdict))
		if f.Reason != "" {
			b.WriteString(" ")
			b.WriteString(f.Reason)
		}
		b.WriteString("\n")
	}
	for _, f := range rep.Feed {
		line(f)
	}
	for _, f := range rep.Intents {
		line(Finding{"intent " + shown(f.Scope), f.Verdict, f.Reason})
	}
	v, r, u := 0, 0, 0
	for _, f := range rep.Intents {
		switch f.Verdict {
		case Verified:
			v++
		case Refuted:
			r++
		case Unverifiable:
			u++
		}
	}
	fmt.Fprintf(&b, "RESULT: %s intents=%d verified=%d refuted=%d unverifiable=%d\n",
		rep.Overall, len(rep.Intents), v, r, u)
	return b.String()
}
