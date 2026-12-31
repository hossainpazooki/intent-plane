package plane_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What control show goes through is what the gate would find (CONTRACT.md §2.6;
// §5.4 claim 29). Where the file system takes a name in other letters for the
// store's own, Resolve opens that file, and Hashes lists it.
func TestHashesListsWhatTheStoreFinds(t *testing.T) {
	key, dir := newKeys(t, 1)[0], t.TempDir()
	s := openAt(t, dir, key)
	name := func(hash, suffix string) string { return filepath.Join(dir, hash+suffix) }
	const env, pin = ".env.json", ".pin"
	move := func(hash, suffix, to string) {
		t.Helper()
		if err := os.Rename(name(hash, suffix), filepath.Join(dir, to)); err != nil {
			t.Fatal(err)
		}
	}
	var all []string
	for what, change := range map[string]func(hash string){
		"as it is":                        func(string) {},
		"the envelope alone":              func(hash string) { remove(t, name(hash, pin)) },
		"the pin alone":                   func(hash string) { remove(t, name(hash, env)) },
		"neither":                         func(hash string) { remove(t, name(hash, env)); remove(t, name(hash, pin)) },
		"the envelope in capitals, alone": func(hash string) { remove(t, name(hash, pin)); move(hash, env, strings.ToUpper(hash+env)) },
		"the pin in capitals, alone":      func(hash string) { remove(t, name(hash, env)); move(hash, pin, strings.ToUpper(hash+pin)) },
		"both in capitals": func(hash string) {
			move(hash, env, strings.ToUpper(hash)+env)
			move(hash, pin, strings.ToUpper(hash)+pin)
		},
		"the envelope in capitals beside its pin": func(hash string) { move(hash, env, strings.ToUpper(hash+env)) },
		"the envelope's ending in capitals":       func(hash string) { move(hash, env, hash+strings.ToUpper(env)) },
	} {
		hash := publish(t, s, specText(what, `}`), key)
		change(hash)
		all = append(all, hash)
	}
	revoke(t, s, revocation(t, all[0], "why", key)) // a tombstone's name is none of these
	put(t, filepath.Join(dir, "notes"+env), []byte("no envelope"))
	put(t, name(strings.Repeat("ab", 32), env+".bak"), []byte("a copy that an editor left"))

	var want []string
	for _, hash := range all {
		_, err := os.Lstat(name(hash, env))
		if err == nil || s.Pinned(hash) {
			want = append(want, hash)
		}
	}
	slices.Sort(want)
	if got, err := s.Hashes(); err != nil || !slices.Equal(got, want) {
		t.Errorf("Hashes = %q, %v\nwant %q", got, err, want)
	}
}
