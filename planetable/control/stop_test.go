package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/authority"
)

// under writes a trust-root file that holds keys and returns the desk's store
// as a gate with that root opens it.
func (d desk) under(rootFile string, keys ...authority.KeyFile) *plane.Store {
	d.t.Helper()
	held := map[string]string{}
	for _, k := range keys {
		held[k.KeyID] = k.Public
	}
	raw, _ := json.Marshal(map[string]any{"keys": held})
	d.write(rootFile, raw)
	root, err := plane.ParseTrustRoot(raw)
	if err != nil {
		d.t.Fatal(err)
	}
	store, err := plane.OpenStore(d.path("store"), root)
	if err != nil {
		d.t.Fatal(err)
	}
	return store
}

func tombstoneFile(hash string) string { return filepath.Join("store", hash+".revoked.json") }

// revokedEarlier writes key's own tombstone for hash and returns the file's text.
func (d desk) revokedEarlier(key authority.KeyFile, hash, ref string) string {
	d.t.Helper()
	env, err := key.RevocationTombstone(hash, ref)
	if err != nil {
		d.t.Fatal(err)
	}
	raw, err := json.Marshal(env)
	if err != nil {
		d.t.Fatal(err)
	}
	d.write(tombstoneFile(hash), raw)
	return string(raw)
}

func (d desk) stopArgs(key, rootFile string) []string {
	return []string{"stop", "-key", d.path(key), "-root", d.path(rootFile), "-store", d.path("store"), "-unit", "desk-1", "-version", "1"}
}

func (d desk) stopUnder(key, rootFile string) (string, bool) {
	d.t.Helper()
	return d.run(d.stopArgs(key, rootFile)...)
}

// What a gate answers after a stop does not depend on the trust root the stop
// was given: one stop under each of three roots, then every listed hash asked
// under all three and under a root that does not hold the owner's key. Another
// key's earlier tombstone goes on counting where a gate holds that key.
func TestStopHoldsUnderOtherTrustRoots(t *testing.T) {
	for _, given := range []string{"owner.root", "owner-b.root", "owner-b-c.root"} {
		t.Run("stop under "+given, func(t *testing.T) {
			d := newDesk(t)
			c, err := authority.Keygen(d.path("c.json"))
			if err != nil {
				t.Fatal(err)
			}
			honoring := map[string]*plane.Store{
				"owner.root":     d.under("owner.root", d.owner),
				"owner-b.root":   d.under("owner-b.root", d.owner, d.b),
				"owner-b-c.root": d.under("owner-b-c.root", d.owner, d.b, c),
			}
			notHonoring := d.under("b-c.root", d.b, c)

			none, byOwner := d.publish(d.spec("none", 1)), d.publish(d.spec("by-owner", 1))
			byB, byC := d.publish(d.spec("by-b", 1)), d.publish(d.spec("by-c", 1))
			address := d.file(none, byOwner, byB, byC)
			kept := d.revokedEarlier(d.owner, byOwner, "the owner's earlier reason")
			d.revokedEarlier(d.b, byB, "b's reason")
			d.revokedEarlier(c, byC, "c's reason")
			if _, err := honoring["owner-b.root"].Resolve(byC, nil); err != nil {
				t.Fatalf("before the stop c's tombstone must have no force where the root lacks c: %v", err)
			}

			out, ok := d.stopUnder("owner.json", given)
			if !ok {
				t.Fatalf("stop: %s", out)
			}
			first := func(ref string) map[string]string {
				return map[string]string{"owner.root": ref, "owner-b.root": ref, "owner-b-c.root": ref}
			}
			want := map[string]map[string]string{none: first(address), byOwner: first("the owner's earlier reason"), byB: first(address), byC: first(address)}
			want[byB]["owner-b.root"], want[byB]["owner-b-c.root"], want[byC]["owner-b-c.root"] = "b's reason", "b's reason", "c's reason"
			for hash, refs := range want {
				for gate, store := range honoring {
					if _, err := store.Resolve(hash, nil); err != (plane.RevokedError{Ref: refs[gate]}) {
						t.Errorf("a gate under %s answers %v, want revoked with %q", gate, err, refs[gate])
					}
				}
			}
			for hash, want := range map[string]error{none: plane.ErrUnattested, byOwner: plane.ErrUnattested,
				byB: plane.RevokedError{Ref: "b's reason"}, byC: plane.RevokedError{Ref: "c's reason"}} {
				if _, err := notHonoring.Resolve(hash, nil); err != want {
					t.Errorf("a gate that does not honor the record answers %v, want %v", err, want)
				}
			}
			if d.read(tombstoneFile(byOwner)) != kept || d.read(d.ownFile(byOwner, d.owner)) != kept {
				t.Error("the owner's own earlier tombstone does not stand in both files as it was signed")
			}
		})
	}
}

