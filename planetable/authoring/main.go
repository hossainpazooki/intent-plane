// Command authoring is the AUTHORING role of the plane: it reads a structured
// policy source and drafts a machine-checkable spec payload — every value
// pinned to the sha256 of the exact passage it came from, every unmapped
// provision surfaced as a named unknown rather than a silent omission, every
// deliberately-unquantified obligation routed to a human-judgment entry
// instead of an invented number (a spec carrying an unresolved human-judgment
// entry NEVER authorizes: the gate refuses it, and that abstention is the
// system working — the authority to decide what a rule means never belongs to
// the software).
//
// This role holds no keys. It cannot sign, publish, or activate anything, and
// in-repo that "cannot" is a property of the import graph
// (TestKeyPossessionBoundary): this package may not import planetable/authority.
// HONEST SCOPE: this command is the deterministic CHASSIS of the authoring
// role — the seat where a drafting AI sits. The drafting intelligence itself
// (reading free-text policy prose) is not in this repo; the input here is
// already-structured provisions, and the chassis guarantees the pinning,
// surfacing, and routing behavior around whatever fills the seat.
//
// Usage:
//
//	authoring draft -source <policy.json> -out <draft.json> [-posture shadow|enforce]
//	                [-unit <name> -unit-version <n>]
//	authoring record -unit <name> -version <n> -owner <keyid> -specs <hash,hash,...>
//	                -statement <statement.json> -out <record.json>
//
// With -unit and -unit-version the draft is a unit specification (CONTRACT.md
// §2.6): once attested and published it resolves only under that version's unit
// record. record drafts that record, unsigned, from the hashes and a statement
// whose shape planetable/unitrecord checks; -owner is the id of the key that
// must sign it. Both are drafts like any other: this role still holds no keys.
//
// Each command takes the flags above, each once and with a value. An argument
// it cannot pair, a flag it does not know and a flag given twice are refused
// before any file is written.
//
// Source shape (strict-decoded):
//
//	{"action_class": "...", "provisions": [
//	  {"id": "p1", "passage": "exact policy text ...",
//	   "criterion": {"name": "...", "threshold": 3.5, "volatility": "stable"}},   quantified+mapped
//	  {"id": "p2", "passage": "...", "judgment": {"name": "..."}},                deliberately unquantified
//	  {"id": "p3", "passage": "..."}                                              unmapped -> named unknown
//	]}
//
// New drafts default to SHADOW posture: enforcement is the attester's promotion
// decision, never the author's default.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/unitrecord"
)

type criterionSrc struct {
	Name       string  `json:"name"`
	Threshold  float64 `json:"threshold"`
	Volatility string  `json:"volatility"`
}

type judgmentSrc struct {
	Name string `json:"name"`
}

type provision struct {
	ID        string        `json:"id"`
	Passage   string        `json:"passage"`
	Criterion *criterionSrc `json:"criterion,omitempty"`
	Judgment  *judgmentSrc  `json:"judgment,omitempty"`
}

type policySource struct {
	ActionClass string      `json:"action_class"`
	Provisions  []provision `json:"provisions"`
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "authoring:", err)
	os.Exit(1)
}

func pin(passage string) string {
	sum := sha256.Sum256([]byte(passage))
	return hex.EncodeToString(sum[:])
}

func main() {
	if len(os.Args) < 2 || (os.Args[1] != "draft" && os.Args[1] != "record") {
		fail(fmt.Errorf("usage: authoring draft -source <policy.json> -out <draft.json> [-posture shadow|enforce] [-unit <name> -unit-version <n>]\n" +
			"       authoring record -unit <name> -version <n> -owner <keyid> -specs <hash,...> -statement <statement.json> -out <record.json>"))
	}
	command, known := draftSpec, []string{"-source", "-out", "-posture", "-unit", "-unit-version"}
	if os.Args[1] == "record" {
		command, known = draftRecord, []string{"-unit", "-version", "-owner", "-specs", "-statement", "-out"}
	}
	a, err := flags(os.Args[2:], known)
	if err != nil {
		fail(fmt.Errorf("%s: %w", os.Args[1], err))
	}
	command(a)
}

// flags pairs a command's arguments with their values. Whatever it cannot pair
// or the command does not know is an error, so that a slip of the hand does not
// draft something else than what was asked for.
func flags(args, known []string) (map[string]string, error) {
	a := map[string]string{}
	for i := 0; i < len(args); i += 2 {
		flag := args[i]
		if !slices.Contains(known, flag) {
			return nil, fmt.Errorf("unknown argument %+q: want %s, each with a value", flag, strings.Join(known, ", "))
		}
		if i+1 == len(args) || slices.Contains(known, args[i+1]) {
			return nil, fmt.Errorf("%s has no value", flag)
		}
		if _, given := a[flag]; given {
			return nil, fmt.Errorf("%s is given twice", flag)
		}
		a[flag] = args[i+1]
	}
	return a, nil
}

