// Command unit-record prints what a spec store and a feed hold about unit
// records (CONTRACT.md §2.6). It only reads, opens no file of the store itself
// but asks package plane, holds no keys and concludes nothing: a tombstone's reference is free text that any trust-root key can
// write, so this command prints each answer of the store and, for each hash an
// honored record lists, of a tombstone that verifies under the trust root it is given, one signer
// (the first whose signature verifies, or the key whose own file holds it); otherwise it prints no tombstone
// line. It leaves what they mean to the reader.
//
// Usage:
//
//	unit-record show    -store <dir> -root <root.json> -unit <name>
//	unit-record explain -step <cdm-step.json> -feed <events.jsonl> -store <dir> -root <root.json>
//
// Each command takes the flags above, all of them, each once and with a value,
// and refuses any other argument.
//
// show prints every version of a unit the store has a record file for: the
// record's address, owner_keyid and statement, or why there is none; and for
// each specification it lists, what the store alone resolves now (no envelope
// is given on the wire) and its tombstone.
//
// explain starts from one CDM WorkflowStep the bridge returned (§2.7). A step
// that was granted leads by its eventIdentifier, the idempotency key, to the
// feed's ACHIEVED records and from their intent_spec_hash to the unit, if the
// stored specification verifies under the trust root given and names one. Where
// the grant has a BOUND record (§2.3) it prints what the grant was made under,
// whether the store holds that unit record now, and for a record of version 2
// whether the trust root given is the one of the grant and what the scorer said
// of the action's bytes for each criterion. It checks no hash of the
// feed: the verifier does. A step whose reason is revoked:<64 hex> leads to the honored record at that
// address, if the store holds one.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/flags"
	"github.com/hossainpazooki/intent-plane/planetable/unitrecord"
)

func fail(err error) {
	fmt.Fprintln(os.Stderr, "unit-record:", err)
	os.Exit(1)
}

func main() {
	if len(os.Args) < 2 {
		fail(errors.New("usage: unit-record <show|explain> ..."))
	}
	var command func(map[string]string) error
	var names []string
	switch os.Args[1] {
	case "show":
		command, names = show, []string{"-store", "-root", "-unit"}
	case "explain":
		command, names = explain, []string{"-step", "-feed", "-store", "-root"}
	default:
		fail(fmt.Errorf("unknown subcommand %q", os.Args[1]))
	}
	a, err := flags.Pair(os.Args[2:], names, nil)
	if err != nil {
		fail(fmt.Errorf("%s: %w", os.Args[1], err))
	}
	if err := command(a); err != nil {
		fail(err)
	}
}

// reader prints what one spec store answers under one trust root, whose digest
// is trustRoot.
type reader struct {
	store     *plane.Store
	trustRoot string
}

func open(a map[string]string) (reader, error) {
	raw, err := os.ReadFile(a["-root"])
	if err != nil {
		return reader{}, err
	}
	root, err := plane.ParseTrustRoot(raw)
	if err != nil {
		return reader{}, err
	}
	// OpenStore makes a folder that is not there; this command makes nothing.
	if info, err := os.Stat(a["-store"]); err != nil {
		return reader{}, err
	} else if !info.IsDir() {
		return reader{}, fmt.Errorf("%s is not a folder", a["-store"])
	}
	store, err := plane.OpenStore(a["-store"], root)
	return reader{store, root.SHA256}, err
}

func show(a map[string]string) error {
	r, err := open(a)
	if err != nil {
		return err
	}
	units, err := r.store.Units()
	if err != nil {
		return err
	}
	found := false
	for _, u := range units {
		if u.Name == a["-unit"] {
			found = true
			r.showVersion(u)
		}
	}
	if !found {
		fmt.Printf("the store has no record file for unit %+q\n", a["-unit"])
	}
	fmt.Println("the store's answers are as of now")
	return nil
}

// showVersion prints one version of a unit as the store holds it.
func (r reader) showVersion(u plane.UnitRef) {
	fmt.Printf("unit %s version %d\n", u.Name, u.Version)
	rec, err := r.store.Record(u.Name, u.Version)
	if err != nil {
		fmt.Printf("  no honored record: %+q\n", err.Error())
		return
	}
	fmt.Printf("  record address: %s\n", rec.Address)
	fmt.Printf("  owner_keyid: %+q\n", rec.Payload.OwnerKeyID)
	if _, err := unitrecord.StatementOf(rec.Payload); err != nil {
		fmt.Printf("  the statement is not of the drafted shape: %+q\n", err.Error())
	}
	fmt.Printf("  statement: %s\n", asciiJSON(rec.Payload.Statement))
	for _, hash := range rec.Payload.Specs {
		fmt.Printf("  specification %s\n", hash)
		fmt.Printf("    Resolve answers: %s\n", r.resolves(hash))
		if ref, keyid, ok := r.store.TombstoneOf(hash); ok {
			fmt.Printf("    tombstone: reference %+q, signed by key %+q\n", ref, keyid)
		}
	}
}