// The stop replaces no file that another key's command may have written, and
// says of none that it did: a tombstone of a key the trust root holds, one of a
// key it does not hold, and a torn file stay byte for byte. The owner's
// tombstone stands beside each.
func TestStopReplacesNothingInTheSharedFile(t *testing.T) {
	d := newDesk(t)
	c, err := authority.Keygen(d.path("c.json"))
	if err != nil {
		t.Fatal(err)
	}
	none, byOwner := d.publish(d.spec("none", 1)), d.publish(d.spec("by-owner", 1))
	byB, byC, torn := d.publish(d.spec("by-b", 1)), d.publish(d.spec("by-c", 1)), d.publish(d.spec("torn", 1))
	address := d.file(none, byOwner, byB, byC, torn)
	d.revokedEarlier(d.owner, byOwner, "the owner's earlier reason")
	before := map[string]string{byB: d.revokedEarlier(d.b, byB, "b's reason"), byC: d.revokedEarlier(c, byC, "c's reason"), torn: "{"}
	d.write(tombstoneFile(torn), []byte(before[torn]))

	out, ok := d.stop("owner.json")
	if !ok || strings.Contains(out, "replac") {
		t.Fatalf("ok = %v: %s", ok, out)
	}
	for hash, raw := range before {
		if d.read(tombstoneFile(hash)) != raw {
			t.Errorf("the shared file of %s was changed", hash)
		}
	}
	for _, hash := range []string{none, byB, byC, torn} {
		if ref, state := d.store.OwnTombstone(hash, d.owner.KeyID); state != plane.TombstoneCounts || ref != address {
			t.Errorf("%s: the owner's own file: ref %q (%v):\n%s", hash, ref, state, out)
		}
	}
}

// lacks starts the error that names the hashes a stop did not secure.
const lacks = "control: stop: not secured: "

// The read-back asks every listed hash, and asks for the owner's signature.
func TestStopReadsBackEveryListedSpecification(t *testing.T) {
	// The first hash was revoked by the owner before, so the stop leaves it as it
	// is. Its tombstone in the owner's own file is lost while the stop goes on.
	t.Run("a hash it left", func(t *testing.T) {
		d := newDesk(t)
		h1, listed := d.many()
		d.file(listed...)
		if out, ok := d.revoke("owner.json", h1, "earlier"); !ok {
			t.Fatal(out)
		}
		out, ok := d.stopAndLose("already revoked by the owner "+h1, d.ownFile(h1, d.owner))
		if ok || !strings.Contains(out, lacks+h1+"\n") {
			t.Errorf("ok = %v with no tombstone in the owner's own file for %s:\n%s", ok, h1, out)
		}
	})

	// Two names of one file are no loss any more: the names of two listed
	// specifications are links to one file, and a write gives its name a new one.
	t.Run("two names of one file", func(t *testing.T) {
		d := newDesk(t)
		h1, h2 := d.publish(d.spec("one", 1)), d.publish(d.spec("two", 1))
		address := d.file(h1, h2)
		if out, ok := d.revoke("owner.json", h1, "earlier"); !ok {
			t.Fatal(out)
		}
		for from, to := range map[string]string{d.ownFile(h1, d.owner): d.ownFile(h2, d.owner), tombstoneFile(h1): tombstoneFile(h2)} {
			if err := os.Link(d.path(from), d.path(to)); err != nil {
				t.Fatal(err)
			}
		}
		if out, ok := d.stop("owner.json"); !ok {
			t.Errorf("the stop:\n%s", out)
		}
		for hash, want := range map[string]string{h1: "earlier", h2: address} {
			if ref, _ := d.store.RevokedRef(hash); ref != want {
				t.Errorf("%s: ref %q, want %q", hash, ref, want)
			}
		}
	})

	// A key file that states the owner's id and holds B's key: nothing it signs
	// verifies, so B's earlier tombstones stay and the store answers revoked.
	t.Run("a hash it could not write, revoked by another key", func(t *testing.T) {
		d := newDesk(t)
		h1, h2 := d.publish(d.spec("one", 1)), d.publish(d.spec("two", 1))
		d.file(h1, h2)
		before := map[string]string{h1: d.revokedEarlier(d.b, h1, "earlier"), h2: d.revokedEarlier(d.b, h2, "earlier")}
		mixed := d.b
		mixed.KeyID = d.owner.KeyID
		raw, _ := json.Marshal(mixed)
		d.write("mixed.json", raw)

		out, ok := d.stop("mixed.json")
		if ok || !strings.Contains(out, lacks+h1+", "+h2) {
			t.Errorf("ok = %v with no tombstone by the owner on either hash:\n%s", ok, out)
		}
		for hash, text := range before {
			if _, revoked := d.store.RevokedRef(hash); !revoked || d.read(tombstoneFile(hash)) != text {
				t.Errorf("b's tombstone on %s did not stay as it was", hash)
			}
		}
	})
}
