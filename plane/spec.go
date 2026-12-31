package plane

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Posture is the enforcement posture carried INSIDE the signed payload.
// Promotion from shadow to enforce is a NEW attestation with a NEW hash — an
// authority act, never a config toggle (governance decision Proposed, not
// ratified; ROADMAP R3's only permitted shadow shape).
type Posture string

const (
	PostureEnforce Posture = "enforce"
	PostureShadow  Posture = "shadow"
)

// CriterionSpec is one machine-checkable criterion of an attested spec.
type CriterionSpec struct {
	Name       string  `json:"name"`
	Threshold  float64 `json:"threshold"`
	Volatility string  `json:"volatility"` // "stable" | "volatile"
}

// SourcePin binds a drafted value to the policy passage it came from:
// passage_sha256 is sha256 over the exact passage bytes the author read.
type SourcePin struct {
	Name          string `json:"name"`
	PassageSHA256 string `json:"passage_sha256"`
}

// NamedUnknown is an unmapped provision surfaced by the authoring role rather
// than silently omitted.
type NamedUnknown struct {
	ProvisionID   string `json:"provision_id"`
	PassageSHA256 string `json:"passage_sha256"`
	Note          string `json:"note,omitempty"`
}

// HumanJudgment is a deliberately-unquantified obligation routed to a
// human-judgment check instead of an invented number. A spec carrying any
// unresolved human-judgment entry NEVER authorizes: the gate refuses it
// `unevaluable:human-judgment:<name>` — abstention as a success state (P6).
type HumanJudgment struct {
	Name          string `json:"name"`
	PassageSHA256 string `json:"passage_sha256"`
}

// SpecPayload is the payload of a spec envelope. Its raw bytes are the content
// address: intent_spec_hash = sha256(payload bytes). Drafts share this shape
// unsigned; attestation wraps the same bytes in an envelope.
type SpecPayload struct {
	SpecVersion   int             `json:"spec_version"`
	ActionClass   string          `json:"action_class"`
	Posture       Posture         `json:"enforcement_posture"`
	Criteria      []CriterionSpec `json:"criteria"`
	SourcePins    []SourcePin     `json:"source_pins,omitempty"`
	NamedUnknowns []NamedUnknown  `json:"named_unknowns,omitempty"`
	HumanJudgment []HumanJudgment `json:"human_judgment,omitempty"`
	// Unit, when present, makes this a unit specification: it resolves only
	// under the record of that unit and version (§2.6, unit records).
	Unit *UnitRef `json:"unit,omitempty"`
}

// UnitRef is the unit member of a spec payload: a unit's name and the version
// of its record.
type UnitRef struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
}

// MaxUnitVersion is the greatest unit version (§2.6): the largest value an int
// holds on every build, so that no two builds part on a unit version.
const MaxUnitVersion = 2147483647

var unitNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func (u UnitRef) check() error {
	if !unitNameRe.MatchString(u.Name) {
		return fmt.Errorf("unit name %q: want 1 to 63 of a-z, 0-9 and '-', not starting with '-'", u.Name)
	}
	if u.Version < 1 || u.Version > MaxUnitVersion {
		return fmt.Errorf("unit version %d: want an integer from 1 to %d", u.Version, MaxUnitVersion)
	}
	return nil
}

// ParseSpecPayload parses verified payload bytes. Unknown fields refuse (the
// payload is a contract surface like the wire: version skew fails loudly).
// Name rules (§2.6, 2026-09-22) are enforced here so that no seal point —
// attest, publish, resolve — can carry a payload whose names would defeat
// the refusal classifier (§2.7) or hide a duplicate under the thin-spec
// defense. Zero criteria still parse: thinness is the gate's refusal.
// The rule that a payload has one reading (§2.6, 2026-12-30) is enforced here
// too: whoever reads a draft in another program finds the members and lists that
// count at the gate. §5.4, claim 26, says what this leaves open.
func ParseSpecPayload(b []byte) (SpecPayload, error) {
	return parseSpec(b, oneReading)
}

