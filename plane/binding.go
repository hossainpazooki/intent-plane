package plane

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Binding is what a grant was made under: the detail of the BOUND record that
// stands directly before its ACHIEVED record (CONTRACT.md §2.3). What does not
// apply is empty.
type Binding struct {
	IntentSpecHash   string `json:"intent_spec_hash"`
	RuleArtifactHash string `json:"rule_artifact_hash"`
	ApprovingKeyID   string `json:"approving_keyid"`
	Unit             string `json:"unit"`
	UnitVersion      int    `json:"unit_version"`
	UnitRecord       string `json:"unit_record"` // the unit record's address
	OwnerKeyID       string `json:"owner_keyid"`
	ActionDigest     string `json:"action_digest"`
}

// bindingVersion is the one version there is.
const bindingVersion = 1

// Text writes b in its one form. The verifiers read it with a reading of their
// own (§9.1), so a change here is a change of the contract.
func (b Binding) Text() string {
	return `{"binding_version":` + strconv.Itoa(bindingVersion) +
		`,"intent_spec_hash":` + quote(b.IntentSpecHash) +
		`,"rule_artifact_hash":` + quote(b.RuleArtifactHash) +
		`,"approving_keyid":` + quote(b.ApprovingKeyID) +
		`,"unit":` + quote(b.Unit) +
		`,"unit_version":` + strconv.Itoa(b.UnitVersion) +
		`,"unit_record":` + quote(b.UnitRecord) +
		`,"owner_keyid":` + quote(b.OwnerKeyID) +
		`,"action_digest":` + quote(b.ActionDigest) + `}`
}

// ParseBinding reads the detail of a BOUND record and refuses any text but the
// one that Text writes. It does not check the feed that the record came from.
func ParseBinding(text string) (Binding, error) {
	var read struct {
		Version int `json:"binding_version"`
		Binding
	}
	if err := jsonDecoderStrict([]byte(text)).Decode(&read); err != nil {
		return Binding{}, fmt.Errorf("plane: binding: %w", err)
	}
	b := read.Binding
	if b.Text() != text { // a member twice, left out, null or in another order; a space; another version
		return Binding{}, errors.New("plane: binding: not in its one form")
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
