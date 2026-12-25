// Package unitrecord is the shape of a unit record's statement: the part of a
// record the plane carries and does not read (CONTRACT.md §2.6, unit records).
//
// A statement is the assertion of whoever holds the record's owner key. This
// package checks its shape and nothing else: no gate reads it, no date in it is
// compared with a clock, no tier in it is recomputed, and the permitted set is
// words. What a unit may in fact do is the list of specifications in its
// record.
//
// The fields are drawn from "The Unit of Governance: Mapping Accountability for
// Agentic AI" (World Economic Forum, December 2026): who answers for the unit
// (p. 5), the three test answers and the operating model (p. 4), the risk tiers
// and the amplifiers (p. 8). No conformance to it is claimed.
package unitrecord

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/hossainpazooki/intent-plane/plane"
)

// Statement is what the holder of the owner key says about one version of a
// unit. Every member is required.
type Statement struct {
	Accountable    *Accountable    `json:"accountable"`
	PreviousRecord *string         `json:"previous_record"` // address of the version before; "" for version 1
	Classification *Classification `json:"classification"`
	Permitted      []string        `json:"permitted"` // the permitted set, in words
	Risk           *Risk           `json:"risk"`
	Validity       *Validity       `json:"validity"`
}

// Accountable names who answers for the unit.
type Accountable struct {
	Title        string `json:"title"`
	Organization string `json:"organization"`
}

// Classification is the paper's three test answers and the operating model the
// unit was placed in, as stated. Nothing derives the model from the answers.
type Classification struct {
	ChoosesOwnSteps      *bool  `json:"chooses_own_steps"`
	ActsWithoutAHuman    *bool  `json:"acts_without_a_human"`
	PursuesGoalWithTools *bool  `json:"pursues_goal_with_tools"`
	OperatingModel       string `json:"operating_model"`
}

// Risk is each agent's tier, the unit's tier, and each amplifier that was found
// to apply, with its reason. Tiers run from 1 to 4.
type Risk struct {
	Agents     []Agent     `json:"agents"`
	UnitTier   int         `json:"unit_tier"`
	Amplifiers []Amplifier `json:"amplifiers"` // may be empty, not absent
}

// Agent is one agent of the unit and its tier.
type Agent struct {
	Name string `json:"name"`
	Tier int    `json:"tier"`
}

// Amplifier is one reason the unit's tier was looked at again.
type Amplifier struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Validity holds two dates as text. Nothing reads a clock.
type Validity struct {
	IssuedOn   string `json:"issued_on"`
	ValidUntil string `json:"valid_until"`
}

// Draft builds the unsigned payload of a unit record. It checks the statement,
// and then holds the whole payload to the plane's own parser, so it never
// returns what the plane would refuse to file for its form.
func Draft(unit string, version int, ownerKeyID string, specs []string, statement []byte) ([]byte, error) {
	if !json.Valid(statement) {
		return nil, errors.New("unit record statement: not one JSON value")
	}
	draft, err := json.Marshal(plane.UnitRecordPayload{
		RecordVersion: 1, Unit: unit, Version: version, OwnerKeyID: ownerKeyID, Specs: specs, Statement: statement,
	})
	if err != nil {
		return nil, err
	}
	p, err := plane.ParseUnitRecordPayload(draft)
	if err != nil {
		return nil, err
	}
	if _, err := StatementOf(p); err != nil {
		return nil, err
	}
	return draft, nil
}

