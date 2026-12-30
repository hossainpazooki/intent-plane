package plane

import (
	"errors"
	"os"
	"testing"
)

// RemoveEnvFileForTest deletes the stored envelope body for hash, leaving the
// pin — a test hook for exercising the hybrid wire path.
func RemoveEnvFileForTest(t *testing.T, s *Store, hash string) {
	t.Helper()
	if err := os.Remove(s.path(hash, ".env.json")); err != nil {
		t.Fatal(err)
	}
}

// WithoutHardLinksForTest makes the store meet a file system that has none.
func WithoutHardLinksForTest(t *testing.T) {
	LinkForTest(t, func(string, string) error { return errors.New("operation not supported") })
}

// LinkForTest puts f in the place of the call that makes a hard link.
func LinkForTest(t *testing.T, f func(from, to string) error) {
	t.Helper()
	was := link
	link = f
	t.Cleanup(func() { link = was })
}
