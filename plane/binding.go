package plane

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Binding is what a grant was made under: the detail of the BOUND record that
// stands directly before its ACHIEVED record (CONTRACT.md §2.3). What does not
// apply is empty.
type Binding struct {
	Version          int    `json:"binding_version"` // 1 or 2; the gate writes 2
	IntentSpecHash   string `json:"intent_spec_hash"`
	RuleArtifactHash string `json:"rule_artifact_hash"`
	ApprovingKeyID   string `json:"approving_keyid"`
	Unit             string `json:"unit"`
	UnitVersion      int    `json:"unit_version"`
	UnitRecord       string `json:"unit_record"` // the unit record's address
	OwnerKeyID       string `json:"owner_keyid"`
	ActionDigest     string `json:"action_digest"`

	// Version 2 alone. TrustRoot is the SHA-256 of the trust root's file. An entry
	// of ScorerSaysGiven is a criterion's name and what the scorer said, at
	// declaration and at dispatch, of whether it gave the rule code the action.
	TrustRoot       string      `json:"trust_root"`
	ScorerSaysGiven [][3]string `json:"scorer_says_given"`
}

// Text writes b in the one form of its version. The verifiers read it with a
// reading of their own (§9.1), so a change here is a change of the contract.
func (b Binding) Text() string {
	text := `{"binding_version":` + strconv.Itoa(b.Version) +
		`,"intent_spec_hash":` + quote(b.IntentSpecHash) +
		`,"rule_artifact_hash":` + quote(b.RuleArtifactHash) +
		`,"approving_keyid":` + quote(b.ApprovingKeyID) +
		`,"unit":` + quote(b.Unit) +
		`,"unit_version":` + strconv.Itoa(b.UnitVersion) +
		`,"unit_record":` + quote(b.UnitRecord) +
		`,"owner_keyid":` + quote(b.OwnerKeyID) +
		`,"action_digest":` + quote(b.ActionDigest)
	if b.Version == 1 {
		return text + `}`
	}
	entries := make([]string, len(b.ScorerSaysGiven))
	for n, e := range b.ScorerSaysGiven {
		entries[n] = `[` + quote(e[0]) + `,` + quote(e[1]) + `,` + quote(e[2]) + `]`
	}
	return text + `,"trust_root":` + quote(b.TrustRoot) + `,"scorer_says_given":[` + strings.Join(entries, ",") + `]}`
}

// ParseBinding reads the detail of a BOUND record and refuses any text but the
// one that Text writes. It does not check the feed that the record came from.
func ParseBinding(text string) (Binding, error) {
	var b Binding
	if err := jsonDecoderStrict([]byte(text)).Decode(&b); err != nil {
		return Binding{}, fmt.Errorf("plane: binding: %w", err)
	}
	// Another text: a member twice, left out, null or in another order; a space; an
	// entry of two texts or of four, which the decoder takes for one of three.
	if b.Version != 1 && b.Version != 2 || b.Text() != text {
		return Binding{}, errors.New("plane: binding: not in its one form")
	}
	if b.Version == 2 {
		if err := b.checkVersion2(); err != nil {
			return Binding{}, fmt.Errorf("plane: binding: %w", err)
		}
	}
	if b.ActionDigest != "" && !hashRe.MatchString(b.ActionDigest) {
		return Binding{}, errors.New("plane: binding: action_digest is not 64 lowercase hex digits")
	}
	if b.Unit == "" && b.UnitVersion == 0 && b.UnitRecord == "" && b.OwnerKeyID == "" {
		return b, nil
	}
	if err := (UnitRef{Name: b.Unit, Version: b.UnitVersion}).check(); err != nil || !hashRe.MatchString(b.UnitRecord) || b.OwnerKeyID == "" {
		return Binding{}, errors.New("plane: binding: its unit, version, record and owner are not all given")
	}
	return b, nil
}

// checkVersion2 holds the members of version 2 to what §9.1 calls their form.
func (b Binding) checkVersion2() error {
	if !hashRe.MatchString(b.TrustRoot) {
		return errors.New("trust_root is not 64 lowercase hex digits")
	}
	if len(b.ScorerSaysGiven) == 0 {
		return errors.New("scorer_says_given has no entry")
	}
	words := []string{"yes", "no", "unsaid"}
	if b.ScorerSaysGiven[0][1] == "forced" { // no scorer was asked, so none for any criterion
		words = []string{"forced"}
	}
	var p SpecPayload
	for _, e := range b.ScorerSaysGiven {
		if !slices.Contains(words, e[1]) || e[2] != "" && !slices.Contains(words, e[2]) {
			return fmt.Errorf("scorer_says_given has the words %q and %q for %q", e[1], e[2], e[0])
		}
		p.Criteria = append(p.Criteria, CriterionSpec{Name: e[0]})
	}
	return validateNames(p) // a criterion's name is held to the policy's own rule
}

// quote writes a JSON string in printable ASCII, each character in one way.
// encoding/json has more than one, and others than other languages have.
func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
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
	b.WriteByte('"')
	return b.String()
}