// parseSpec parses a payload that passes reading: oneReading, or for PayloadUnit
// readingBefore.
func parseSpec(b []byte, reading func([]byte) error) (SpecPayload, error) {
	var p SpecPayload
	dec := jsonDecoderStrict(b)
	if err := dec.Decode(&p); err != nil {
		return SpecPayload{}, fmt.Errorf("plane: spec payload: %w", err)
	}
	if err := reading(b); err != nil {
		return SpecPayload{}, fmt.Errorf("plane: spec payload: %w", err)
	}
	if err := validateNames(p); err != nil {
		return SpecPayload{}, err
	}
	// The unit member has one strict form (§2.6, rows P1 to P3). The decoder
	// alone is not enough: it reads a null as no unit.
	if err := checkUnitMember(b); err != nil {
		return SpecPayload{}, fmt.Errorf("plane: spec payload: %w", err)
	}
	if p.Unit != nil {
		if err := p.Unit.check(); err != nil {
			return SpecPayload{}, fmt.Errorf("plane: spec payload: %w", err)
		}
	}
	return p, nil
}

// member is one member of a JSON object as written: its name, with any escape
// resolved, and its raw value.
type member struct {
	name  string
	value json.RawMessage
}

// objectMembers returns the members of the first JSON value in b, in order,
// and whether anything follows that value. A value that is not an object has
// no members.
func objectMembers(b []byte) (members []member, trailing bool, err error) {
	dec := json.NewDecoder(bytesReader(b))
	open, err := dec.Token()
	if err != nil {
		return nil, false, err
	}
	if open != json.Delim('{') {
		return nil, false, nil
	}
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return nil, false, err
		}
		m := member{name: fmt.Sprint(name)}
		if err := dec.Decode(&m.value); err != nil {
			return nil, false, err
		}
		members = append(members, m)
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, false, err
	}
	_, err = dec.Token()
	return members, err != io.EOF, nil
}

// oneReading refuses a payload that another reader could take for another policy
// (§2.6): the decoder takes a name in any letter case, of two it takes the last
// or mixes both, it does not read on after the object, a threshold that is not
// there it reads as 0, and a byte that is not UTF-8 as U+FFFD.
func oneReading(b []byte) error {
	if !utf8.Valid(b) {
		return errors.New("the payload is not valid UTF-8")
	}
	if err := exactNames(b); err != nil {
		return err
	}
	members, follows, err := objectMembers(b)
	switch {
	case err != nil:
		return err
	case follows:
		return errors.New("something follows the policy")
	case !bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")): // null, which the decoder takes
		return errors.New("the payload is not a JSON object")
	}
	for _, m := range members {
		if m.name != "criteria" {
			continue
		}
		var criteria []json.RawMessage
		if err := json.Unmarshal(m.value, &criteria); err != nil {
			return err
		}
		for i, c := range criteria {
			if err := exactMembers(c, "name", "threshold", "volatility"); err != nil {
				return fmt.Errorf("criteria[%d]: %w", i, err)
			}
		}
	}
	return nil
}

// exactNames refuses the first JSON value in raw if a member, at any depth, is
// not spelled as §2.6 has it or stands twice in its object.
func exactNames(raw []byte) error {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		for _, value := range list {
			if err := exactNames(value); err != nil {
				return err
			}
		}
		return nil
	}
	members, _, err := objectMembers(raw)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, m := range members {
		if right := rightName(m.name); m.name != right {
			return fmt.Errorf("%q is not %q", m.name, right)
		}
		if seen[m.name] {
			return fmt.Errorf("%q stands twice", m.name)
		}
		seen[m.name] = true
		if err := exactNames(m.value); err != nil {
			return err
		}
	}
	return nil
}

// rightName is the name of §2.6 that the strict decoder took name for. All of
// them are in lower case, and it takes no others. By way of the upper case,
// since U+017F, which it takes for an s, is a small letter itself.
func rightName(name string) string { return strings.ToLower(strings.ToUpper(name)) }

// readingBefore is what stood in the place of oneReading before 2026-12-30. It
// holds a unit specification alone to one reading, and of that only the members
// unit and spec_version and what follows the object.
func readingBefore(b []byte) error {
	members, follows, err := objectMembers(b)
	if err != nil {
		return err
	}
	spelled := map[string][]string{}
	for _, m := range members {
		right := rightName(m.name)
		spelled[right] = append(spelled[right], m.name)
	}
	if spelled["unit"] == nil {
		return nil
	}
	for _, name := range []string{"unit", "spec_version"} {
		if !slices.Equal(spelled[name], []string{name}) {
			return fmt.Errorf("%q does not stand there once, spelled so", name)
		}
	}
	if follows {
		return errors.New("something follows the policy")
	}
	return nil
}

