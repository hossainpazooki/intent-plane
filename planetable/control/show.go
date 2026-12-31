package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/hossainpazooki/intent-plane/plane"
)

// show prints the policy of a draft, that of an envelope which a key of the root
// signed, or each one of a store, as the gate reads it (CONTRACT.md §2.6). It
// takes no key and writes nothing.
func show(a map[string]string) error {
	switch strings.Join(slices.Sorted(maps.Keys(a)), " ") {
	case "-draft":
		draft, err := os.ReadFile(a["-draft"])
		if err != nil {
			return err
		}
		p, err := plane.ParseSpecPayload(draft)
		if err != nil {
			return err
		}
		printPolicy(plane.SpecHash(draft), p)
		return nil
	case "-env -root", "-root -store":
		root, err := readRoot(a["-root"])
		if err != nil {
			return err
		}
		if dir, given := a["-store"]; given {
			return showStore(dir, root)
		}
		return showEnvelope(a["-env"], root)
	}
	return errors.New("want -draft, or -root and -env, or -root and -store, and no other flags beside them")
}

func showEnvelope(path string, root plane.TrustRoot) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var env plane.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	payload, _, err := env.Verify(root, plane.PayloadType)
	if err != nil {
		return err
	}
	p, err := plane.ParseSpecPayload(payload)
	if err != nil {
		return err
	}
	fmt.Println("policy", plane.SpecHash(payload))
	row("gate", "not asked: no store was looked into")
	printMembers(p)
	return nil
}

func showStore(dir string, root plane.TrustRoot) error {
	// Asked first, since OpenStore makes a folder that is not there.
	if _, err := os.Stat(dir); err != nil {
		return err
	}
	store, err := plane.OpenStore(dir, root)
	if err != nil {
		return err
	}
	hashes, err := store.Hashes()
	if err != nil {
		return err
	}
	if len(hashes) == 0 {
		fmt.Println("no policy in this store")
	}
	for _, hash := range hashes {
		answer, p := ask(store, hash)
		fmt.Println("policy", hash)
		row("gate", answer)
		if p != nil {
			printMembers(*p)
		}
	}
	return nil
}

// ask returns what the store answers a gate for hash now, and the policy, or nil
// where there is none to show. The first word of the answer stands nowhere else
// outside quotation marks.
func ask(store *plane.Store, hash string) (answer string, p *plane.SpecPayload) {
	res, err := store.Resolve(hash, nil)
	if err == nil {
		return "resolves", &res.Payload
	}
	stored, why := store.StoredSpec(hash)
	var revoked plane.RevokedError
	if errors.As(err, &revoked) {
		if why == nil {
			p = &stored
		}
		if _, _, readable := store.TombstoneOf(hash); !readable {
			return "revoked: a tombstone cannot be read", p
		}
		return "revoked " + quote(revoked.Ref), p
	}
	var unread *fs.PathError
	switch {
	case errors.As(why, &unread) && store.Pinned(hash):
		if errors.Is(unread, fs.ErrNotExist) {
			return "pinned, not in the store", nil
		}
		return "pinned, and its envelope cannot be read", nil
	case why == nil && stored.Unit != nil:
		if _, why = store.Record(stored.Unit.Name, stored.Unit.Version); why == nil {
			why = fmt.Errorf("the record of unit %q version %d does not list it", stored.Unit.Name, stored.Unit.Version)
		}
	case why == nil: // the store has changed since Resolve was asked
		why = err
	}
	return "refused: " + reason(why), nil
}

// printPolicy prints a policy under its hash, for attest and promote too.
func printPolicy(hash string, p plane.SpecPayload) {
	fmt.Println("policy", hash)
	printMembers(p)
}

// never ends a line by which the gate refuses every call under the policy.
const never = "this policy never approves"

// printMembers prints every member of p, and each entry of a list on a line of
// its own.
func printMembers(p plane.SpecPayload) {
	row("posture", word(string(p.Posture), string(plane.PostureEnforce), string(plane.PostureShadow)))
	row("action class", quote(p.ActionClass))
	if p.Unit == nil {
		row("unit", "none")
	} else {
		row("unit", quote(p.Unit.Name), "version", strconv.Itoa(p.Unit.Version))
	}
	if len(p.Criteria) == 0 {
		row("criterion", "none:", never)
	}
	for _, c := range p.Criteria {
		row("criterion", quote(c.Name), "threshold", strconv.FormatFloat(c.Threshold, 'f', -1, 64), word(c.Volatility, "stable", "volatile"))
	}
	for _, s := range p.SourcePins {
		row("source pin", quote(s.Name), "passage", quote(s.PassageSHA256))
	}
	for _, u := range p.NamedUnknowns {
		row("named unknown", quote(u.ProvisionID), "passage", quote(u.PassageSHA256), "note", quote(u.Note))
	}
	for _, h := range p.HumanJudgment {
		row("human judgment", quote(h.Name), "passage", quote(h.PassageSHA256), "a person decides:", never)
	}
	row("spec version", strconv.Itoa(p.SpecVersion))
}

func row(what string, values ...string) {
	fmt.Printf("  %-13s %s\n", what, strings.Join(values, " "))
}

// word writes s, a posture or a volatility, as it is where it is one of known. The
// gate refuses every call under a policy that has another one.
func word(s string, known ...string) string {
	if slices.Contains(known, s) {
		return s
	}
	return quote(s) + " unknown to the gate: " + never
}

// quote writes s as a JSON text in plain ASCII, so that it cannot look like
// another text or like a line of the output.
func quote(s string) string {
	return `"` + ascii(strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)) + `"`
}

// ascii writes each character of s that is not printed ASCII as \u and four hex
// digits, one above U+FFFF as two of them, as JSON does.
func ascii(s string) string {
	var b strings.Builder
	for _, r := range s {
		if ' ' <= r && r <= '~' {
			b.WriteRune(r)
			continue
		}
		for _, unit := range utf16.AppendRune(nil, r) {
			fmt.Fprintf(&b, `\u%04x`, unit)
		}
	}
	return b.String()
}

// reason is err in plain ASCII, with the path of a file in quotation marks: a
// folder's name can be any word.
func reason(err error) string {
	text := err.Error()
	var file *fs.PathError
	if errors.As(err, &file) {
		text = strings.Replace(text, file.Path, quote(file.Path), 1)
	}
	return ascii(text)
}
