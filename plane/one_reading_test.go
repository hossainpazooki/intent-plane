package plane_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/hossainpazooki/intent-plane/plane"
)

// A specification's payload has one reading (CONTRACT.md §2.6; §5.4 claim 26).

// place is one member of a payload that filled writes: where it stands, its
// name, its value, and another value of the same type.
type place struct{ at, name, value, other string }

func written(name, value string) string { return `"` + name + `":` + value }

func asItIs(p place) (member, last string) { return written(p.name, p.value), "" }

// filled is a value of typ as JSON text in which every member of every object
// is there, in the order and by the names of the Go types. A text is one letter
// and a number one digit, by n, and a list holds two values. write gives the
// text of one member, or "" to leave it out, and a second one to put at the end
// of its object, or "". A kind of member that is not known here is written as a
// number, and the payload is then refused.
func filled(typ reflect.Type, at string, n int, write func(place) (member, last string)) string {
	switch typ.Kind() {
	case reflect.Pointer:
		return filled(typ.Elem(), at, n, write)
	case reflect.Slice:
		return "[" + filled(typ.Elem(), at+"[0]", n, write) + "," + filled(typ.Elem(), at+"[1]", n+1, write) + "]"
	case reflect.String:
		return strconv.Quote(string(rune('a' + n)))
	case reflect.Struct:
		var members, atTheEnd []string
		for i := range typ.NumField() {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			p := place{at: at + "." + name, name: name}
			p.value = filled(typ.Field(i).Type, p.at, n, write)
			p.other = filled(typ.Field(i).Type, p.at, n+2, asItIs)
			member, last := write(p)
			if member != "" {
				members = append(members, member)
			}
			if last != "" {
				atTheEnd = append(atTheEnd, last)
			}
		}
		return "{" + strings.Join(append(members, atTheEnd...), ",") + "}"
	}
	return strconv.Itoa(n + 1)
}

// escaped writes every character of name as a JSON escape.
func escaped(name string) string {
	var out strings.Builder
	for _, c := range name {
		fmt.Fprintf(&out, `\u%04x`, c)
	}
	return out.String()
}

// names says whether err holds name in quotes, as it is or in ASCII.
func names(err error, name string) bool {
	return strings.Contains(err.Error(), strconv.Quote(name)) || strings.Contains(err.Error(), strconv.QuoteToASCII(name))
}

