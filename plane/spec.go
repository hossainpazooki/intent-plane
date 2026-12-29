package plane

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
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
func ParseSpecPayload(b []byte) (SpecPayload, error) {
	var p SpecPayload
	dec := jsonDecoderStrict(b)
	if err := dec.Decode(&p); err != nil {
		return SpecPayload{}, fmt.Errorf("plane: spec payload: %w", err)
	}
	if err := validateNames(p); err != nil {
		return SpecPayload{}, err
	}
	// The unit member has one strict form (§2.6, rows P1 to P3). The decoder
	// alone is not enough: it matches names in any letter case and lets the
	// last of a repeated member win, so a null could hide a unit.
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

// checkUnitMember refuses a payload of row P3: one whose object names a member
// "unit" in any letter case without holding it in the one form of row P2. A
// payload that names none is row P1 and is left to the other rules, whatever
// follows its object.
func checkUnitMember(b []byte) error {
	members, trailing, err := objectMembers(b)
	if err != nil {
		return err
	}
	var units []member
	for _, m := range members {
		if strings.EqualFold(m.name, "unit") {
			units = append(units, m)
		}
	}
	switch {
	case len(units) == 0:
		return nil
	case len(units) > 1:
		return errors.New("the unit member repeats")
	case units[0].name != "unit":
		return fmt.Errorf("member %q is not spelled \"unit\"", units[0].name)
	case trailing:
		return errors.New("a value follows a payload that carries a unit member")
	}
	if err := exactMembers(units[0].value, "name", "version"); err != nil {
		return fmt.Errorf("unit member: %w", err)
	}
	return checkSpecVersion(members)
}

// checkSpecVersion refuses a unit specification unless exactly one of its
// members is named spec_version, spelled so, and holds the digit 1 (§2.6, row
// P2). It reads the member as written: what the decoder makes of another number
// depends on the size of an int, and of a repeated member it keeps the last.
// EqualFold matches every spelling the decoder does.
func checkSpecVersion(members []member) error {
	var found []member
	for _, m := range members {
		if strings.EqualFold(m.name, "spec_version") {
			found = append(found, m)
		}
	}
	if len(found) != 1 || found[0].name != "spec_version" || string(found[0].value) != "1" {
		return errors.New("a unit specification has exactly one member \"spec_version\", the digit 1")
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
	if len(seen) != len(want) {
		return fmt.Errorf("want an object with the members %s", strings.Join(want, ", "))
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
