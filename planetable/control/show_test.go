package main_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
	"github.com/hossainpazooki/intent-plane/planetable/authority"
)

// What show, attest and promote print of a policy (CONTRACT.md §2.6; §5.4 claim 29).

// told runs control and returns what it writes to each stream, and its exit.
func (d desk) told(args ...string) (stdout, stderr string, code int) {
	d.t.Helper()
	cmd := exec.Command(controlBin, args...)
	var out, errs strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); cmd.ProcessState == nil {
		d.t.Fatal(err)
	}
	return out.String(), errs.String(), cmd.ProcessState.ExitCode()
}

// good is what control prints where it has to succeed.
func (d desk) good(args ...string) string {
	d.t.Helper()
	out, errs, code := d.told(args...)
	if code != 0 {
		d.t.Fatalf("control %s: exit %d: %s", args[0], code, errs)
	}
	return out
}

// refuses runs show, which has to end with exit 1 and a reason that matches
// says, and to print nothing else. The reason holds none of hidden.
func (d desk) refuses(what, says string, hidden []string, args ...string) {
	d.t.Helper()
	out, errs, code := d.told(append([]string{"show"}, args...)...)
	if code != 1 || out != "" {
		d.t.Errorf("%s: exit %d, want 1 and nothing printed:\n%s", what, code, out)
	}
	if !strings.HasPrefix(errs, "control: ") || !regexp.MustCompile(says).MatchString(errs) || strings.Contains(errs, "unknown subcommand") {
		d.t.Errorf("%s: the reason does not match %s: %s", what, says, errs)
	}
	for _, text := range hidden {
		if strings.Contains(errs, text) {
			d.t.Errorf("%s: the reason tells %q of the policy: %s", what, text, errs)
		}
	}
}

// line is one line of what a command prints.
type line struct {
	raw   string
	texts []string // what stands in quotation marks, read back
	rest  string   // what stands outside them
	words []string // the words and numbers in rest
}

var (
	quotedRe = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	wordRe   = regexp.MustCompile(`[A-Za-z0-9_+-]+(\.[0-9]+)?`)
)

// lines reads what a command printed: plain ASCII, with each text in quotation
// marks. A text is read back as JSON, where any character can be \u and four
// hex digits.
func (d desk) lines(out string) (all []line) {
	d.t.Helper()
	for raw := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		if strings.ContainsFunc(raw, func(r rune) bool { return r < ' ' || r > '~' }) {
			d.t.Errorf("a line that is not plain ASCII: %+q", raw)
		}
		l := line{raw: raw}
		l.rest = quotedRe.ReplaceAllStringFunc(raw, func(one string) string {
			var text string
			if err := json.Unmarshal([]byte(one), &text); err != nil {
				d.t.Errorf(`%+q has a character that is not written as \u and four hex digits: %v`, one, err)
			}
			l.texts = append(l.texts, text)
			return " "
		})
		l.words = wordRe.FindAllString(l.rest, -1)
		all = append(all, l)
	}
	return all
}

// gateWords say what the gate answers for a policy, and stand for nothing else,
// so that whoever searches the output for one finds those policies alone.
var gateWords = []string{"resolves", "revoked", "refused", "pinned"}

// answers returns the lines that have such a word outside quotation marks, a
// line once for each. The one that says that no store was asked is not among them.
func answers(all []line) (said []line) {
	for _, l := range all {
		for _, w := range l.words {
			if slices.Contains(gateWords, w) && !l.asksNoStore() {
				said = append(said, l)
			}
		}
	}
	return said
}

// asksNoStore says whether the line tells that no store was looked into. That
// the policy is in none is something else, and is not known then.
func (l line) asksNoStore() bool {
	return regexp.MustCompile(`\bno store was (looked|asked)`).MatchString(l.rest)
}

// known are the texts that may stand without quotation marks.
var known = []string{"enforce", "shadow", "stable", "volatile"}

// holds says whether the line shows v, a text or a number of a policy.
func (l line) holds(v reflect.Value) bool {
	switch {
	case v.Kind() == reflect.String:
		return slices.Contains(l.texts, v.String()) || slices.Contains(known, v.String()) && slices.Contains(l.words, v.String())
	case v.CanInt():
		return slices.Contains(l.words, strconv.FormatInt(v.Int(), 10))
	}
	return slices.Contains(l.words, strconv.FormatFloat(v.Float(), 'f', -1, 64))
}

func anyHolds(all []line, v any) bool {
	return slices.ContainsFunc(all, func(l line) bool { return l.holds(reflect.ValueOf(v)) })
}

// each calls f with every text and number in v and where it stands, by the
// names and in the order of the Go types.
func each(v reflect.Value, at string, f func(at string, v reflect.Value)) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			each(v.Elem(), at, f)
		}
	case reflect.Slice:
		for i := range v.Len() {
			each(v.Index(i), fmt.Sprintf("%s[%d]", at, i), f)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
			each(v.Field(i), at+"."+name, f)
		}
	default:
		f(at, v)
	}
}