// StatementOf returns the statement of a record payload, or why it does not
// have the shape this package checks. The plane files a record whatever its
// statement holds, so a filed record can fail here.
func StatementOf(p plane.UnitRecordPayload) (Statement, error) {
	var s Statement
	if err := checkNames(p.Statement); err != nil {
		return Statement{}, fmt.Errorf("unit record statement: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(p.Statement))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Statement{}, fmt.Errorf("unit record statement: %w", err)
	}
	if err := s.check(p.Version); err != nil {
		return Statement{}, fmt.Errorf("unit record statement: %w", err)
	}
	return s, nil
}

var (
	memberNameRe = regexp.MustCompile(`^[a-z_]+$`)
	addressRe    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// checkNames refuses a member name that repeats within its object or is not
// lower-case, at any depth. Go's decoder matches names in any letter case and
// keeps the last of a repeated one; with this check and unknown members
// refused, each member is there once and spelled so.
func checkNames(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	type level struct {
		object bool
		names  map[string]bool
		inside bool // a name was read and its value is next
	}
	var stack []level
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if tok == json.Delim('}') || tok == json.Delim(']') {
			stack = stack[:len(stack)-1]
			continue
		}
		if n := len(stack); n > 0 && stack[n-1].object {
			top := &stack[n-1]
			if !top.inside {
				name := tok.(string)
				if !memberNameRe.MatchString(name) {
					return fmt.Errorf("member name %q", name)
				}
				if top.names[name] {
					return fmt.Errorf("member %q repeats", name)
				}
				top.names[name] = true
				top.inside = true
				continue
			}
			top.inside = false
		}
		if d, ok := tok.(json.Delim); ok {
			stack = append(stack, level{object: d == '{', names: map[string]bool{}})
		}
	}
}

func (s Statement) check(version int) error {
	switch {
	case s.Accountable == nil || s.Accountable.Title == "" || s.Accountable.Organization == "":
		return errors.New("accountable: want a title and an organization")
	case s.PreviousRecord == nil:
		return errors.New("previous_record is missing")
	case version == 1 && *s.PreviousRecord != "":
		return errors.New(`previous_record: version 1 has no version before it; want ""`)
	case version > 1 && !addressRe.MatchString(*s.PreviousRecord):
		return errors.New("previous_record: want the address of the version before, 64 lower-case hex")
	}
	c := s.Classification
	if c == nil || c.ChoosesOwnSteps == nil || c.ActsWithoutAHuman == nil || c.PursuesGoalWithTools == nil || c.OperatingModel == "" {
		return errors.New("classification: want the three answers, true or false, and an operating_model")
	}
	if len(s.Permitted) == 0 {
		return errors.New("permitted: want at least one entry")
	}
	for _, words := range s.Permitted {
		if words == "" {
			return errors.New("permitted: an entry is empty")
		}
	}
	if err := s.Risk.check(); err != nil {
		return fmt.Errorf("risk: %w", err)
	}
	if s.Validity == nil || s.Validity.IssuedOn == "" || s.Validity.ValidUntil == "" {
		return errors.New("validity: want issued_on and valid_until, as text")
	}
	return nil
}

func (r *Risk) check() error {
	if r == nil || len(r.Agents) == 0 {
		return errors.New("want at least one agent")
	}
	highest, names := 0, map[string]bool{}
	for _, a := range r.Agents {
		if a.Name == "" || names[a.Name] {
			return fmt.Errorf("agent name %q is empty or repeats", a.Name)
		}
		names[a.Name] = true
		if a.Tier < 1 || a.Tier > 4 {
			return fmt.Errorf("agent %q: tier %d, want 1 to 4", a.Name, a.Tier)
		}
		highest = max(highest, a.Tier)
	}
	if r.UnitTier < 1 || r.UnitTier > 4 {
		return fmt.Errorf("unit_tier %d, want 1 to 4", r.UnitTier)
	}
	if r.UnitTier < highest {
		return fmt.Errorf("unit_tier %d is below the highest agent tier %d", r.UnitTier, highest)
	}
	if r.Amplifiers == nil {
		return errors.New("amplifiers is missing; an empty list says none applies")
	}
	for _, a := range r.Amplifiers {
		if a.Name == "" || a.Reason == "" {
			return errors.New("an amplifier needs a name and a reason")
		}
	}
	return nil
}