func (r reader) resolves(hash string) string {
	_, err := r.store.Resolve(hash, nil)
	var revoked plane.RevokedError
	switch {
	case err == nil:
		return "resolves"
	case errors.As(err, &revoked):
		return "revoked"
	case err != plane.ErrUnattested: // the policy's own form is refused, and an older gate can take it
		return fmt.Sprintf("unattested: %+q", err.Error())
	}
	return "unattested"
}

// cdmText is a text as CDM's JSON writes one that can carry a scheme, an object
// with the text in "@data", or the plain text that the bridge wrote until
// 2026-12-28. A null is no text, and anything else is an error.
type cdmText string

func (t *cdmText) UnmarshalJSON(raw []byte) error {
	if text := bytes.TrimSpace(raw); len(text) > 0 && text[0] == '{' {
		// A map, since a struct would take "@DATA" for "@data" too.
		var object map[string]json.RawMessage
		if err := json.Unmarshal(raw, &object); err != nil {
			return err
		}
		raw = object["@data"]
		if text := bytes.TrimSpace(raw); len(text) == 0 || text[0] != '"' {
			return errors.New(`an object with no text in its "@data"`)
		}
	}
	return json.Unmarshal(raw, (*string)(t))
}

// cdmStep is the part of a CDM WorkflowStep this command reads.
type cdmStep struct {
	Rejected        bool `json:"rejected"`
	EventIdentifier []struct {
		AssignedIdentifier []struct {
			Identifier cdmText `json:"identifier"`
		} `json:"assignedIdentifier"`
	} `json:"eventIdentifier"`
	WorkflowState struct {
		Comment string `json:"comment"`
	} `json:"workflowState"`
	MessageInformation struct {
		MessageID cdmText `json:"messageId"`
	} `json:"messageInformation"`
}

// refusal is the class and reason that the bridge wrote: in the comment, and
// until 2026-12-28 in the message's id.
func (s cdmStep) refusal() string {
	if s.WorkflowState.Comment != "" {
		return s.WorkflowState.Comment
	}
	return string(s.MessageInformation.MessageID)
}

func (s cdmStep) key() string {
	if len(s.EventIdentifier) == 0 || len(s.EventIdentifier[0].AssignedIdentifier) == 0 {
		return ""
	}
	return string(s.EventIdentifier[0].AssignedIdentifier[0].Identifier)
}

var recordRefRe = regexp.MustCompile(`^revoked:([0-9a-f]{64})$`)

func explain(a map[string]string) error {
	r, err := open(a)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(a["-step"])
	if err != nil {
		return err
	}
	var step cdmStep
	if err := json.Unmarshal(raw, &step); err != nil {
		return fmt.Errorf("step: %w", err)
	}
	// The bridge writes <class>:<reason>, or the class alone.
	class, reason, _ := strings.Cut(step.refusal(), ":")
	switch ref := recordRefRe.FindStringSubmatch(reason); {
	case !step.Rejected || class == "ALREADY_ACHIEVED":
		if err := r.explainGrant(step.key(), a["-feed"]); err != nil {
			return err
		}
	case ref != nil:
		if err := r.explainReference(ref[1]); err != nil {
			return err
		}
	default:
		fmt.Println("the step carries no reference to a unit record")
	}
	fmt.Println("the store's answers are as of now")
	return nil
}

// feedRecord is the part of a feed line this command reads (§2.3).
type feedRecord struct {
	Seq                                                    int
	IntentID, Type, Detail, IdempotencyKey, IntentSpecHash string
}

// UnmarshalJSON reads the members by their exact names, as the verifiers do: a
// struct's tags would take "Detail" for "detail" too.
func (r *feedRecord) UnmarshalJSON(line []byte) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(line, &members); err != nil {
		return err
	}
	for name, to := range map[string]any{"seq": &r.Seq, "intent_id": &r.IntentID, "type": &r.Type, "detail": &r.Detail,
		"idempotency_key": &r.IdempotencyKey, "intent_spec_hash": &r.IntentSpecHash} {
		if raw, ok := members[name]; ok {
			if err := json.Unmarshal(raw, to); err != nil {
				return err
			}
		}
	}
	return nil
}