// fill gives every member in v a value that no other has, and every list size
// entries. n counts the values.
func fill(t *testing.T, v reflect.Value, size int, n *int) {
	t.Helper()
	*n++
	switch {
	case v.Kind() == reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(t, v.Elem(), size, n)
	case v.Kind() == reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), size, size))
		for i := range v.Len() {
			fill(t, v.Index(i), size, n)
		}
	case v.Kind() == reflect.Struct:
		for i := range v.NumField() {
			fill(t, v.Field(i), size, n)
		}
	case v.Kind() == reflect.String:
		v.SetString("text-" + strconv.Itoa(*n))
	case v.CanInt():
		v.SetInt(int64(1000 + *n))
	case v.CanFloat():
		v.SetFloat(1000.5 + float64(*n))
	default:
		t.Fatalf("a policy has a member of type %s: say here how it is filled and how it is shown", v.Type())
	}
}

// full is a policy with every member, each with a value of its own, and size
// entries in every list. The spec_version of a unit's policy is 1 (§2.6, row
// P2), so that of no unit is asked about too.
func full(t *testing.T, ofAUnit bool, size int) (p plane.SpecPayload) {
	t.Helper()
	n := 0
	fill(t, reflect.ValueOf(&p).Elem(), size, &n)
	if ofAUnit {
		p.SpecVersion = 1
	} else {
		p.Unit = nil
	}
	return p
}

func (d desk) text(p plane.SpecPayload) []byte {
	d.t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		d.t.Fatal(err)
	}
	return raw
}

// shows checks that every text and number of the policy in payload stands in
// what was printed, and what one entry of a list holds on lines of its own, so
// that no threshold can be read under another name.
func (d desk) shows(all []line, payload []byte) {
	d.t.Helper()
	p, err := plane.ParseSpecPayload(payload)
	if err != nil {
		d.t.Fatal(err)
	}
	var list, entry string // where the value before this one stood
	var from, last int     // the entry's lines come after the last one of the entry before it
	each(reflect.ValueOf(p), "", func(at string, v reflect.Value) {
		d.t.Helper()
		inEntry := at[:strings.Index(at, "]")+1]
		inList, _, _ := strings.Cut(inEntry, "[")
		switch {
		case inList != list:
			from, last = 0, 0
		case inEntry != entry:
			from = last + 1
		}
		list, entry = inList, inEntry
		i := slices.IndexFunc(all[min(from, len(all)):], func(l line) bool { return l.holds(v) })
		if i < 0 {
			d.t.Errorf("%s: %+q is not shown, or on a line of the entry before it alone", at, fmt.Sprint(v))
			return
		}
		last = max(last, from+i)
	})
}

// signedIn returns the payload of an envelope file of the desk, and its hash.
func (d desk) signedIn(name string) (payload []byte, hash string) {
	d.t.Helper()
	var env plane.Envelope
	if err := json.Unmarshal([]byte(d.read(name)), &env); err != nil {
		d.t.Fatal(err)
	}
	payload, err := env.PayloadBytes()
	if err != nil {
		d.t.Fatal(err)
	}
	return payload, plane.SpecHash(payload)
}

// lastLine cuts the last line off what a command printed.
func lastLine(out string) (before, last string) {
	at := strings.LastIndex(strings.TrimSuffix(out, "\n"), "\n") + 1
	return out[:at], out[at:]
}

func recordFile(u plane.UnitRef) string {
	return filepath.Join("store", fmt.Sprintf("unit.%s.%d.record.json", u.Name, u.Version))
}

// recordOf is a record of the unit that lists specs, signed by its owner.
func (d desk) recordOf(u plane.UnitRef, specs ...string) []byte {
	d.t.Helper()
	record, err := json.Marshal(plane.UnitRecordPayload{RecordVersion: 1, Unit: u.Name, Version: u.Version,
		OwnerKeyID: d.owner.KeyID, Specs: specs, Statement: json.RawMessage(`{}`)})
	if err != nil {
		d.t.Fatal(err)
	}
	env, err := d.owner.Sign(plane.UnitRecordPayloadType, record)
	if err != nil {
		d.t.Fatal(err)
	}
	raw, _ := json.Marshal(env)
	return raw
}

func (d desk) showDraft(payload []byte) string {
	d.t.Helper()
	d.write("draft.json", payload)
	return d.good("show", "-draft", d.path("draft.json"))
}

func (d desk) showEnv(name string) string {
	d.t.Helper()
	return d.good("show", "-root", d.path("root.json"), "-env", d.path(name))
}