// checkUnitMember refuses a payload of row P3 (§2.6): one with a member unit
// that is not in the form of row P2. Where unit is named, neither it nor
// spec_version repeats or is spelled otherwise: parseSpec has asked reading first.
func checkUnitMember(b []byte) error {
	members, _, err := objectMembers(b)
	if err != nil {
		return err
	}
	values := map[string]json.RawMessage{}
	for _, m := range members {
		values[m.name] = m.value
	}
	unit, named := values["unit"]
	if !named {
		return nil
	}
	if err := exactMembers(unit, "name", "version"); err != nil {
		return fmt.Errorf("unit member: %w", err)
	}
	// As written: what the decoder makes of another number depends on the size
	// of an int.
	if string(values["spec_version"]) != "1" {
		return errors.New("a unit specification has the member \"spec_version\", the digit 1")
	}
	return nil
}

// exactMembers refuses unless raw is one JSON object holding exactly the
// members want, each once, spelled so, none null, and nothing after it.
func exactMembers(raw []byte, want ...string) error {
	members, trailing, err := objectMembers(raw)
	if err != nil {
		return err
	}
	if trailing {
		return errors.New("a value follows the object")
	}
	seen := map[string]bool{}
	for _, m := range members {
		switch {
		case !slices.Contains(want, m.name):
			return fmt.Errorf("unknown member %q", m.name)
		case seen[m.name]:
			return fmt.Errorf("member %q repeats", m.name)
		case string(m.value) == "null":
			return fmt.Errorf("member %q is null", m.name)
		}
		seen[m.name] = true
	}
	for _, name := range want {
		if !seen[name] {
			return fmt.Errorf("no member %q; want an object with the members %s", name, strings.Join(want, ", "))
		}
	}
	return nil
}

// validateNames: every criterion and human-judgment name is non-empty,
// contains no ':' (the refusal-classification separator), and is unique
// within its list.
func validateNames(p SpecPayload) error {
	check := func(kind string, names []string) error {
		seen := make(map[string]bool, len(names))
		for _, n := range names {
			switch {
			case n == "":
				return fmt.Errorf("plane: spec payload: empty %s name", kind)
			case strings.Contains(n, ":"):
				return fmt.Errorf("plane: spec payload: %s name %q contains ':'", kind, n)
			case seen[n]:
				return fmt.Errorf("plane: spec payload: duplicate %s name %q", kind, n)
			}
			seen[n] = true
		}
		return nil
	}
	crit := make([]string, len(p.Criteria))
	for i, c := range p.Criteria {
		crit[i] = c.Name
	}
	if err := check("criterion", crit); err != nil {
		return err
	}
	hj := make([]string, len(p.HumanJudgment))
	for i, h := range p.HumanJudgment {
		hj[i] = h.Name
	}
	return check("human_judgment", hj)
}

// RevocationPayload is the payload of a signed revocation tombstone.
type RevocationPayload struct {
	Revoke string `json:"revoke"` // the spec hash being revoked
	Ref    string `json:"ref"`    // reason reference carried into `revoked:<ref>`
}

// noReason is the reference read from a tombstone that was signed without one.
const noReason = "no-reason-given"

// ParseRevocationPayload parses verified tombstone payload bytes. A blank
// reference is read as noReason and is not an error: RevokedRef ignores what
// this refuses, so an error would lift the revocation.
func ParseRevocationPayload(b []byte) (RevocationPayload, error) {
	var p RevocationPayload
	dec := jsonDecoderStrict(b)
	if err := dec.Decode(&p); err != nil {
		return RevocationPayload{}, fmt.Errorf("plane: revocation payload: %w", err)
	}
	if strings.TrimSpace(p.Ref) == "" {
		p.Ref = noReason
	}
	return p, nil
}

func jsonDecoderStrict(b []byte) *json.Decoder {
	dec := json.NewDecoder(bytesReader(b))
	dec.DisallowUnknownFields()
	return dec
}
