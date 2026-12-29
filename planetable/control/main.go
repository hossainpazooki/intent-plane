// Command control is the CONTROL role of the plane: attest, publish, revoke,
// promote, and for unit records attest-record, publish-record and stop
// (CONTRACT.md §2.6). It is the only production code allowed to import
// planetable/authority (TestKeyPossessionBoundary pins this): the sole holder
// of signing operations. The authoring role drafts; nothing becomes
// enforceable until this role's designated key attests it — maker-checker
// discipline applied to what automated agents act on.
//
// Key authority is TEST-GRADE until production key authority lands (R1); every
// artifact this tool signs carries the "test" key_authority stamp.
//
// Subcommands:
//
//	keygen  -key <path>                          generate an attester keypair (refuses overwrite)
//	root    -key <path> -out <path>              write the trust-root file for a key
//	attest  -key <path> -draft <path> -out <p>   sign a draft spec payload into an envelope
//	publish -root <path> -store <dir> -env <p>   verify + publish an envelope into the spec store
//	revoke  -key <path> -root <path> -store <d>  sign + install a revocation tombstone
//	        -hash <spec-hash> -ref <reason>
//	promote -key <path> -draft <path> -out <p>   re-attest a draft with enforcement_posture
//	                                             flipped shadow->enforce (a NEW artifact with a
//	                                             NEW hash: promotion is an authority act)
//	        [-unit-version <n>]                  for a unit specification: the greater version it
//	                                             is re-issued under (its new hash is in no record)
//	attest-record  -key <path> -draft <path>     sign a unit record draft; refuses a key that is
//	        -out <p>                             not the draft's owner_keyid
//	publish-record -root <path> -store <dir>     file a signed unit record, once
//	        -env <p>
//	stop    -key <path> -root <path>             revoke the specifications of that unit and version
//	        -store <dir> -unit <name>            that its record lists, one tombstone each, with the
//	        -version <n>                         record owner's key; write on no other listed hash;
//	                                             exit 0 only if every listed hash then carries a
//	                                             tombstone that key signed
//
// Each subcommand takes the flags above, each once and with a value. An argument
// it cannot pair, a flag it does not know, a flag given twice, a blank value and
// a missing flag that is not in brackets are refused before any key is read or
// file written.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/authority"
	"github.com/hossainpazooki/intent-plane/planetable/flags"
)

func fail(err error) {
	fmt.Fprintln(os.Stderr, "control:", err)
	os.Exit(1)
}

// required holds the flags each subcommand takes, all of them. promote takes
// -unit-version beside them, for a unit specification.
var required = map[string][]string{
	"keygen":         {"-key"},
	"root":           {"-key", "-out"},
	"attest":         {"-key", "-draft", "-out"},
	"publish":        {"-root", "-store", "-env"},
	"revoke":         {"-key", "-root", "-store", "-hash", "-ref"},
	"promote":        {"-key", "-draft", "-out"},
	"attest-record":  {"-key", "-draft", "-out"},
	"publish-record": {"-root", "-store", "-env"},
	"stop":           {"-key", "-root", "-store", "-unit", "-version"},
}

func loadRoot(path string) plane.TrustRoot {
	raw, err := os.ReadFile(path)
	if err != nil {
		fail(err)
	}
	root, err := plane.ParseTrustRoot(raw)
	if err != nil {
		fail(err)
	}
	return root
}

func writeJSON(path string, v any) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fail(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		fail(err)
	}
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

// reissue applies promote's rule for a unit specification (§2.6). Promotion
// makes new bytes and so a hash the draft's record does not list, so the
// promoted payload must name a later version, whose record can list it.
func reissue(p *plane.SpecPayload, a map[string]string) {
	_, given := a["-unit-version"]
	if p.Unit == nil {
		if given {
			fail(fmt.Errorf("promote: -unit-version is given and the draft names no unit"))
		}
		return
	}
	if !given {
		fail(fmt.Errorf("promote: the draft is issued under unit %s version %d; give a greater -unit-version", p.Unit.Name, p.Unit.Version))
	}
	next := number(a, "-unit-version")
	if next <= p.Unit.Version {
		fail(fmt.Errorf("promote: -unit-version %d is not greater than the draft's %d", next, p.Unit.Version))
	}
	p.Unit.Version = next
}