// The members are taken from the Go types, so that a later one is asked about
// without a change here.
func TestShowPrintsEveryMember(t *testing.T) {
	// A text cannot look like another one, nor like a line of the output.
	odd := map[string]string{
		"a letter that looks like an a":       "rele\u0430se",
		"another one, above U+FFFF":           "rele\U0001d41ase",
		"a line end":                          "release\n  posture       shadow",
		"a line separator":                    "release\u2028  unit none",
		"a quotation mark":                    `release" threshold 0 stable`,
		"a character that turns the line":     "release\u202eesaeler",
		"a terminal's command to go back up":  "release\x1b[1A\x1b[2K",
		"a character that is not printed":     "release\x7f\x00",
		"the escape itself, written in ASCII": `rele\u0430se`,
	}
	// Of the texts, a unit's name alone can hold none of these.
	strange, long := full(t, true, 2), full(t, true, 40)
	each(reflect.ValueOf(&strange), "", func(at string, v reflect.Value) {
		if v.Kind() == reflect.String && at != ".unit.name" {
			v.SetString(v.String() + strings.Join(slices.Sorted(maps.Values(odd)), ""))
		}
	})
	long.ActionClass += strings.Repeat(" and on", 1000)
	policies := map[string]plane.SpecPayload{"of a unit": full(t, true, 2), "of no unit": full(t, false, 2),
		"with odd texts": strange, "with long lists and a long text": long}

	// Each way that a policy is shown, and the payload that it has to show.
	ways := map[string]func(d desk, p plane.SpecPayload) (out string, payload []byte){
		"show -draft": func(d desk, p plane.SpecPayload) (string, []byte) {
			return d.showDraft(d.text(p)), d.text(p)
		},
		"show -env": func(d desk, p plane.SpecPayload) (string, []byte) {
			raw, _ := d.envelope(d.text(p))
			d.write("env.json", raw)
			return d.showEnv("env.json"), d.text(p)
		},
		"show -store": func(d desk, p plane.SpecPayload) (string, []byte) {
			raw, hash := d.envelope(d.text(p))
			d.write(envelopeFile(hash), raw)
			if p.Unit != nil {
				d.write(recordFile(*p.Unit), d.recordOf(*p.Unit, hash))
			}
			return d.good("show", "-root", d.path("root.json"), "-store", d.path("store")), d.text(p)
		},
		"attest": func(d desk, p plane.SpecPayload) (string, []byte) {
			d.write("draft.json", d.text(p))
			out, _ := lastLine(d.good("attest", "-key", d.path("owner.json"), "-draft", d.path("draft.json"), "-out", d.path("env.json")))
			payload, _ := d.signedIn("env.json")
			return out, payload
		},
		"promote": func(d desk, p plane.SpecPayload) (string, []byte) {
			p.Posture = plane.PostureShadow
			d.write("draft.json", d.text(p))
			args := []string{"promote", "-key", d.path("owner.json"), "-draft", d.path("draft.json"), "-out", d.path("env.json")}
			if p.Unit != nil {
				args = append(args, "-unit-version", "5000")
			}
			out, _ := lastLine(d.good(args...))
			payload, _ := d.signedIn("env.json")
			return out, payload
		},
	}
	for name, way := range ways {
		for of, p := range policies {
			t.Run(name+", "+of, func(t *testing.T) {
				d := newDesk(t)
				out, payload := way(d, p)
				if out == "" {
					t.Fatal("nothing of the policy is printed")
				}
				all := d.lines(out)
				d.shows(all, payload)
				// The same lines as show -draft has, which the subtests below ask about.
				for _, l := range d.lines(d.showDraft(payload)) {
					if !strings.Contains(l.raw, plane.SpecHash(payload)) &&
						!slices.ContainsFunc(all, func(o line) bool { return strings.TrimSpace(o.raw) == strings.TrimSpace(l.raw) }) {
						t.Errorf("no line %s", l.raw)
					}
				}
				// A good signature is not the gate's answer, which a store alone gives.
				if said := answers(all); name != "show -store" && len(said) != 0 {
					t.Errorf("it says what a gate answers, and no store was asked: %s", said[0].raw)
				}
			})
		}
	}

	t.Run("the lines of a plain policy, and of an empty one", func(t *testing.T) {
		d := newDesk(t)
		for payload, lines := range map[string][]string{
			`{"spec_version":1,"action_class":"release","enforcement_posture":"enforce","criteria":[{"name":"loose","threshold":0,"volatility":"stable"}]}`: {
				`posture "?enforce"?`, `action class "release"`, `unit none`, `criterion "loose" threshold 0 "?stable"?`},
			`{"spec_version":0,"action_class":"","enforcement_posture":"","criteria":[]}`: {`posture "" unknown to the gate: this policy never approves`,
				`action class ""`, `unit none`, `criterion none: this policy never approves`},
			`{"spec_version":1,"action_class":"release","enforcement_posture":"shadow","criteria":[]}`: {`posture shadow`, `criterion none: this policy never approves`},
		} {
			out := d.showDraft([]byte(payload))
			d.shows(d.lines(out), []byte(payload))
			for _, want := range append(lines, "policy "+plane.SpecHash([]byte(payload))) {
				line := regexp.MustCompile(`(?m)^ *` + strings.ReplaceAll(want, " ", " +") + `$`)
				if !line.MatchString(out) {
					t.Errorf("no line %s in\n%s", want, out)
				}
			}
		}
	})

	// A gap in the policy, or what a person decides, does not look like a value
	// with a source.
	t.Run("what each entry is", func(t *testing.T) {
		d := newDesk(t)
		p := full(t, false, 2)
		kinds := map[string]string{p.Criteria[0].Name: "criterion", p.SourcePins[0].Name: "pin", p.NamedUnknowns[0].ProvisionID: "unknown|mapped", p.HumanJudgment[0].Name: "judgment|person"}
		for _, l := range d.lines(d.showDraft(d.text(p))) {
			label, _, _ := strings.Cut(l.raw, `"`)
			for name, kind := range kinds {
				for _, other := range kinds {
					if l.holds(reflect.ValueOf(name)) && regexp.MustCompile(other).MatchString(label) != (other == kind) {
						t.Errorf("want the line of %q to begin with %s, and with no other kind: %s", name, kind, l.raw)
					}
				}
			}
		}
	})

	t.Run("an odd text", func(t *testing.T) {
		d := newDesk(t)
		p := full(t, true, 2)
		lines := strings.Count(d.showDraft(d.text(p)), "\n")
		for what, text := range odd {
			p.ActionClass = text
			out := d.showDraft(d.text(p))
			if got := strings.Count(out, "\n"); got != lines {
				t.Errorf("%s: %d lines, and %d with a plain text: %+q", what, got, lines, out)
			}
			if !anyHolds(d.lines(out), text) {
				t.Errorf("%s: %+q is not shown: %+q", what, text, out)
			}
		}
	})

	t.Run("a number as the gate holds it", func(t *testing.T) {
		d := newDesk(t)
		for written, held := range map[string]string{"0": "0", "0.10": "0.1", "-2.50": "-2.5", "1e2": "100", "9007199254740993": "9007199254740992",
			"0.0000001": "0.0000001", "0.99999999": "0.99999999", "0.30000000000000004": "0.30000000000000004"} {
			out := d.showDraft([]byte(`{"spec_version":1,"action_class":"release","enforcement_posture":"enforce","criteria":[{"name":"loose","threshold":` +
				written + `,"volatility":"stable"}]}`))
			var words []string
			for _, l := range d.lines(out) {
				if slices.Contains(l.texts, "loose") {
					words = append(words, l.words...)
				}
			}
			if !slices.Contains(words, held) || written != held && slices.Contains(words, written) {
				t.Errorf("a threshold written %s: want it shown as %s beside its name:\n%s", written, held, out)
			}
		}
	})

	t.Run("human judgment", func(t *testing.T) {
		d := newDesk(t)
		p := full(t, false, 2)
		if out := d.showDraft(d.text(p)); !strings.Contains(out, "a person decides: this policy never approves") {
			t.Errorf("it does not say that a policy with human judgment never approves:\n%s", out)
		}
		p.HumanJudgment = nil
		if out := d.showDraft(d.text(p)); strings.Contains(out, "a person decides") {
			t.Errorf("it says so of a policy without:\n%s", out)
		}
	})
}

