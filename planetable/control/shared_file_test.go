package main_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/authority"
)

// What revoke and stop say and do about the file that all keys share (§2.6).

// damaged is the line for a shared file that cannot be read.
func damaged(hash string) string {
	return "this command cannot read the shared file for " + hash + ". A gate that cannot read it either refuses under this policy. " +
		"Leave it where it is; docs/integration.md says how to clear it\n"
}

var takingItOut = regexp.MustCompile(`(?i)\b(take|taking|remove|removing|delete|deleting|move|moving|rename)\b`)

// names checks that a command's output has the line for each of hashes, once and
// with no other line on that file, and for no other hash, and that it tells
// nobody to take a file out.
func (d desk) names(when, out string, hashes ...string) {
	d.t.Helper()
	var wrong []string
	for _, hash := range hashes {
		if strings.Count(out, damaged(hash)) != 1 || strings.Count(out, "the shared file for "+hash) != 1 {
			wrong = append(wrong, hash)
		}
	}
	if len(wrong) > 0 {
		d.t.Errorf("%s: no line, or not one alone, for the damaged shared file of %s:\n%s", when, strings.Join(wrong, ", "), out)
	}
	if n := strings.Count(out, "this command cannot read the shared file"); n > len(hashes) {
		d.t.Errorf("%s: %d shared files are said to be damaged, want %d:\n%s", when, n, len(hashes), out)
	}
	if word := takingItOut.FindString(out); word != "" {
		d.t.Errorf("%s: the output says %q:\n%s", when, word, out)
	}
}

// damage puts what cannot be read at the shared name of hash, and returns the
// check that it is still there as it was.
func (d desk) damage(kind, hash string) (untouched func(when string)) {
	d.t.Helper()
	file := tombstoneFile(hash)
	if err := os.RemoveAll(d.path(file)); err != nil {
		d.t.Fatal(err)
	}
	text, mode := map[string]string{"torn": `{"payl`, "no right to read": `{"payl`}[kind], fs.FileMode(0)
	switch kind {
	case "a folder":
		mode = fs.ModeDir
		if err := os.Mkdir(d.path(file), 0o755); err != nil {
			d.t.Fatal(err)
		}
	case "a link to nothing":
		mode = fs.ModeSymlink
		if err := os.Symlink("nothing", d.path(file)); err != nil {
			d.t.Skip("no such link can be made here")
		}
	default:
		d.write(file, []byte(text))
	}
	if kind == "no right to read" {
		if err := os.Chmod(d.path(file), 0); err != nil {
			d.t.Fatal(err)
		}
		if _, err := os.ReadFile(d.path(file)); err == nil {
			d.t.Skip("this account reads every file")
		}
	}
	return func(when string) {
		d.t.Helper()
		if kind == "no right to read" { // taken for the look alone
			if err := os.Chmod(d.path(file), 0o600); err != nil {
				d.t.Fatal(err)
			}
			defer os.Chmod(d.path(file), 0)
		}
		info, err := os.Lstat(d.path(file))
		if err != nil || info.Mode().Type() != mode || d.there(file) != text {
			d.t.Errorf("%s: the damaged shared file was changed (%v)", when, err)
		}
	}
}

// ownersStop is the stop of desk-1 version 1 with its owner's key.
func (d desk) ownersStop() []string { return d.stopArgs("owner.json", "root.json") }

// blocked puts a folder that is not empty at the name of key's own file for
// hash, so that no system can write that file.
func (d desk) blocked(hash string, key authority.KeyFile) (folder string) {
	d.t.Helper()
	folder = d.ownFile(hash, key)
	if err := os.MkdirAll(filepath.Join(d.path(folder), "x"), 0o755); err != nil {
		d.t.Fatal(err)
	}
	return folder
}

func (d desk) keygen(name string) authority.KeyFile {
	d.t.Helper()
	key, err := authority.Keygen(d.path(name))
	if err != nil {
		d.t.Fatal(err)
	}
	return key
}

var damages = []string{"torn", "empty", "a folder", "a link to nothing", "no right to read"}

