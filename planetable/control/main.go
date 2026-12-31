// Command control is the CONTROL role of the plane: attest, publish, revoke,
// promote, show, and for unit records attest-record, publish-record and stop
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
//	revoke  -key <path> -root <path> -store <d>  sign + file a revocation tombstone; one that the
//	        -hash <spec-hash> -ref <reason>      key's own file holds already is kept
//	promote -key <path> -draft <path> -out <p>   re-attest a draft with enforcement_posture
//	                                             flipped shadow->enforce (a NEW artifact with a
//	                                             NEW hash: promotion is an authority act)
//	        [-unit-version <n>]                  for a unit specification: the greater version it
//	                                             is re-issued under (its new hash is in no record)
//	show    -draft <path>                        print the policy of a draft as the gate reads it,
//	        | -root <path> -env <p>              or that of an envelope which a key of the root
//	        | -root <path> -store <dir>          signed, or each one of a store and what the store
//	                                             answers a gate for it now; needs no key, writes
//	                                             nothing
//	attest-record  -key <path> -draft <path>     sign a unit record draft; refuses a key that is
//	        -out <p>                             not the draft's owner_keyid
//	publish-record -root <path> -store <dir>     file a signed unit record, once
//	        -env <p>
//	stop    -key <path> -root <path>             revoke the specifications of that unit and version
//	        -store <dir> -unit <name>            that its record lists, one tombstone each, with the
//	        -version <n>                         record owner's key; keep one that key signed for a
//	                                             hash the store cannot show; write on no other
//	                                             listed hash; exit 0 only if for every listed hash
//	                                             a tombstone that key signed is in its own file
//	                                             then, and a file at the name all keys share
//
// Each subcommand takes the flags above, each once and with a value. An argument
// it cannot pair, a flag it does not know, a flag given twice, a blank value and
// a missing flag that is not in brackets are refused before any key is read or
// file written. attest and promote print the policy that they sign, in the form
// of show, before their last line.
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

// required holds the flags each subcommand takes, all of them. show takes one of
// three sets, and says itself which.
var required = map[string][]string{
	"keygen":         {"-key"},
	"root":           {"-key", "-out"},
	"attest":         {"-key", "-draft", "-out"},
	"publish":        {"-root", "-store", "-env"},
	"revoke":         {"-key", "-root", "-store", "-hash", "-ref"},
	"promote":        {"-key", "-draft", "-out"},
	"show":           {},
	"attest-record":  {"-key", "-draft", "-out"},
	"publish-record": {"-root", "-store", "-env"},
	"stop":           {"-key", "-root", "-store", "-unit", "-version"},
}

// optional holds the flags that a subcommand can take beside those: promote takes
// -unit-version for a unit specification.
var optional = map[string][]string{
	"promote": {"-unit-version"},
	"show":    {"-draft", "-root", "-env", "-store"},
}

func readRoot(path string) (plane.TrustRoot, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return plane.TrustRoot{}, err
	}
	return plane.ParseTrustRoot(raw)
}