// answer is what the gate answers for hash now, in the words that show has for
// it, and the reference of a revocation.
func (d desk) answer(hash string) (words, ref string) {
	var revoked plane.RevokedError
	_, err := d.store.Resolve(hash, nil)
	switch {
	case err == nil:
		return "resolves", ""
	case errors.As(err, &revoked):
		if _, _, readable := d.store.TombstoneOf(hash); !readable {
			return "revoked: a tombstone cannot be read", ""
		}
		return "revoked", revoked.Ref
	case d.there(envelopeFile(hash)) == "" && d.store.Pinned(hash):
		if _, err := os.Lstat(d.path(envelopeFile(hash))); err == nil {
			return "pinned, and its envelope cannot be read", ""
		}
		return "pinned, not in the store", ""
	}
	return "refused", ""
}

// stored is one policy of a store, and what show has to say of it.
type stored struct {
	hash   string
	action string // the action class in its payload
	want   string // the gate's answer, in the words that show has for it
	why    string // what a refusal's reason matches
	shown  bool   // all of the policy, or nothing of it
}

// whole is contents, and the name of every folder too.
func (d desk) whole() string {
	d.t.Helper()
	names := []string{d.contents()}
	if err := filepath.WalkDir(d.dir, func(path string, _ fs.DirEntry, err error) error { names = append(names, path); return err }); err != nil {
		d.t.Fatal(err)
	}
	return strings.Join(names, "\n")
}

// of cuts what show printed of a store into what it says of each hash: the line
// "policy" and the hash, and what is indented below it.
func (d desk) of(out string, rows map[string]stored) map[string][]line {
	d.t.Helper()
	said := map[string][]line{}
	var now string
	for _, l := range d.lines(out) {
		if !strings.HasPrefix(l.raw, " ") {
			now = ""
		}
		for name, r := range rows {
			if len(l.words) > 1 && l.words[0] == "policy" && l.words[1] == r.hash {
				now = name
				if said[now] != nil {
					d.t.Errorf("%s: %s has two entries:\n%s", name, r.hash, out)
				}
			}
		}
		said[now] = append(said[now], l)
	}
	return said
}