func TestASpecPayloadHasOneReading(t *testing.T) {
	spec := reflect.TypeFor[plane.SpecPayload]()
	var places []place
	good := filled(spec, "", 0, func(p place) (string, string) {
		places = append(places, p)
		return asItIs(p)
	})
	read, err := plane.ParseSpecPayload([]byte(good))
	if err != nil {
		t.Fatalf("the payload without a fault: %v\n%s", err, good)
	}
	if again := string(payloadFor(t, read)); again != good {
		t.Fatalf("not every member is filled and read:\n%s\nis read as\n%s", good, again)
	}

	for _, p := range places {
		t.Run(p.at, func(t *testing.T) {
			parse := func(member, last string) (plane.SpecPayload, error) {
				return plane.ParseSpecPayload([]byte(filled(spec, "", 0, func(q place) (string, string) {
					if q.at == p.at {
						return member, last
					}
					return asItIs(q)
				})))
			}
			// The reason names the odd spelling and the member's own, or it says
			// that the member stands twice.
			refused := func(how, odd, member, last string) {
				t.Helper()
				_, err := parse(member, last)
				if err == nil {
					t.Errorf("%s: taken", how)
					return
				}
				says := last != "" && strings.Contains(err.Error(), "stands twice")
				if odd == "" {
					says = says && names(err, p.name)
				} else {
					says = names(err, odd) && (says || names(err, p.name))
				}
				if !says {
					t.Errorf("%s: refused, and the reason does not say it: %v", how, err)
				}
			}

			for _, odd := range []struct{ how, name string }{
				{"a capital", strings.ToUpper(p.name[:1]) + p.name[1:]},
				{"U+017F for an s", strings.Replace(p.name, "s", "\u017f", 1)},
				{"U+212A for a k", strings.Replace(p.name, "k", "\u212a", 1)},
			} {
				if odd.name == p.name {
					continue // it has no such letter
				}
				refused(odd.how, odd.name, written(odd.name, p.value), "")
				refused(odd.how+", by escapes", odd.name, written(escaped(odd.name), p.value), "")
				for _, value := range []string{p.other, "null"} {
					refused(odd.how+", beside the member, with "+value, odd.name, written(p.name, p.value), written(odd.name, value))
				}
			}
			for _, value := range []string{p.value, p.other, "null"} {
				refused("twice, then with "+value, "", written(p.name, p.value), written(p.name, value))
			}
			refused("twice, the second by escapes", "", written(p.name, p.value), written(escaped(p.name), p.other))
			refused("twice, the first by escapes", "", written(escaped(p.name), p.value), written(p.name, p.other))

			if got, err := parse(written(escaped(p.name), p.value), ""); err != nil || !reflect.DeepEqual(got, read) {
				t.Errorf("once, by escapes: %+v, %v; want it read as without them", got, err)
			}

			null := written(p.name, "null")
			if strings.HasPrefix(p.at, ".criteria[") {
				for member, says := range map[string]string{"": `no member "` + p.name + `"`, null: `"` + p.name + `" is null`} {
					if _, err := parse(member, ""); err == nil || !strings.Contains(err.Error(), says) {
						t.Errorf("with %q for the member: err = %v, want it refused and a reason that holds %s", member, err, says)
					}
				}
			}
			if strings.HasPrefix(p.value, "[") { // Go writes a list that is not there as null
				if _, err := parse(null, ""); err != nil {
					t.Errorf("a list that is null: %v", err)
				}
			}
		})
	}

	plain := string(specText("a", `}`))
	for what, payload := range map[string]string{"every member": good, "no unit": plain} {
		for _, after := range []string{plain, "\n" + plain, `{}`, `}`, ` x`, ` 1`, `null`, `,`, "\f"} {
			if _, err := plane.ParseSpecPayload([]byte(payload + after)); err == nil {
				t.Errorf("%s, then %q: taken", what, after)
			} else if !strings.Contains(err.Error(), "follows") {
				t.Errorf("%s, then %q: refused, and the reason does not say that something follows: %v", what, after, err)
			}
		}
		for _, space := range []string{" ", "\t", "\r", "\n"} {
			if _, err := plane.ParseSpecPayload([]byte(space + payload + space)); err != nil {
				t.Errorf("%s, with %q before and after it: %v", what, space, err)
			}
		}
	}

	// Of several faults the reason names the one to begin with: a name that the
	// plane does not have first, since it is no other spelling of one it has.
	part := strings.Replace(plain, `"threshold":`, `"Threshold":`, 1)
	for _, tc := range []struct{ payload, says string }{
		{strings.Replace(plain, "{", `{"Zz":1,`, 1), `unknown field "Zz"`},
		{part + "{}", `"Threshold" is not "threshold"`},
		{strings.Replace(plain, `}]`, `},{"name":"beta","threshold":null,"volatility":"stable"}]`, 1), `criteria[1]: member "threshold" is null`},
		{strings.Replace(plain, `"volatility":"stable"`, `"volatility":null`, 1) + "{}", "follows"},
	} {
		if _, err := plane.ParseSpecPayload([]byte(tc.payload)); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: err = %v, want a reason that holds %s", tc.payload, err, tc.says)
		}
	}

	// A threshold of 0 is one like another; what is refused is one that is not there.
	if p, err := plane.ParseSpecPayload([]byte(strings.Replace(plain, `"threshold":1`, `"threshold":0`, 1))); err != nil || p.Criteria[0].Threshold != 0 {
		t.Errorf("a threshold of 0: %+v, %v", p, err)
	}

	// Go reads a byte that is no UTF-8 as U+FFFD, which may stand there itself.
	for _, text := range []string{`"action_class":"a`, `"name":"alpha`} {
		for more, taken := range map[string]bool{"\xff": false, "\x80": false, "\xc0\x80": false, "\xe2\x82": false, "\xed\xa0\x80": false, "\ufffd": true} {
			_, err := plane.ParseSpecPayload([]byte(strings.Replace(plain, text, text+more, 1)))
			if (err == nil) != taken || err != nil && !strings.Contains(err.Error(), "UTF-8") {
				t.Errorf("%s, then %q: err = %v; want it taken = %v, or a reason that says UTF-8", text, more, err, taken)
			}
		}
	}
}

// filedByHand puts a signed specification and its pin into the store's folder,
// where one may stand from before the rule, and returns its hash.
func filedByHand(t *testing.T, dir string, payload []byte, key testKeyFile) string {
	t.Helper()
	hash := plane.SpecHash(payload)
	put(t, filepath.Join(dir, hash+".env.json"), bytesOf(t, signedBy(plane.PayloadType, payload, key)))
	put(t, filepath.Join(dir, hash+".pin"), []byte(`{"pin":"`+hash+`","keyid":"`+key.KeyID+`"}`))
	return hash
}