// stop revokes the specifications of unit and version that their honored record
// lists, each by a tombstone whose reference is the record's address. It is as
// many tombstones as that takes, one after another, not one act: a declaration
// under a hash not yet reached, or one the gate last asked about before its
// tombstone landed, can still be granted.
//
// It asks of each hash whether the record's owner signed its tombstone, not
// whether the store answers revoked: that answer may rest on a key a gate does
// not hold. What it asks rests on the trust root this command was given too,
// on the key that root holds under the owner's id. A tombstone the owner
// signed earlier stays as it is, with its own reference.
//
// Otherwise it writes only where the stored payload names unit and version. Such
// a specification resolves only under an honored record for that unit and
// version that lists it, and a gate that honors this record holds a key under
// the owner's id: where that is this command's key, the owner's tombstone has
// force there. Any other file at that tombstone's name is replaced, and what a
// verified tombstone for that hash said is printed first, because the store
// keeps no copy.
//
// A listed hash whose payload names no unit, or another unit or version, does
// not rest on this record, and one whose payload the store cannot show may not:
// replacing another key's tombstone there could lift a revocation. Each is
// named and left alone, and keeps the exit from zero unless the owner's
// tombstone already stands on it. Stop never writes on the first kind, since
// the hash fixes the payload: while such a hash lacks the owner's tombstone, no
// repeat of stop exits zero. The second may be a specification of this unit:
// once the store shows it, it can resolve until stop is run again.
func stop(kf authority.KeyFile, store *plane.Store, unit string, version int) error {
	rec, err := store.Record(unit, version)
	if err != nil {
		return err
	}
	if kf.KeyID != rec.Payload.OwnerKeyID {
		return fmt.Errorf("stop: key %s is not the record's owner_keyid %q", kf.KeyID, rec.Payload.OwnerKeyID)
	}
	own := plane.UnitRef{Name: unit, Version: version}
	var ownSpecs []string
	for _, hash := range rec.Payload.Specs {
		names, named, shown := store.PayloadUnit(hash)
		if shown && named && names == own {
			ownSpecs = append(ownSpecs, hash)
		}
		if ref, ok := store.TombstoneBy(hash, rec.Payload.OwnerKeyID); ok {
			fmt.Printf("already revoked by the owner %s (ref %q)\n", hash, ref)
			continue
		}
		switch {
		case !shown:
			fmt.Printf("nothing written for %s: the store cannot show that it is a specification of unit %s version %d\n", hash, unit, version)
			continue
		case !named:
			fmt.Printf("nothing written for %s: its payload names no unit, and this stop is for unit %s version %d\n", hash, unit, version)
			continue
		case names != own:
			fmt.Printf("nothing written for %s: its payload names unit %s version %d, and this stop is for unit %s version %d\n",
				hash, names.Name, names.Version, unit, version)
			continue
		}
		tomb, err := kf.RevocationTombstone(hash, rec.Address)
		if err == nil {
			if ref, keyid, ok := store.TombstoneOf(hash); ok {
				fmt.Printf("replacing the tombstone on %s signed by %s (ref %q)\n", hash, keyid, ref)
			}
			_, err = store.Revoke(tomb)
		}
		if err != nil {
			// Go on with the rest; the read-back below decides the exit.
			fmt.Fprintf(os.Stderr, "control: stop: %s: %v\n", hash, err)
			continue
		}
		fmt.Printf("revoked %s (ref %q)\n", hash, rec.Address)
	}
	var lacking, ownLacking []string
	for _, hash := range rec.Payload.Specs {
		if _, ok := store.TombstoneBy(hash, rec.Payload.OwnerKeyID); !ok {
			lacking = append(lacking, hash)
			if slices.Contains(ownSpecs, hash) {
				ownLacking = append(ownLacking, hash)
			}
		}
	}
	// Said apart from the exit. A listed hash that lacks the owner's tombstone
	// keeps that from zero. Stop mends that for a hash of this unit and version,
	// whose write failed or whose tombstone was lost, when a run writes it;
	// never for one whose payload names no unit, or another unit or version,
	// since it never writes there; and for one the store cannot show, only once
	// the store shows a payload that names this unit and version and stop is
	// run again.
	switch {
	case len(ownSpecs) == 0:
		fmt.Printf("no listed hash is shown to be a specification of unit %s version %d\n", unit, version)
	case len(ownLacking) > 0:
		fmt.Printf("listed specifications shown to be of unit %s version %d that carry no tombstone by the record's owner: %s\n",
			unit, version, strings.Join(ownLacking, ", "))
	default:
		fmt.Printf("every listed specification shown to be of unit %s version %d carries a tombstone by the record's owner\n", unit, version)
	}
	if len(lacking) > 0 {
		return fmt.Errorf("stop: no tombstone by the record's owner on %s", strings.Join(lacking, ", "))
	}
	fmt.Printf("every specification record %s lists carries a tombstone by its owner %s\n", rec.Address, rec.Payload.OwnerKeyID)
	return nil
}