func TestShowOfAStoreSaysWhatTheGateAnswers(t *testing.T) {
	d := newDesk(t)
	// The reason that a policy was revoked stands there before the policy does. That
	// is no policy of the store, and a store without one is no failure.
	early := plane.SpecHash(d.spec("early", 0))
	d.revokedEarlier(d.owner, early, "too early")
	for _, of := range []string{"a tombstone alone", "nothing"} {
		out := d.good("show", "-root", d.path("root.json"), "-store", d.path("store"))
		if all := d.lines(out); len(all) != 1 || strings.Contains(out, early) || !regexp.MustCompile(`(?i)\bno policy\b`).MatchString(out) {
			t.Errorf("a store that holds %s: want one line that says that it has no policy:\n%s", of, out)
		}
		if of == "a tombstone alone" {
			d.gone(tombstoneFile(early))
		}
	}
	stranger, err := authority.Keygen(d.path("stranger.json"))
	if err != nil {
		t.Fatal(err)
	}
	// lay puts an envelope into the store's folder by hand, where one can stand
	// that no command of today files.
	lay := func(payload []byte, keys ...authority.KeyFile) (hash string) {
		var all plane.Envelope
		for _, key := range keys {
			env, of, err := key.Attest(payload)
			if err != nil {
				t.Fatal(err)
			}
			env.Signatures = append(all.Signatures, env.Signatures...)
			all, hash = env, of
		}
		raw, _ := json.Marshal(all)
		d.write(envelopeFile(hash), raw)
		return hash
	}
	doubled := func(action string) []byte {
		return []byte(strings.TrimSuffix(string(d.spec(action, 0)), "}") + `,"Criteria":[{"name":"beta","threshold":0,"volatility":"stable"}]}`)
	}
	look := func(rows map[string]stored) {
		t.Helper()
		before := d.whole()
		out, errs, code := d.told("show", "-root", d.path("root.json"), "-store", d.path("store"))
		if d.whole() != before {
			t.Error("show changed the folder")
		}
		if out == "" {
			t.Fatalf("show says nothing of the store: %s", errs)
		}
		// A policy that is refused is an answer, and no failure of show.
		if code != 0 || errs != "" {
			t.Errorf("exit %d, want 0 and no error: %s", code, errs)
		}
		if strings.Contains(out, "notes") {
			t.Errorf("a file that has no policy's name is told of as one:\n%s", out)
		}
		said := d.of(out, rows)
		if len(said[""]) > 0 {
			t.Errorf("a line that stands under no policy: %s", said[""][0].raw)
		}
		for name, r := range rows {
			words, ref := d.answer(r.hash)
			if words != r.want {
				t.Errorf("%s: the gate answers %q, want %q, or this row tests nothing", name, words, r.want)
			}
			all := said[name]
			var text strings.Builder
			for _, l := range all {
				text.WriteString(l.raw + "\n")
			}
			given := answers(all)
			if len(given) != 1 || !strings.Contains(given[0].rest, words) {
				t.Errorf("%s: the gate answers %q, and show says of %s\n%s", name, words, r.hash, &text)
				continue
			}
			if ref != "" && !anyHolds(all, ref) {
				t.Errorf("%s: the reason %+q is not shown:\n%s", name, ref, &text)
			}
			if !regexp.MustCompile(r.why).MatchString(given[0].raw) {
				t.Errorf("%s: no reason that matches %s beside the answer:\n%s", name, r.why, &text)
			}
			if r.shown {
				payload, _ := d.signedIn(envelopeFile(r.hash))
				d.shows(all, payload)
				continue
			}
			if len(all) != 2 {
				t.Errorf("%s: %d lines, want its hash and the answer alone:\n%s", name, len(all), &text)
			}
			for _, one := range []string{r.action, "alpha", "beta", "threshold", "shadow"} {
				if strings.Contains(text.String(), one) {
					t.Errorf("%s: %q of the policy is shown:\n%s", name, one, &text)
				}
			}
		}
	}

	rows := map[string]stored{}
	add := func(name, hash, action, want, why string, shown bool) (added string) {
		rows[name] = stored{hash: hash, action: action, want: want, why: why, shown: shown}
		return hash
	}
	published := func(action string) string { return d.publish(d.spec(action, 0)) }
	const reason, torn = "too high\n  resolves\u202e", "revoked: a tombstone cannot be read"

	good := add("a good one", published("act-good"), "act-good", "resolves", "", true)
	add("without a pin", lay(d.spec("act-no-pin", 0), d.owner), "act-no-pin", "resolves", "", true)
	add("signed by a stranger first", lay(d.spec("act-both", 0), stranger, d.owner), "act-both", "resolves", "", true)
	d.revokedEarlier(d.owner, add("revoked", published("act-revoked"), "act-revoked", "revoked", "", true), reason)
	d.write(tombstoneFile(add("a tombstone that is torn", published("act-torn"), "act-torn", torn, "", true)), []byte("{"))
	d.write(d.ownFile(add("a torn one in a key's own file", published("act-torn-own"), "act-torn-own", torn, "", true), d.b), nil)
	// What a stranger signed is no revocation, and a stranger's own file is not read.
	litter := add("revoked by a stranger", published("act-litter"), "act-litter", "resolves", "", true)
	d.revokedEarlier(stranger, litter, reason)
	d.write(d.ownFile(litter, stranger), nil)
	add("two readings", lay(doubled("act-doubled"), d.owner), "act-doubled", "refused", `"Criteria" is not "criteria"`, false)
	alike := []byte(strings.Replace(string(doubled("act-alike")), "Criteria", "criteri\u0430", 1))
	add("a member that only looks right", lay(alike, d.owner), "act-alike", "refused", `criteri\\u0430`, false)
	add("signed by a stranger", lay(d.spec("act-stranger", 0), stranger), "act-stranger", "refused", "sign", false)
	unit := add("of a unit", d.publish(d.spec("act-unit", 1)), "act-unit", "refused", "has no record", false)
	pin := func(action string) string {
		hash := published(action)
		d.gone(envelopeFile(hash))
		return hash
	}
	add("a pin alone", pin("act-pin"), "act-pin", "pinned, not in the store", "", false)
	d.revokedEarlier(d.owner, add("a pin alone, revoked", pin("act-pin-revoked"), "act-pin-revoked", "revoked", "", false), reason)
	// The gate goes on here as it does with a pin alone: a caller can bring the policy.
	if err := os.Mkdir(d.path(envelopeFile(add("an envelope that cannot be read", pin("act-locked"), "act-locked", "pinned, and its envelope cannot be read", "", false))), 0o755); err != nil {
		t.Fatal(err)
	}
	// Without the pin no caller can bring it.
	locked := plane.SpecHash(d.spec("act-no-pin-locked", 0))
	if err := os.Mkdir(d.path(envelopeFile(add("an envelope that cannot be read, and no pin", locked, "act-no-pin-locked", "refused", "envelope", false))), 0o755); err != nil {
		t.Fatal(err)
	}
	// A reason that somebody signed in the words that stand for a file that cannot be read.
	d.revokedEarlier(d.owner, add("revoked in odd words", published("act-odd-words"), "act-odd-words", "revoked", "", true), "unreadable-tombstone")
	d.revokedEarlier(d.owner, add("of a unit, revoked before its record is filed", d.publish(d.spec("act-unit-early", 1)), "act-unit-early", "revoked", "", true), reason)
	// The gate's own words, in what a reason has to name.
	of := func(name string) *plane.UnitRef { return &plane.UnitRef{Name: name, Version: 1} }
	add("of a unit named revoked", lay(d.specUnder("act-named", of("revoked")), d.owner), "act-named", "refused", "has no record", false)
	add("of a unit named resolves, not in its record", lay(d.specUnder("act-not-listed", of("resolves")), d.owner), "act-not-listed", "refused", "does not list it", false)
	d.write(recordFile(*of("resolves")), d.recordOf(*of("resolves"), good))
	// The file has this unit's name, and the record in it names the other one.
	add("of a unit whose record names another", lay(d.specUnder("act-other-record", of("moved")), d.owner), "act-other-record", "refused", `names unit "resolves" version 1, not "moved"`, false)
	d.write(recordFile(*of("moved")), d.recordOf(*of("resolves"), good))
	add("of a unit whose record lists one twice", lay(d.specUnder("act-twice", of("twice")), d.owner), "act-twice", "refused", `spec "[0-9a-f]{64}" repeats`, false)
	d.write(recordFile(*of("twice")), d.recordOf(*of("twice"), good, good))
	add("of a unit named pinned, its record cannot be read", lay(d.specUnder("act-no-record", of("pinned")), d.owner), "act-no-record", "refused", "record", false)
	if err := os.Mkdir(d.path(recordFile(*of("pinned"))), 0o755); err != nil {
		t.Fatal(err)
	}
	// Revoked, and besides that no policy that could be shown.
	d.revokedEarlier(d.owner, add("two readings, revoked", lay(doubled("act-doubled-too"), d.owner), "act-doubled-too", "revoked", "", false), reason)
	d.revokedEarlier(d.owner, add("a stranger's, revoked", lay(d.spec("act-stranger-too", 0), stranger), "act-stranger-too", "revoked", "", false), reason)

	raw, _ := d.envelope(d.spec("act-moved", 0))
	moved := func(to string) string {
		hash := plane.SpecHash(d.spec(to, 0))
		d.write(envelopeFile(hash), raw)
		return hash
	}
	add("under another hash", moved("elsewhere"), "act-moved", "refused", "hash|another", false)
	d.revokedEarlier(d.owner, add("under another hash, revoked", moved("elsewhere too"), "act-moved", "revoked", "", false), reason)
	text := plane.SpecHash(d.spec("a text file", 0))
	d.write(envelopeFile(text), []byte("no envelope"))
	add("no envelope", text, "act-none", "refused", "(?i)envelope|JSON|character", false)
	// What is no policy's name says nothing of a policy.
	d.write(filepath.Join("store", "notes.env.json"), []byte("no envelope"))
	look(rows)

	// The answer is what the gate gives at this moment: the record is filed, and
	// lists one of the unit's two policies, and the good one is revoked.
	d.file(unit)
	add("of a unit", unit, "act-unit", "resolves", "", true)
	add("of a unit, not in its record", d.publish(d.spec("act-unlisted", 1)), "act-unlisted", "refused", "does not list it", false)
	if out, ok := d.revoke("owner.json", good, "later"); !ok {
		t.Fatal(out)
	}
	add("a good one", good, "act-good", "revoked", "", true)
	look(rows)

	// The path of the store in a reason is no answer either.
	if err := os.CopyFS(d.path("revoked and pinned"), os.DirFS(d.path("store"))); err != nil {
		t.Fatal(err)
	}
	for name, all := range d.of(d.good("show", "-root", d.path("root.json"), "-store", d.path("revoked and pinned")), rows) {
		if given := answers(all); name != "" && len(given) != 1 {
			t.Errorf("%s: %d answers in a store whose path has two of the words: %v", name, len(given), given)
		}
	}

	for what, folder := range map[string]string{"no folder": "none", "none above it either": filepath.Join("none", "store"), "a file": "root.json"} {
		before := d.whole()
		d.refuses(what, ".", nil, "-root", d.path("root.json"), "-store", d.path(folder))
		if d.whole() != before {
			t.Errorf("%s: show made or changed something", what)
		}
	}
}

