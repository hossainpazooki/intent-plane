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

func (d desk) stopUnder(key, rootFile string) (string, bool) {
	d.t.Helper()
	return d.run("stop", "-key", d.path(key), "-root", d.path(rootFile), "-store", d.path("store"), "-unit", "desk-1", "-version", "1")
}

// What a gate answers after a stop does not depend on the trust root the stop
// was given: one stop under each of three roots, then every listed hash asked
// under all three and under a root that does not hold the owner's key.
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
			for hash, ref := range map[string]string{none: address, byOwner: "the owner's earlier reason", byB: address, byC: address} {
				for gate, store := range honoring {
					if _, err := store.Resolve(hash, nil); err != (plane.RevokedError{Ref: ref}) {
						t.Errorf("a gate under %s answers %v, want revoked with %q", gate, err, ref)
					}
				}
				if _, err := notHonoring.Resolve(hash, nil); err != plane.ErrUnattested {
					t.Errorf("a gate that does not honor the record answers %v, want unattested", err)
				}
			}
			if d.read(tombstoneFile(byOwner)) != kept {
				t.Error("stop rewrote the owner's own earlier tombstone")
			}
		})
	}
}

// Another key's tombstone leaves the store when the stop replaces it, so its
// signer and reference are printed, and before the line on the new one. A file
// that is no verified tombstone is replaced without that line.
func TestStopPrintsATombstoneBeforeItReplacesIt(t *testing.T) {
	d := newDesk(t)
	c, err := authority.Keygen(d.path("c.json"))
	if err != nil {
		t.Fatal(err)
	}
	none, byOwner := d.publish(d.spec("none", 1)), d.publish(d.spec("by-owner", 1))
	byB, byC, torn := d.publish(d.spec("by-b", 1)), d.publish(d.spec("by-c", 1)), d.publish(d.spec("torn", 1))
	d.file(none, byOwner, byB, byC, torn)
	d.revokedEarlier(d.owner, byOwner, "the owner's earlier reason")
	d.revokedEarlier(d.b, byB, "b's reason")
	d.revokedEarlier(c, byC, "c's reason")
	d.write(tombstoneFile(torn), []byte(`{`))

	out, ok := d.stop("owner.json")
	if !ok {
		t.Fatalf("stop: %s", out)
	}
	printed := strings.Index(out, "replacing the tombstone on "+byB+" signed by "+d.b.KeyID+` (ref "b's reason")`)
	written := strings.Index(out, "revoked "+byB)
	if printed < 0 || written < printed {
		t.Errorf("b's signer and reference are not printed ahead of the write:\n%s", out)
	}
	if n := strings.Count(out, "replacing "); n != 1 {
		t.Errorf("%d tombstones are said to be replaced, want 1:\n%s", n, out)
	}
	for _, hash := range []string{none, byB, byC, torn} {
		if _, ok := d.store.TombstoneBy(hash, d.owner.KeyID); !ok {
			t.Errorf("%s does not carry the owner's tombstone:\n%s", hash, out)
		}
	}
}

// The read-back asks every listed hash, and asks for the owner's signature.
func TestStopReadsBackEveryListedSpecification(t *testing.T) {
	const lacks = "no tombstone by the record's owner on "

	// The first hash carries the owner's tombstone and is left as it is. The
	// second name is a link to the same file, so writing the second tombstone
	// takes the first one away.
	t.Run("a hash it left", func(t *testing.T) {
		d := newDesk(t)
		h1, h2 := d.publish(d.spec("one", 1)), d.publish(d.spec("two", 1))
		d.file(h1, h2)
		d.revokedEarlier(d.owner, h1, "earlier")
		if err := os.Link(d.path(tombstoneFile(h1)), d.path(tombstoneFile(h2))); err != nil {
			t.Fatal(err)
		}
		out, ok := d.stop("owner.json")
		if _, left := d.store.TombstoneBy(h1, d.owner.KeyID); left || strings.Contains(out, "\nrevoked "+h1) || !strings.Contains(out, "revoked "+h2) {
			t.Fatalf("the first hash must be left and then lose its tombstone, or this tests nothing:\n%s", out)
		}
		if ok || !strings.Contains(out, lacks+h1) {
			t.Errorf("ok = %v with no tombstone on %s:\n%s", ok, h1, out)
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