// revoke names a shared file that cannot be read, for a key that had not
// revoked and for one that had, and leaves it. What else it says and its exit
// are as without the damage.
func TestRevokeNamesADamagedSharedFile(t *testing.T) {
	for _, kind := range damages {
		t.Run(kind, func(t *testing.T) {
			d := newDesk(t)
			hash, whole := d.publish(d.spec("one", 0)), d.publish(d.spec("two", 0))
			d.good(d.revokeArgs("b.json", hash, "the first reason")...)
			untouched := d.damage(kind, hash)
			for _, tc := range []struct{ when, key, ref, says string }{
				{"a key that had not revoked", "owner.json", "why", "revoked " + hash + " (ref why)\n"},
				{"one that had, for the same reason", "b.json", "the first reason", "revoked " + hash + " (ref the first reason)\n"},
				{"one that had, for another reason", "b.json", "again", "already revoked " + hash + " by this key: " + keeps + "\n"},
			} {
				out, errs, code := d.told(d.revokeArgs(tc.key, hash, tc.ref)...)
				if code != 0 || errs != "" || !strings.Contains(out, tc.says) {
					t.Errorf("%s: exit %d, %q, want %q in:\n%s", tc.when, code, errs, tc.says, out)
				}
				d.names(tc.when, out, hash)
				untouched(tc.when)
			}
			d.names("a policy whose shared file is whole", d.good(d.revokeArgs("owner.json", whole, "why")...))
		})
	}
	// Nor does a key that the root does not hold write anything there, and whoever used
	// it hears of the file too.
	t.Run("a key that the root does not hold", func(t *testing.T) {
		d := newDesk(t)
		hash := d.publish(d.spec("one", 0))
		untouched, stranger := d.damage("torn", hash), d.keygen("stranger.json")
		out, errs, code := d.told(d.revokeArgs("stranger.json", hash, "why")...)
		if code != 1 || !strings.HasPrefix(errs, "control: ") || out != damaged(hash) {
			t.Errorf("exit %d, %q, want 1 and one line, on the damaged file:\n%s", code, errs, out)
		}
		untouched("a stranger's revocation")
		if _, err := os.Lstat(d.path(d.ownFile(hash, stranger))); err == nil {
			t.Error("the stranger's key has a file of its own")
		}
	})
	// Then the owner of the store has two things to know, and hears both.
	t.Run("the key's own file cannot be written either", func(t *testing.T) {
		d := newDesk(t)
		hash := d.publish(d.spec("one", 0))
		untouched := d.damage("torn", hash)
		d.blocked(hash, d.owner)
		out, errs, code := d.told(d.revokeArgs("owner.json", hash, "why")...)
		if code != 1 || !strings.HasPrefix(errs, "control: ") || strings.Contains(out, "revoked "+hash) {
			t.Errorf("exit %d, %q, want 1 and no word of a revocation:\n%s", code, errs, out)
		}
		d.names("a revocation that was not filed", out, hash)
		untouched("a revocation that was not filed")
	})
}

// stop names every listed hash whose shared file cannot be read, whatever it
// did about the hash, and its exit does not rest on it.
func TestStopNamesEveryDamagedSharedFile(t *testing.T) {
	for _, kind := range damages {
		t.Run(kind, func(t *testing.T) {
			d := newDesk(t)
			other := func(name string) string {
				return d.publish(d.specUnder(name, &plane.UnitRef{Name: "desk-2", Version: 1}))
			}
			fresh, before, gone := d.publish(d.spec("fresh", 1)), d.publish(d.spec("before", 1)), d.publish(d.spec("gone", 1))
			othersBefore, whole := other("before"), d.publish(d.spec("whole", 1))
			goneNever, othersNever := d.publish(d.spec("gone, never revoked", 1)), other("never revoked")
			for _, hash := range []string{before, gone, othersBefore} {
				d.good(d.revokeArgs("owner.json", hash, "the first reason")...)
			}
			d.gone(envelopeFile(gone))
			d.gone(envelopeFile(goneNever))
			secured, lacking := []string{fresh, before, gone, othersBefore}, []string{goneNever, othersNever}
			var checks []func(when string)
			for _, hash := range append(append([]string{}, secured...), lacking...) {
				checks = append(checks, d.damage(kind, hash))
			}
			ask := func(when string, exit int, named ...string) {
				t.Helper()
				out, errs, code := d.told(d.ownersStop()...)
				if code != exit || (errs == "") != (exit == 0) || !strings.Contains(out, allOwn) {
					t.Errorf("%s: exit %d, want %d: %s\n%s", when, code, exit, errs, out)
				}
				d.names(when, out, named...)
				for _, untouched := range checks {
					untouched(when)
				}
			}
			d.putByHand(append([]string{whole}, secured...)...)
			ask("every listed hash is secured", 0, secured...)
			ask("again", 0, secured...)
			d.putByHand(append(append([]string{whole}, secured...), lacking...)...)
			ask("two are not", 1, append(secured, lacking...)...)
		})
	}
}