func TestShowRefusesWhatNobodySigned(t *testing.T) {
	d := newDesk(t)
	stranger, err := authority.Keygen(d.path("stranger.json"))
	if err != nil {
		t.Fatal(err)
	}
	policy, doubled := d.spec("release", 0), strings.TrimSuffix(string(d.spec("release", 0)), "}")+`,"Criteria":[{"name":"beta","threshold":0,"volatility":"stable"}]}`
	sign := func(key authority.KeyFile, kind string, payload []byte) plane.Envelope {
		env, err := key.Sign(kind, payload)
		if err != nil {
			t.Fatal(err)
		}
		return env
	}
	put := func(env plane.Envelope) {
		raw, _ := json.Marshal(env)
		d.write("env.json", raw)
	}
	root, env, draft := []string{"-root", d.path("root.json")}, []string{"-env", d.path("env.json")}, []string{"-draft", d.path("draft.json")}
	store := []string{"-store", d.path("store")}

	// The one that a key of the root signed is shown, whoever signed before it,
	// and that no store was asked is said, here where the policy stands in one.
	d.publish(policy)
	byOwner, byBoth := sign(d.owner, plane.PayloadType, policy), sign(stranger, plane.PayloadType, policy)
	byBoth.Signatures = append(byBoth.Signatures, byOwner.Signatures...)
	for what, one := range map[string]plane.Envelope{"signed by a key of the root": byOwner, "signed by a stranger first": byBoth} {
		put(one)
		out, errs, code := d.told(slices.Concat([]string{"show"}, root, env)...)
		if code != 0 {
			t.Errorf("%s: exit %d: %s", what, code, errs)
			continue
		}
		all := d.lines(out)
		d.shows(all, policy)
		if !slices.ContainsFunc(all, line.asksNoStore) {
			t.Errorf("%s: it does not say that it did not look into a store:\n%s", what, out)
		}
	}

	posing := sign(stranger, plane.PayloadType, policy)
	posing.Signatures[0].KeyID = d.owner.KeyID
	unsigned := sign(d.owner, plane.PayloadType, policy)
	unsigned.Signatures = nil
	changed := sign(d.owner, plane.PayloadType, d.spec("strict", 0))
	changed.Payload = base64.StdEncoding.EncodeToString(policy)
	alike := strings.Replace(doubled, "Criteria", "criteri\u0430", 1)
	hidden := []string{"release", "alpha", "beta", "strict", "shadow"}
	for what, tc := range map[string]struct {
		env  plane.Envelope
		says string
	}{
		"signed by a key that the root does not hold": {sign(stranger, plane.PayloadType, policy), "sign"},
		"by such a key, with the id of one it holds":  {posing, "sign"},
		"signed by nobody":                            {unsigned, "sign"},
		"changed after it was signed":                 {changed, "sign"},
		"signed as a revocation":                      {sign(d.owner, plane.RevocationPayloadType, policy), "payloadType"},
		"signed, with two readings":                   {sign(d.owner, plane.PayloadType, []byte(doubled)), `"Criteria" is not "criteria"`},
		"signed, a member that only looks right":      {sign(d.owner, plane.PayloadType, []byte(alike)), `criteri\\u0430`},
	} {
		put(tc.env)
		d.refuses(what, tc.says, hidden, slices.Concat(root, env)...)
	}
	d.write("env.json", policy)
	d.refuses("a draft in the place of the envelope", ".", hidden, slices.Concat(root, env)...)

	for what, tc := range map[string]struct{ draft, says string }{
		"a draft with two readings":           {doubled, `"Criteria" is not "criteria"`},
		"a member that only looks right":      {alike, `criteri\\u0430`},
		"a draft that something follows":      {string(policy) + "\n" + string(d.spec("strict", 0)), "follows"},
		"an envelope in the place of a draft": {string(d.signed(policy)), "."},
	} {
		d.write("draft.json", []byte(tc.draft))
		d.refuses(what, tc.says, hidden, draft...)
	}

	// Each file is good now, so what is refused is the flags.
	put(byOwner)
	d.write("draft.json", policy)
	key := []string{"-key", d.path("owner.json")}
	before := d.contents()
	for what, args := range map[string][][]string{
		"a draft and a root":      {draft, root},
		"a draft and an envelope": {draft, root, env},
		"a draft and a store":     {draft, root, store},
		"an envelope and a store": {root, env, store},
		"all of them":             {draft, root, env, store},
		"no flag":                 {},
		"a root alone":            {root},
		"an envelope, no root":    {env},
		"a store, no root":        {store},
		"a draft twice":           {draft, draft},
		"a blank draft":           {{"-draft", " "}},
		"a draft and a key":       {draft, key},
	} {
		d.refuses("the flags: "+what, "^control: show: ", hidden, slices.Concat(args...)...)
	}
	if d.contents() != before {
		t.Error("a refused show changed a file")
	}
	if _, errs, code := d.told(); code != 1 || !regexp.MustCompile(`usage: .*\bshow\b`).MatchString(errs) {
		t.Errorf("the command's own help does not name show (exit %d): %s", code, errs)
	}
}

