package rsync

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A server whose storage depends on the path opens it through OpenFS, which
// is called with the paths the client named, and only then.
func TestServeOpenFS(t *testing.T) {
	e := newRsyncEnv(t)
	e.env = []string{"RSYNC_TEST_OPEN_FS=by-site"}
	writeFile(t, filepath.Join(e.local, "a.txt"), []byte("hello"))

	e.mustRun("-a", e.local+"/", "host:acme/v1")

	stored, err := os.ReadFile(filepath.Join(e.remote, "sites/acme/acme/v1/a.txt"))
	if err != nil {
		t.Fatalf("the file was not stored in the storage OpenFS opened: %v", err)
	}
	if string(stored) != "hello" {
		t.Errorf("stored %q, want %q", stored, "hello")
	}
}

// What OpenFS refuses is refused with its own words, and nothing is written.
func TestServeOpenFSRefusal(t *testing.T) {
	e := newRsyncEnv(t)
	e.env = []string{"RSYNC_TEST_OPEN_FS=by-site"}
	writeFile(t, filepath.Join(e.local, "a.txt"), []byte("hello"))

	out, err := e.run("-a", e.local+"/", "host:denied/v1")
	if err == nil {
		t.Fatalf("the transfer was served\n%s", out)
	}
	if !strings.Contains(out, `the site "denied" is not served here`) {
		t.Errorf("the client was not told why\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(e.remote, "sites")); err == nil {
		t.Error("the refused transfer opened storage")
	}
}

// With a protected-args client the paths arrive over the protocol, after the
// command line, which is the case OpenFS exists for.
func TestServeOpenFSWithProtectedArgs(t *testing.T) {
	e := newRsyncEnv(t)
	e.env = []string{"RSYNC_TEST_OPEN_FS=by-site"}
	writeFile(t, filepath.Join(e.local, "a.txt"), []byte("hello"))

	e.mustRun("-a", "--protect-args", e.local+"/", "host:acme/v1")

	if _, err := os.Stat(filepath.Join(e.remote, "sites/acme/acme/v1/a.txt")); err != nil {
		t.Fatalf("the file was not stored: %v", err)
	}
}