func loadRoot(path string) plane.TrustRoot {
	root, err := readRoot(path)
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

// sayShared prints a line where the shared file for hash cannot be read, and for
// a hash that is secured also where it holds no tombstone by the command's key.
// No command replaces what stands there: one that cannot be read may have held
// another key's tombstone, and a gate that reads that file alone may not see
// this key's.
func sayShared(hash string, shared plane.TombstoneState, secured bool) {
	switch {
	case shared == plane.TombstoneUnreadable:
		fmt.Printf("this command cannot read the shared file for %s. A gate that cannot read it either refuses under this policy. Leave it where it is; docs/integration.md says how to clear it\n", hash)
	case shared == plane.TombstoneOther && secured:
		fmt.Printf("the shared file for %s holds no tombstone by this key, and was left as it is; a gate of v0.1.1 or earlier reads that file alone\n", hash)
	}
}

// stop revokes the specifications of unit and version that their honored record
// lists, each by a tombstone whose reference is the record's address. It is as
// many tombstones as that takes, one after another, not one act: a declaration
// under a hash not yet reached, or one the gate last asked about before its
// tombstone landed, can still be granted.
//
// It signs only where the stored payload names unit and version. Such a
// specification resolves only under an honored record for that unit and version
// that lists it, and a gate that honors this record holds a key under the
// owner's id: where that is this command's key, the owner's tombstone has force
// there. A tombstone that the owner signed earlier is kept as it is, with its
// own reference, also where the store cannot show the payload; for such a hash
// it signs nothing. For a listed hash whose payload names no unit, or another
// unit or version, it writes nothing at all.
//
// It exits zero only if a last look finds, for every listed hash, a tombstone by
// the owner in the owner's own file, which no other key's command touches, and a
// file at the shared name, which is all that an older gate reads. Whether the
// store answers revoked is not asked: that may rest on a key a gate does not
// hold.
func stop(kf authority.KeyFile, store *plane.Store, unit string, version int) error {
	rec, err := store.Record(unit, version)
	if err != nil {
		return err
	}
	owner := rec.Payload.OwnerKeyID
	if kf.KeyID != owner {
		return fmt.Errorf("stop: key %s is not the record's owner_keyid %q", kf.KeyID, owner)
	}
	own := plane.UnitRef{Name: unit, Version: version}
	var ownSpecs, others, notShown []string
	for _, hash := range rec.Payload.Specs {
		names, named, shown := store.PayloadUnit(hash)
		ref, before := store.OwnTombstone(hash, owner)
		switch {
		case !shown:
			notShown = append(notShown, hash)
		case named && names == own:
			ownSpecs = append(ownSpecs, hash)
		default:
			others = append(others, hash)
			switch {
			case before == plane.TombstoneCounts:
				fmt.Printf("already revoked by the owner %s (ref %q)\n", hash, ref)
			case !named:
				fmt.Printf("nothing written for %s: its payload names no unit, and this stop is for unit %s version %d\n", hash, unit, version)
			default:
				fmt.Printf("nothing written for %s: its payload names unit %s version %d, and this stop is for unit %s version %d\n",
					hash, names.Name, names.Version, unit, version)
			}
			continue
		}
		ref, found, err := store.KeepTombstone(hash, owner)
		signed := err == nil && !found && shown
		if signed {
			var tomb plane.Envelope
			if tomb, err = kf.RevocationTombstone(hash, rec.Address); err == nil {
				var stands plane.RevocationPayload
				stands, err = store.Revoke(tomb)
				ref = stands.Ref
			}
		}
		switch {
		case err != nil:
			// Go on with the rest; the last look below decides the exit.
			fmt.Fprintf(os.Stderr, "control: stop: %s: %v\n", hash, err)
		case signed && ref == rec.Address:
			fmt.Printf("revoked %s (ref %q)\n", hash, ref)
		case signed || before == plane.TombstoneCounts: // signed: another command with this key was first
			fmt.Printf("already revoked by the owner %s (ref %q)\n", hash, ref)
		case found:
			fmt.Printf("kept the owner's earlier revocation of %s in its own file (ref %q)\n", hash, ref)
		default:
			fmt.Printf("nothing written for %s: the store cannot show that it is a specification of unit %s version %d\n", hash, unit, version)
		}
	}
	var lacking, ownLacking []string
	for _, hash := range rec.Payload.Specs {
		_, inOwn := store.OwnTombstone(hash, owner)
		_, inShared := store.SharedTombstoneBy(hash, owner)
		if inOwn != plane.TombstoneCounts && slices.Contains(ownSpecs, hash) {
			ownLacking = append(ownLacking, hash)
		}
		secured := inOwn == plane.TombstoneCounts && inShared != plane.TombstoneAbsent
		sayShared(hash, inShared, secured)
		if secured {
			continue
		}
		lacking = append(lacking, hash)
		what, next := "no tombstone by the record's owner is found", "repeat the stop"
		switch {
		case slices.Contains(others, hash):
			next = "it is not of this unit and version: revoke it by its hash with the owner's key"
		case slices.Contains(notShown, hash) && inOwn != plane.TombstoneCounts && inShared != plane.TombstoneCounts:
			next = "revoke this hash with the owner's key (control revoke) and repeat the stop; do not put the specification back first"
		}
		switch {
		case inOwn == plane.TombstoneCounts:
			what = "no file is at the shared name, which is all that a gate of v0.1.1 or earlier reads"
		case inOwn == plane.TombstoneUnreadable:
			what = "what stands in the owner's own file cannot be read"
		case inShared == plane.TombstoneCounts:
			what = "the owner's tombstone stands in the shared file alone, where an older command can replace it"
		}
		fmt.Printf("not secured: %s: %s; %s\n", hash, what, next)
	}
	// Said apart from the exit, of the owner's own files alone.
	switch {
	case len(ownSpecs) == 0:
		fmt.Printf("no listed hash is shown to be a specification of unit %s version %d\n", unit, version)
	case len(ownLacking) > 0:
		fmt.Printf("listed specifications shown to be of unit %s version %d that are not revoked in the owner's own file: %s\n",
			unit, version, strings.Join(ownLacking, ", "))
	default:
		fmt.Printf("every listed specification shown to be of unit %s version %d is revoked in the owner's own file\n", unit, version)
	}
	if len(lacking) > 0 {
		return fmt.Errorf("stop: not secured: %s", strings.Join(lacking, ", "))
	}
	fmt.Printf("every specification record %s lists is revoked in the own file of its owner %s\n", rec.Address, owner)
	return nil
}

func main() {
	if len(os.Args) < 2 {
		fail(fmt.Errorf("usage: control <keygen|root|attest|publish|revoke|promote|show|attest-record|publish-record|stop> ..."))
	}
	names, known := required[os.Args[1]]
	if !known {
		fail(fmt.Errorf("unknown subcommand %q", os.Args[1]))
	}
	a, err := flags.Pair(os.Args[2:], names, optional[os.Args[1]])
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
		printPolicy(hash, payload)
		fmt.Printf("attested %s by %s -> %s\n", hash, kf.KeyID, a["-out"])

	case "show":
		if err := show(a); err != nil {
			fail(fmt.Errorf("show: %s", ascii(err.Error())))
		}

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
		// What was signed is not always the text of -ref: a byte that is no UTF-8 is
		// signed as U+FFFD.
		payload, err := tomb.PayloadBytes()
		if err != nil {
			fail(err)
		}
		signed, err := plane.ParseRevocationPayload(payload)
		if err != nil {
			fail(err)
		}
		rp, err := store.Revoke(tomb)
		_, shared := store.SharedTombstoneBy(signed.Revoke, kf.KeyID)
		if err != nil {
			sayShared(signed.Revoke, shared, false)
			fail(err)
		}
		if rp.Ref != signed.Ref {
			fmt.Printf("already revoked %s by this key: its own file keeps the earlier revocation (ref %q), and the new one was not filed\n", rp.Revoke, rp.Ref)
		} else {
			fmt.Printf("revoked %s (ref %s)\n", rp.Revoke, rp.Ref)
		}
		sayShared(rp.Revoke, shared, true)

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