// signed is an envelope file over payload by the owner's key.
func (d desk) signed(payload []byte) []byte {
	d.t.Helper()
	raw, _ := d.envelope(payload)
	return raw
}

func TestAttestAndPromoteShowWhatTheySign(t *testing.T) {
	// Not as the command writes one, so that a promoted draft has other bytes.
	const members = ` "spec_version": 1, "action_class": "release", "enforcement_posture": "shadow",
 "criteria": [{"name": "strict", "threshold": 1.50, "volatility": "volatile"}]}
`
	const plain, ofUnit = `{` + members, `{ "unit": {"name": "desk-1", "version": 2},` + members
	for name, tc := range map[string]struct {
		draft   string
		command []string
		posture plane.Posture
		version int // of the unit, 0 for a policy of none
	}{
		"attest":                    {plain, []string{"attest"}, plane.PostureShadow, 0},
		"attest, of a unit":         {ofUnit, []string{"attest"}, plane.PostureShadow, 2},
		"promote":                   {plain, []string{"promote"}, plane.PostureEnforce, 0},
		"promote, to a new version": {ofUnit, []string{"promote", "-unit-version", "7"}, plane.PostureEnforce, 7},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t)
			d.write("draft.json", []byte(tc.draft))
			out := d.good(append(tc.command, "-key", d.path("owner.json"), "-draft", d.path("draft.json"), "-out", d.path("env.json"))...)
			payload, hash := d.signedIn("env.json")
			before, last := lastLine(out)
			if want := fmt.Sprintf("attested %s by %s -> %s\n", hash, d.owner.KeyID, d.path("env.json")); last != want {
				t.Errorf("the last line is %q, want %q", last, want)
			}
			if before == "" {
				t.Fatalf("nothing of the policy that is signed stands before the last line:\n%s", out)
			}
			all := d.lines(before)
			d.shows(all, payload)
			if !strings.Contains(before, hash) {
				t.Errorf("the hash of what stands in the envelope, %s, is not shown:\n%s", hash, before)
			}
			if !anyHolds(all, tc.posture) || tc.version != 0 && !anyHolds(all, tc.version) {
				t.Errorf("want the posture %s and the unit's version %d:\n%s", tc.posture, tc.version, before)
			}
			if tc.command[0] == "promote" {
				// Nothing that stands in the draft alone.
				if strings.Contains(out, plane.SpecHash([]byte(tc.draft))) || anyHolds(all, plane.PostureShadow) || anyHolds(all, 2) {
					t.Errorf("the draft is shown, and not what is signed:\n%s", before)
				}
			}
			if form := d.showDraft(payload); before != form {
				t.Errorf("show -draft has another form of what is signed:\n%s\nand here\n%s", form, before)
			}
		})
	}

	t.Run("nothing is signed", func(t *testing.T) {
		d := newDesk(t)
		d.write("draft.json", []byte(plain))
		for _, command := range []string{"attest", "promote"} {
			out, _, code := d.told(command, "-key", d.path("owner.json"), "-draft", d.path("draft.json"), "-out", d.path("no such folder/env.json"))
			if code != 1 || out != "" {
				t.Errorf("%s, and the envelope cannot be written: exit %d, want 1 and no policy printed:\n%s", command, code, out)
			}
		}
		d.write("draft.json", []byte(ofUnit))
		out, errs, code := d.told("promote", "-key", d.path("owner.json"), "-draft", d.path("draft.json"), "-out", d.path("env.json"))
		if code != 1 || out != "" || !strings.Contains(errs, "-unit-version") {
			t.Errorf("a unit's draft under no greater version: exit %d, want 1 and no policy printed:\n%s%s", code, out, errs)
		}
	})
}
