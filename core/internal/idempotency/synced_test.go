package idempotency

// What a start answers from is on the disk first (CONTRACT.md §7.2; §5.4 claim 28).
// The test stands between the store and the system's sync.

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// aSync is one sync: of what, and what it found there at that moment.
type aSync struct {
	name    string // the file's base name; "" for the store's folder
	text    []byte
	listing []string // the names in the folder
}

// watchSyncs records each sync until the test ends. fails says which ones answer
// with an error in place of the system's own answer.
func watchSyncs(t *testing.T, fails func(aSync) bool) *[]aSync {
	t.Helper()
	var seen []aSync
	was := syncFile
	t.Cleanup(func() { syncFile = was })
	syncFile = func(f *os.File) error {
		info, err := f.Stat()
		if err != nil {
			t.Error(err)
			return err
		}
		s, folder := aSync{name: filepath.Base(f.Name())}, filepath.Dir(f.Name())
		if info.IsDir() {
			s.name, folder = "", f.Name()
		} else if s.text, err = os.ReadFile(f.Name()); err != nil {
			t.Error(err)
		}
		entries, err := os.ReadDir(folder)
		if err != nil {
			t.Error(err)
		}
		for _, e := range entries {
			s.listing = append(s.listing, e.Name())
		}
		seen = append(seen, s)
		if fails != nil && fails(s) {
			return errors.New("the test lets this sync fail")
		}
		return was(f)
	}
	return &seen
}

const listName = "idempotency.jsonl"

func TestWhatAStartSyncs(t *testing.T) {
	keys := []string{"rel-1", oddKey, "rel-3"}
	list, feed := listOf(t, keys...), feedOf(t, keys...)
	first := list[:bytes.IndexByte(list, '\n')+1]
	dir := t.TempDir()

	for name, tc := range map[string]struct{ list, feed []byte }{
		"a first start":                    {nil, nil},
		"a clean pair of files":            {list, feed},
		"keys come back":                   {first, feed},
		"keys come back behind a piece":    {append(bytes.Clone(first), `{"key":"ha`...), feed},
		"keys come back, and it stops":     {append(bytes.Clone(first), "\x00\n"...), feed},
		"it stops, and nothing comes back": {append(bytes.Clone(list), "\x00\n"...), feed},
	} {
		t.Run(name, func(t *testing.T) {
			lay(t, dir, tc.list, tc.feed)
			seen := watchSyncs(t, nil)
			if s, err := OpenStore(dir); err == nil {
				s.Close()
			}
			// The last sync of the list has found all that stands in it now, and one of
			// the folder has found the list there.
			after, atList, atFolder := readStoreFile(t, dir), -1, -1
			for n, s := range *seen {
				if s.name == listName {
					atList = n
				}
				if s.name == "" && slices.Contains(s.listing, listName) {
					atFolder = n
				}
			}
			if stops := bytes.Equal(after, tc.list) && bytes.IndexByte(after, 0) >= 0; stops {
				return // it wrote nothing and answers nothing
			}
			if atList < 0 || !bytes.Equal((*seen)[atList].text, after) {
				t.Errorf("no sync of the list found its last bytes; the syncs: %s", described(*seen))
			}
			if atFolder < 0 {
				t.Errorf("no sync of the folder found the list in it; the syncs: %s", described(*seen))
			}
		})
	}

	// The whole file is on the disk before it has the name, and the name after that.
	t.Run("the list is missing beside a feed", func(t *testing.T) {
		lay(t, dir, nil, feed)
		seen := watchSyncs(t, nil)
		doesNotStart(t, dir, keys)
		after, before, behind := readStoreFile(t, dir), false, false
		for _, s := range *seen {
			there := slices.Contains(s.listing, listName)
			before = before || s.name != "" && !there && bytes.Equal(s.text, after)
			behind = behind || s.name == "" && there && before
		}
		if !before || !behind {
			t.Errorf("synced whole before it has its name: %v; the folder after that: %v; the syncs: %s", before, behind, described(*seen))
		}
	})

	// A sync that fails stops the start, and leaves nothing that a later start could
	// take for whole.
	for name, before := range map[string][]byte{"a sync fails, and keys come back": first, "a sync fails beside a clean pair": list, "a sync fails, and the list is missing": nil} {
		t.Run(name, func(t *testing.T) {
			lay(t, dir, before, feed)
			t.Run("then", func(t *testing.T) {
				watchSyncs(t, func(s aSync) bool { return s.name != "" })
				if s, err := OpenStore(dir); err == nil {
					s.Close()
					t.Fatal("the store opens though nothing was synced")
				}
				if _, err := os.Stat(storeFile(dir)); before == nil && err == nil {
					t.Error("the list has its name though it was not synced")
				}
			})
			if before == nil {
				doesNotStart(t, dir, keys)
			} else {
				startsWith(t, dir, keys...)
			}
		})
	}
}

// The same of the folder, where the error is not that the system syncs none.
func TestAFolderThatIsNotSyncedStopsTheStart(t *testing.T) {
	keys := []string{"rel-1", "rel-2"}
	list, feed := listOf(t, keys...), feedOf(t, keys...)
	dir := t.TempDir()
	for name, before := range map[string][]byte{"a clean pair": list, "the list is missing": nil} {
		t.Run(name, func(t *testing.T) {
			lay(t, dir, before, feed)
			watchSyncs(t, func(s aSync) bool { return s.name == "" })
			s, err := OpenStore(dir)
			if err == nil {
				s.Close()
				t.Fatal("the store opens though its folder was not synced")
			}
			if theSteps.MatchString(err.Error()) {
				t.Errorf("a failed sync is told as a damaged line: %v", err)
			}
		})
	}
	lay(t, dir, nil, nil)
	watchSyncs(t, func(s aSync) bool { return s.name == "" })
	if s, err := OpenStore(dir); err == nil {
		s.Close()
		t.Error("the first start goes on though its folder was not synced")
	}
}

// Where the system says that it syncs no folder, the gate starts all the same.
func TestAFolderThatNothingSyncsStopsNothing(t *testing.T) {
	was := syncFile
	t.Cleanup(func() { syncFile = was })
	dir := t.TempDir()
	for _, says := range []error{syscall.EINVAL, errors.ErrUnsupported, fs.ErrPermission} {
		syncFile = func(f *os.File) error {
			if info, err := f.Stat(); err == nil && info.IsDir() {
				return &fs.PathError{Op: "sync", Path: f.Name(), Err: says}
			}
			return was(f)
		}
		lay(t, dir, listOf(t, "rel-1"), feedOf(t, "rel-1"))
		startsWith(t, dir, "rel-1")
	}
}

func described(seen []aSync) (out []string) {
	for _, s := range seen {
		what := s.name
		if what == "" {
			what = "the folder"
		}
		out = append(out, what+" ("+string(s.text[:min(60, len(s.text))])+")")
	}
	return out
}