// number reads a flag that holds a unit version. An absent flag, and a number
// above the contract's bound (§2.6), is an error.
func number(a map[string]string, flag string) int {
	n, err := strconv.Atoi(a[flag])
	if err != nil || n > plane.MaxUnitVersion {
		fail(fmt.Errorf("%s %q: want a whole number up to %d", flag, a[flag], plane.MaxUnitVersion))
	}
	return n
}

// draftRecord writes the unsigned payload of a unit record. The control seat
// signs it, with the owner's key; the store files it.
func draftRecord(a map[string]string) {
	version := number(a, "-version")
	statement, err := os.ReadFile(a["-statement"])
	if err != nil {
		fail(err)
	}
	specs := strings.Split(a["-specs"], ",")
	out, err := unitrecord.Draft(a["-unit"], version, a["-owner"], specs, statement)
	if err != nil {
		fail(err)
	}
	if err := os.WriteFile(a["-out"], out, 0o644); err != nil {
		fail(err)
	}
	fmt.Printf("record draft %s: unit %s version %d, %d specifications, owner_keyid %s\n",
		plane.SpecHash(out), a["-unit"], version, len(specs), a["-owner"])
}

func draftSpec(a map[string]string) {
	raw, err := os.ReadFile(a["-source"])
	if err != nil {
		fail(err)
	}
	var src policySource
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&src); err != nil {
		fail(fmt.Errorf("policy source: %w", err))
	}

	posture := plane.PostureShadow // author's default is shadow; enforce is a promotion
	if p := a["-posture"]; p != "" {
		posture = plane.Posture(p)
		if posture != plane.PostureShadow && posture != plane.PostureEnforce {
			fail(fmt.Errorf("posture %q: want shadow|enforce", p))
		}
	}

	draft := plane.SpecPayload{
		SpecVersion: 1,
		ActionClass: src.ActionClass,
		Posture:     posture,
	}
	_, named := a["-unit"]
	_, versioned := a["-unit-version"]
	if named != versioned {
		fail(fmt.Errorf("-unit and -unit-version go together: a unit specification names both"))
	}
	if named {
		draft.Unit = &plane.UnitRef{Name: a["-unit"], Version: number(a, "-unit-version")}
	}
	for _, p := range src.Provisions {
		if p.Passage == "" {
			fail(fmt.Errorf("provision %s has no passage: a value with no source cannot be pinned", p.ID))
		}
		ph := pin(p.Passage)
		switch {
		case p.Criterion != nil && p.Judgment != nil:
			fail(fmt.Errorf("provision %s is both criterion and judgment", p.ID))
		case p.Criterion != nil:
			draft.Criteria = append(draft.Criteria, plane.CriterionSpec{
				Name:       p.Criterion.Name,
				Threshold:  p.Criterion.Threshold,
				Volatility: p.Criterion.Volatility,
			})
			draft.SourcePins = append(draft.SourcePins, plane.SourcePin{
				Name:          p.Criterion.Name,
				PassageSHA256: ph,
			})
		case p.Judgment != nil:
			// Deliberately-unquantified: routed to human judgment, never an
			// invented number. Attestation of a spec still carrying this entry
			// yields a spec the gate refuses (unevaluable:human-judgment:<n>).
			draft.HumanJudgment = append(draft.HumanJudgment, plane.HumanJudgment{
				Name:          p.Judgment.Name,
				PassageSHA256: ph,
			})
		default:
			// Unmapped: a NAMED unknown, never a silent omission.
			draft.NamedUnknowns = append(draft.NamedUnknowns, plane.NamedUnknown{
				ProvisionID:   p.ID,
				PassageSHA256: ph,
				Note:          "unmapped provision — surfaced by authoring, resolve before attestation or carry knowingly",
			})
		}
	}

	out, err := json.Marshal(draft)
	if err != nil {
		fail(err)
	}
	// The chassis never writes what the parser would refuse: the same rules
	// that guard attest/publish/resolve (§2.6 name rules) guard the draft.
	if _, err := plane.ParseSpecPayload(out); err != nil {
		fail(err)
	}
	if err := os.WriteFile(a["-out"], out, 0o644); err != nil {
		fail(err)
	}
	unit := "the specification names no unit"
	if draft.Unit != nil {
		unit = fmt.Sprintf("unit %s version %d", draft.Unit.Name, draft.Unit.Version)
	}
	fmt.Printf("draft %s: %d criteria, %d named unknowns, %d human-judgment (posture %s); %s\n",
		plane.SpecHash(out), len(draft.Criteria), len(draft.NamedUnknowns), len(draft.HumanJudgment), draft.Posture, unit)
}