// The signature is good in every row, and the first row resolves, so that what
// refuses the others is their payload.
func TestASpecificationWithTwoReadingsNeverResolves(t *testing.T) {
	key := newKeys(t, 1)[0]
	const beta = `[{"name":"beta","threshold":0,"volatility":"stable"}]`
	for _, tc := range []struct {
		name, tail string
		says       string // in the reason that Publish gives; "" where the payload has one reading
	}{
		{"one reading", `}`, ""},
		{"criteria again, with a capital", `,"Criteria":` + beta + `}`, `"Criteria"`},
		{"criteria again, spelled the same", `,"criteria":` + beta + `}`, `"criteria" stands twice`},
		{"the posture again, with capitals", `,"Enforcement_Posture":"shadow"}`, `"Enforcement_Posture"`},
		{"a member of a member", `,"human_judgment":[{"name":"h","passage_sha256":"x","Name":"i"}]}`, `"Name"`},
		{"another policy after it", `}` + string(specText("b", `}`)), "follows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, key)
			payload := specText("a", tc.tail)
			env := signedBy(plane.PayloadType, payload, key)

			_, err := s.Publish(env)
			files, _ := os.ReadDir(dir)
			fromStore, fromWire := "resolves from store", "resolves from wire"
			if tc.says == "" {
				if err != nil {
					t.Errorf("Publish: %v", err)
				}
			} else {
				fromStore, fromWire = "unattested", "unattested"
				if err == nil || !strings.Contains(err.Error(), tc.says) || len(files) != 0 {
					t.Errorf("Publish: err = %v, and %d files; want none, and an error that holds %s", err, len(files), tc.says)
				}
			}

			hash := filedByHand(t, dir, payload, key)
			expect(t, s, "from the store", hash, nil, fromStore)
			plane.RemoveEnvFileForTest(t, s, hash)
			if !s.Pinned(hash) {
				t.Fatal("the pin must be in place, or this does not test the wire")
			}
			expect(t, s, "from the wire", hash, bytesOf(t, env), fromWire)
		})
	}

	// Of a unit: the store files no record that lists it, and one laid in by
	// hand does not carry it.
	t.Run("of a unit", func(t *testing.T) {
		dir := t.TempDir()
		s := openAt(t, dir, key)
		hash := filedByHand(t, dir, specText("a", `,"Criteria":`+beta+unitTail("desk-1", "1")), key)
		record := recordText("desk-1", 1, key.KeyID, hash)
		_, err := fileRecord(s, record, key)
		if units, _ := s.Units(); err == nil || len(units) != 0 {
			t.Errorf("PublishRecord: err = %v, and records of %v; want it refused and none", err, units)
		}
		putRecord(t, dir, "desk-1", 1, signedBy(plane.UnitRecordPayloadType, record, key))
		expect(t, s, "under a record", hash, nil, "unattested")
	})
}

// The rule is not for a revocation (§2.6). One whose payload is refused does not
// revoke, so the rule would take away revocations that stand.
func TestARevocationSpelledOtherwiseStillRevokes(t *testing.T) {
	key := newKeys(t, 1)[0]
	for name, tc := range map[string]struct{ text, want string }{
		"with capitals":           {`{"Revoke":"HASH","Ref":"why"}`, "revoked:why"},
		"one with a capital":      {`{"revoke":"HASH","Ref":"why"}`, "revoked:why"},
		"a member twice":          {`{"revoke":"HASH","revoke":"HASH","ref":"why"}`, "revoked:why"},
		"something follows it":    {`{"revoke":"HASH","ref":"why"}{}`, "revoked:why"},
		"a byte that is no UTF-8": {"{\"revoke\":\"HASH\",\"ref\":\"why\xff\"}", "revoked:why\ufffd"},
		"spelled as it ought to":  {`{"revoke":"HASH","ref":"why"}`, "revoked:why"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := openAt(t, dir, key)
			hash := publish(t, s, specText("plain", `}`), key)
			tomb := signedBy(plane.RevocationPayloadType, []byte(strings.ReplaceAll(tc.text, "HASH", hash)), key)
			for where, file := range map[string]string{"in the shared file": sharedFile(dir, hash), "in the key's own file": ownFile(dir, hash, key)} {
				put(t, file, bytesOf(t, tomb))
				expect(t, s, where, hash, nil, tc.want)
				remove(t, file)
			}
			expect(t, s, "in neither", hash, nil, "resolves from store")
			revoke(t, s, tomb)
			expect(t, s, "filed by Revoke", hash, nil, tc.want)
		})
	}
}