// Where a hash is not secured, the shared file is no matter of its own: that
// it holds another key's tombstone is not said.
func TestNothingIsSaidOfTheSharedFileWhereTheHashIsNotSecured(t *testing.T) {
	d := newDesk(t)
	blocked, gone := d.publish(d.spec("blocked", 1)), d.publish(d.spec("gone", 1))
	other := d.publish(d.specUnder("other", nil))
	d.putByHand(blocked, gone, other)
	for _, hash := range []string{blocked, gone, other} {
		d.revokedEarlier(d.b, hash, "b's reason")
	}
	d.gone(envelopeFile(gone))
	d.blocked(blocked, d.owner)
	for command, args := range map[string][]string{"stop": d.ownersStop(), "revoke": d.revokeArgs("owner.json", blocked, "why")} {
		if out, _, code := d.told(args...); code != 1 || strings.Contains(out, "the shared file for ") {
			t.Errorf("%s: exit %d, want 1 and nothing on the shared file:\n%s", command, code, out)
		}
	}
}

// The guide's steps for a shared file that cannot be read (docs/integration.md),
// by the two keys whose older commands left it torn. After each step three gates
// are asked: one that holds the one key, one that holds the other, and one that
// holds neither. The first two never approve. Each of them is updated, as step 2
// asks.
func TestTheGuidesStepsClearADamagedSharedFile(t *testing.T) {
	const torn = "plane: spec revoked: unreadable-tombstone"
	for name, unit := range map[string]*plane.UnitRef{
		"each repeats its revoke":                      nil,
		"the owner repeats the stop, and b the revoke": {Name: "desk-1", Version: 1},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			author := d.keygen("author.json")
			withOwner, withB := d.under("with-owner.root", author, d.owner), d.under("with-b.root", author, d.b)
			withNeither := d.under("with-neither.root", author, d.keygen("stranger.json"))
			env, hash, err := author.Attest(d.specUnder("one", unit))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := withNeither.Publish(env); err != nil {
				t.Fatal(err)
			}
			// What a gate without the record owner's key says of the unit's policy.
			ofTheOwner, atTheEnd, repeat := "the owner's reason, a long one", "resolves", d.revokeArgs("owner.json", hash, "the owner's reason, a long one")
			if unit != nil {
				ofTheOwner, atTheEnd, repeat = d.putByHand(hash), plane.ErrUnattested.Error(), d.ownersStop()
			}
			d.answers(withOwner, hash, "resolves")
			d.answers(withNeither, hash, atTheEnd)

			// Both wrote at the start of the file, and the shorter text ended last.
			file := tombstoneFile(hash)
			long, short := d.revokedEarlier(d.owner, hash, ofTheOwner), d.revokedEarlier(d.b, hash, "b's")
			d.write(file, []byte(short+long[len(short):]))
			ask := func(when, owner, b, neither string) {
				t.Helper()
				t.Log(when)
				d.answers(withOwner, hash, owner)
				d.answers(withB, hash, b)
				d.answers(withNeither, hash, neither)
			}
			ask("before the first step", torn, torn, torn)

			// 1. Let each key that revoked the policy repeat its revoke or stop.
			kept := d.read(file)
			byOwner, byB := "plane: spec revoked: "+ofTheOwner, "plane: spec revoked: b's"
			d.names("the owner", d.good(repeat...), hash)
			ask("after the owner's in step 1", byOwner, torn, torn)
			repeatB := d.revokeArgs("b.json", hash, "b's")
			d.names("b", d.good(repeatB...), hash)
			ask("after b's in step 1", byOwner, byB, torn)
			if d.read(file) != kept {
				t.Error("a command changed the damaged file")
			}

			// 4. Take the file out, and repeat one of these commands, here each in turn.
			for key, args := range map[authority.KeyFile][]string{d.owner: repeat, d.b: repeatB} {
				d.gone(file)
				ask("with the file taken out in step 4", byOwner, byB, atTheEnd)
				d.names("the command repeated last", d.good(args...))
				if own := d.there(d.ownFile(hash, key)); own == "" || d.there(file) != own {
					t.Error("the shared name was not filled with the tombstone of the key that repeated its command")
				}
				ask("after step 4", byOwner, byB, atTheEnd)
			}
		})
	}
}