func main() {
	if len(os.Args) < 2 {
		fail(fmt.Errorf("usage: control <keygen|root|attest|publish|revoke|promote|attest-record|publish-record|stop> ..."))
	}
	names, known := required[os.Args[1]]
	if !known {
		fail(fmt.Errorf("unknown subcommand %q", os.Args[1]))
	}
	var optional []string
	if os.Args[1] == "promote" {
		optional = []string{"-unit-version"}
	}
	a, err := flags.Pair(os.Args[2:], names, optional)
	if err != nil {
		fail(fmt.Errorf("%s: %w", os.Args[1], err))
	}
	switch os.Args[1] {

	case "keygen":
		kf, err := authority.Keygen(a["-key"])
		if err != nil {
			fail(err)
		}
		fmt.Printf("keyid %s (key_authority: %s)\n", kf.KeyID, kf.KeyAuthority)

	case "root":
		kf, err := authority.LoadKey(a["-key"])
		if err != nil {
			fail(err)
		}
		raw, err := kf.TrustRootJSON()
		if err != nil {
			fail(err)
		}
		if err := os.WriteFile(a["-out"], raw, 0o644); err != nil {
			fail(err)
		}
		fmt.Printf("trust root for %s -> %s\n", kf.KeyID, a["-out"])

	case "attest", "promote":
		kf, err := authority.LoadKey(a["-key"])
		if err != nil {
			fail(err)
		}
		draft, err := os.ReadFile(a["-draft"])
		if err != nil {
			fail(err)
		}
		payload, err := plane.ParseSpecPayload(draft)
		if err != nil {
			fail(err)
		}
		if os.Args[1] == "promote" {
			if payload.Posture != plane.PostureShadow {
				fail(fmt.Errorf("promote: draft posture is %q, not shadow", payload.Posture))
			}
			payload.Posture = plane.PostureEnforce
			reissue(&payload, a)
			// Promotion produces NEW payload bytes and hence a NEW hash: the
			// shadow artifact stays what it was; enforcement is a fresh
			// authority act, never an edit in place.
			b, err := json.Marshal(payload)
			if err != nil {
				fail(err)
			}
			draft = b
		}
		env, hash, err := kf.Attest(draft)
		if err != nil {
			fail(err)
		}
		writeJSON(a["-out"], env)
		fmt.Printf("attested %s by %s -> %s\n", hash, kf.KeyID, a["-out"])

	case "publish":
		store, err := plane.OpenStore(a["-store"], loadRoot(a["-root"]))
		if err != nil {
			fail(err)
		}
		raw, err := os.ReadFile(a["-env"])
		if err != nil {
			fail(err)
		}
		var env plane.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			fail(err)
		}
		hash, err := store.Publish(env)
		if err != nil {
			fail(err)
		}
		fmt.Printf("published + pinned %s\n", hash)

	case "revoke":
		kf, err := authority.LoadKey(a["-key"])
		if err != nil {
			fail(err)
		}
		store, err := plane.OpenStore(a["-store"], loadRoot(a["-root"]))
		if err != nil {
			fail(err)
		}
		tomb, err := kf.RevocationTombstone(a["-hash"], a["-ref"])
		if err != nil {
			fail(err)
		}
		rp, err := store.Revoke(tomb)
		if err != nil {
			fail(err)
		}
		fmt.Printf("revoked %s (ref %s)\n", rp.Revoke, rp.Ref)

	case "attest-record":
		kf, err := authority.LoadKey(a["-key"])
		if err != nil {
			fail(err)
		}
		draft, err := os.ReadFile(a["-draft"])
		if err != nil {
			fail(err)
		}
		rec, err := plane.ParseUnitRecordPayload(draft)
		if err != nil {
			fail(err)
		}
		if kf.KeyID != rec.OwnerKeyID {
			fail(fmt.Errorf("attest-record: key %s is not the draft's owner_keyid %q", kf.KeyID, rec.OwnerKeyID))
		}
		env, err := kf.Sign(plane.UnitRecordPayloadType, draft)
		if err != nil {
			fail(err)
		}
		writeJSON(a["-out"], env)
		fmt.Printf("attested record %s (unit %s version %d) by %s -> %s\n", plane.SpecHash(draft), rec.Unit, rec.Version, kf.KeyID, a["-out"])

	case "publish-record":
		store, err := plane.OpenStore(a["-store"], loadRoot(a["-root"]))
		if err != nil {
			fail(err)
		}
		raw, err := os.ReadFile(a["-env"])
		if err != nil {
			fail(err)
		}
		var env plane.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			fail(err)
		}
		address, err := store.PublishRecord(env)
		if err != nil {
			fail(err)
		}
		fmt.Printf("filed record %s\n", address)

	case "stop":
		kf, err := authority.LoadKey(a["-key"])
		if err != nil {
			fail(err)
		}
		store, err := plane.OpenStore(a["-store"], loadRoot(a["-root"]))
		if err != nil {
			fail(err)
		}
		if err := stop(kf, store, a["-unit"], number(a, "-version")); err != nil {
			fail(err)
		}
	}
}