// explainGrant prints the feed's ACHIEVED records for one idempotency key and,
// for each, the unit its specification names and that unit's record.
func (r reader) explainGrant(key, feedPath string) error {
	if key == "" {
		fmt.Println("the step carries no eventIdentifier")
		return nil
	}
	feed, err := os.ReadFile(feedPath)
	if err != nil {
		return err
	}
	type grant struct{ achieved, before feedRecord }
	var grants []grant
	last := map[string]feedRecord{} // each intent's last record so far
	for i, line := range bytes.Split(feed, []byte("\n")) {
		if line = bytes.TrimSpace(line); len(line) == 0 {
			continue
		}
		var rec feedRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			fmt.Printf("feed line %d does not parse and was not read\n", i+1)
			continue
		}
		if rec.Type == "ACHIEVED" && rec.IdempotencyKey == key {
			grants = append(grants, grant{rec, last[rec.IntentID]})
		}
		last[rec.IntentID] = rec
	}
	fmt.Printf("ACHIEVED records in the feed with key %+q: %d\n", key, len(grants))
	if len(grants) > 0 {
		fmt.Println("the feed was read and not verified: the verifier says whether it holds")
	}
	for _, found := range grants {
		g := found.achieved
		fmt.Printf("feed record seq %d, intent %+q, intent_spec_hash %+q\n", g.Seq, g.IntentID, g.IntentSpecHash)
		if found.before.Type == "BOUND" {
			r.explainBinding(found.before.Detail, g.IntentSpecHash)
		} else {
			fmt.Println("  the grant has no BOUND record before it, and the trajectory hash does not cover the feed's intent_spec_hash")
		}
		unit, named, err := r.store.StoredUnit(g.IntentSpecHash)
		switch {
		case err != nil:
			fmt.Printf("  the store has no specification to read at that hash: %+q\n", err.Error())
		case !named:
			fmt.Println("  the stored specification names no unit")
		default:
			fmt.Printf("  the stored specification names unit %s version %d\n", unit.Name, unit.Version)
			r.showVersion(unit)
		}
	}
	return nil
}

// explainBinding prints what a grant was made under and what the store holds of
// it now. specHash is the one on the grant's ACHIEVED record.
func (r reader) explainBinding(detail, specHash string) {
	b, err := plane.ParseBinding(detail)
	if err != nil {
		fmt.Printf("  the grant has a BOUND record that cannot be read: %+q\n", err.Error())
		return
	}
	fmt.Println("  what its BOUND record says of the time of the grant:")
	if b.IntentSpecHash != specHash {
		fmt.Printf("    it names another specification: %+q\n", b.IntentSpecHash)
	}
	fmt.Printf("    approved with key %+q\n", b.ApprovingKeyID)
	if b.ActionDigest == "" {
		fmt.Println("    no digest of the action")
	} else {
		fmt.Printf("    action digest %+q\n", b.ActionDigest)
	}
	if b.Version == 2 {
		r.explainVersion2(b)
	}
	if b.Unit == "" {
		fmt.Println("    under no unit")
		return
	}
	fmt.Printf("    under unit %+q version %d, record %+q, owner %+q\n", b.Unit, b.UnitVersion, b.UnitRecord, b.OwnerKeyID)
	switch now, err := r.store.Record(b.Unit, b.UnitVersion); {
	case err != nil:
		fmt.Println("    the store holds no honored record for it now")
	case now.Address == b.UnitRecord:
		fmt.Println("    the store holds that record now")
	default:
		fmt.Printf("    the store holds another record for it now: %s\n", now.Address)
	}
}

// explainVersion2 prints what a BOUND record holds since its version 2.
func (r reader) explainVersion2(b plane.Binding) {
	if b.TrustRoot == r.trustRoot {
		fmt.Println("    the trust root given is the one of the grant")
	} else {
		fmt.Printf("    the trust root given is not the one of the grant, whose file has the SHA-256 %s\n", b.TrustRoot)
	}
	fmt.Println("    what it holds of whether the scorer gave its rule code the action's bytes:")
	for _, e := range b.ScorerSaysGiven {
		dispatch := "not asked"
		if e[2] != "" {
			dispatch = fmt.Sprintf("%q", e[2])
		}
		fmt.Printf("      criterion %+q: %q at declaration, %s at dispatch\n", e[0], e[1], dispatch)
	}
}

// explainReference prints the record at an address a refusal's reason carries.
func (r reader) explainReference(address string) error {
	fmt.Printf("the step's reason carries the reference %s\n", address)
	fmt.Println("a reference is free text: any key in the trust root can sign a tombstone that carries it")
	units, err := r.store.Units()
	if err != nil {
		return err
	}
	for _, u := range units {
		if rec, err := r.store.Record(u.Name, u.Version); err == nil && rec.Address == address {
			r.showVersion(u)
			return nil
		}
	}
	fmt.Println("no honored record in the store has that address")
	return nil
}

// asciiJSON renders a JSON value on one line in ASCII, so nothing a statement
// holds can start a line of its own or change the terminal.
func asciiJSON(raw json.RawMessage) string {
	var one bytes.Buffer
	if err := json.Compact(&one, raw); err != nil {
		return fmt.Sprintf("%+q", raw)
	}
	var b strings.Builder
	for _, c := range one.String() {
		if c >= 0x20 && c < 0x7f {
			b.WriteRune(c)
			continue
		}
		for _, unit := range utf16.Encode([]rune{c}) {
			fmt.Fprintf(&b, `\u%04x`, unit)
		}
	}
	return b.String()
}