// Where every file stands, a repeated command writes nothing, not even a
// temporary file: the folder's own time says so on every system.
func TestARepeatedCommandWritesNothing(t *testing.T) {
	d := newDesk(t)
	own, beside := d.publish(d.spec("one", 1)), d.publish(d.spec("two", 1))
	d.file(own, beside)
	d.revokedEarlier(d.b, beside, "b's reason")
	d.good(d.ownersStop()...)
	before, long := d.whole(), time.Unix(1_000_000_000, 0)
	for name, args := range map[string][]string{
		"stop": d.ownersStop(), "revoke": d.revokeArgs("owner.json", own, "again"), "revoke, beside another key's": d.revokeArgs("owner.json", beside, "again"),
	} {
		if err := os.Chtimes(d.path("store"), long, long); err != nil {
			t.Fatal(err)
		}
		out, errs, code := d.told(args...)
		if code != 0 || errs != "" || !strings.Contains(out, "already revoked ") {
			t.Errorf("%s: exit %d, %q:\n%s", name, code, errs, out)
		}
		info, err := os.Stat(d.path("store"))
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(long) || d.whole() != before {
			t.Errorf("%s made, changed or took away a file", name)
		}
	}
}

// A folder that takes no new file: where every file stands, whatever it is that
// stands at the shared name, both commands say so and exit zero. Where one is
// missing, the error is there and the exit is 1.
func TestNoRoomIsNeededWhereEveryFileStands(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("a folder that takes no new file: not by its mode on Windows, nor for root")
	}
	d := newDesk(t)
	own, byB, torn, link := d.publish(d.spec("own", 1)), d.publish(d.spec("by-b", 1)), d.publish(d.spec("torn", 1)), d.publish(d.spec("link", 1))
	noShared, noOwn := d.publish(d.spec("no shared file", 1)), d.publish(d.spec("no own file", 1))
	standing, missing := []string{own, byB, torn, link}, []string{noShared, noOwn}
	d.revokedEarlier(d.b, byB, "b's reason")
	for _, hash := range append(append([]string{}, standing...), noShared) {
		d.good(d.revokeArgs("owner.json", hash, "the first reason")...)
	}
	untouched := d.damage("torn", torn)
	d.gone(tombstoneFile(link))
	if err := os.Symlink("nowhere", d.path(tombstoneFile(link))); err != nil {
		t.Fatal(err)
	}
	d.gone(tombstoneFile(noShared))
	d.revokedEarlier(d.owner, noOwn, "the first reason")
	room := func(mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(d.path("store"), mode); err != nil {
			t.Fatal(err)
		}
	}
	defer room(0o755)

	d.putByHand(standing...)
	room(0o555)
	out, errs, code := d.told(d.ownersStop()...)
	if code != 0 || errs != "" || strings.Count(out, "already revoked by the owner ") != len(standing) {
		t.Errorf("stop: exit %d, %q:\n%s", code, errs, out)
	}
	d.names("stop", out, torn, link)
	for _, hash := range standing {
		out, errs, code := d.told(d.revokeArgs("owner.json", hash, "again")...)
		if code != 0 || errs != "" || !strings.Contains(out, "already revoked "+hash) {
			t.Errorf("revoke: exit %d, %q:\n%s", code, errs, out)
		}
	}
	untouched("the commands")

	for _, hash := range missing {
		room(0o755)
		d.putByHand(own, hash)
		room(0o555)
		if out, errs, code := d.told(d.ownersStop()...); code != 1 || !strings.Contains(errs, "control: stop: "+hash+": ") || strings.Contains(errs, own) {
			t.Errorf("stop with a file missing: exit %d, want 1 and an error for %s alone: %s\n%s", code, hash, errs, out)
		}
		if out, errs, code := d.told(d.revokeArgs("owner.json", hash, "again")...); code != 1 || errs == "" || out != "" {
			t.Errorf("revoke with a file missing: exit %d, want 1 and an error alone: %s\n%s", code, errs, out)
		}
	}
}

// revoke asks for the reason that it signed. Bytes that are no UTF-8 are signed
// as U+FFFD, and that is no other reason. On Windows only half of a surrogate
// pair reaches a command so.
func TestRevokeComparesTheReasonThatItSigned(t *testing.T) {
	for given, signed := range map[string]string{
		"caf\xe9 1":         "caf\uFFFD 1",
		"caf\xed\xa0\x80 1": "caf\uFFFD\uFFFD\uFFFD 1",
		"caf\uFFFD 1":       "caf\uFFFD 1",
		"<caf\u00e9> & 1":   "<caf\u00e9> & 1",
	} {
		d := newDesk(t)
		hash := d.publish(d.spec("one", 0))
		for _, when := range []string{"the first time", "again"} {
			if out := d.good(d.revokeArgs("owner.json", hash, given)...); out != "revoked "+hash+" (ref "+signed+")\n" {
				t.Errorf("-ref %q %s: %q", given, when, out)
			}
		}
		if ref, _ := d.store.OwnTombstone(hash, d.owner.KeyID); ref != signed {
			t.Errorf("-ref %q: %q is signed, want %q", given, ref, signed)
		}
		if out := d.good(d.revokeArgs("owner.json", hash, given+"2")...); !strings.HasPrefix(out, "already revoked "+hash) {
			t.Errorf("-ref %q, then another: %q", given, out)
		}
	}
}

// A key that the trust root holds under two ids is one key: what it signed
// under the one is its own under the other.
func TestAKeyUnderTwoIDsIsOneKey(t *testing.T) {
	desks := func(t *testing.T) (d desk, second authority.KeyFile) {
		d = newDesk(t)
		second = d.owner
		second.KeyID = "the-owners-second-id"
		raw, err := json.Marshal(second)
		if err != nil {
			t.Fatal(err)
		}
		d.write("second.json", raw)
		d.store = d.under("root.json", d.owner, second, d.b)
		return d, second
	}
	silent := func(t *testing.T, when, out string) {
		t.Helper()
		if strings.Contains(out, "the shared file for ") {
			t.Errorf("%s: the shared file holds this key's tombstone, and the output says something of it:\n%s", when, out)
		}
	}
	for _, order := range [][2]string{{"owner.json", "second.json"}, {"second.json", "owner.json"}} {
		t.Run("revoke with "+order[0]+", then "+order[1], func(t *testing.T) {
			d, _ := desks(t)
			hash := d.publish(d.spec("one", 0))
			for _, key := range order {
				silent(t, key, d.good(d.revokeArgs(key, hash, "why")...))
			}
		})
	}
	t.Run("stop", func(t *testing.T) {
		d, second := desks(t)
		own, other := d.publish(d.spec("one", 1)), d.publish(d.specUnder("two", nil))
		d.revokedEarlier(second, own, "earlier")
		d.revokedEarlier(second, other, "earlier")
		d.putByHand(own)
		out := d.good(d.ownersStop()...)
		if !strings.Contains(out, "kept the owner's earlier revocation of "+own) {
			t.Errorf("the earlier revocation was not kept:\n%s", out)
		}
		silent(t, "stop", out)
		// Of another unit, and in the shared file alone: that is what is missing.
		d.putByHand(own, other)
		out, _, code := d.told(d.ownersStop()...)
		if code != 1 || !strings.Contains(out, "not secured: "+other+": "+sharedAlone) {
			t.Errorf("exit %d, want 1 and %q:\n%s", code, sharedAlone, out)
		}
		silent(t, "stop with a hash of no unit", out)
	})
}

// A revocation that could not be filed ends with 1, on every system: a folder
// stands at the name of the key's own file. The shared file is written all the
// same, and nothing says that the policy is revoked.
func TestRevokeEndsWithOneWhereItCouldNotWrite(t *testing.T) {
	d := newDesk(t)
	hash := d.publish(d.spec("one", 0))
	folder := d.blocked(hash, d.owner)
	out, errs, code := d.told(d.revokeArgs("owner.json", hash, "why")...)
	if code != 1 || out != "" || !strings.HasPrefix(errs, "control: ") || !strings.Contains(errs, filepath.Base(folder)) {
		t.Errorf("exit %d, %q, want 1 and an error that names the file:\n%s", code, errs, out)
	}
	if d.there(tombstoneFile(hash)) == "" {
		t.Error("the shared file was not tried")
	}
	if err := os.RemoveAll(d.path(folder)); err != nil {
		t.Fatal(err)
	}
	d.good(d.revokeArgs("owner.json", hash, "why")...)
}
