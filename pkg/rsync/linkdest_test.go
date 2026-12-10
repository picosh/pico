package rsync

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/picosh/pico/pkg/rsync/rsyncopts"
)

// linkFS is a dirFS that copies a file by hard-linking it, which is what a
// storage able to share the bytes does. It stands in for an object store's
// server-side copy.
type linkFS struct{ dirFS }

func (d linkFS) CopyFile(dst string, src string, info FileInfo) error {
	full := d.full(dst)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if err := os.Link(d.full(src), full); err != nil {
		return err
	}
	// The quick check matched src's modification time, so this only makes
	// the contract plain.
	return os.Chtimes(full, info.ModTime, info.ModTime)
}

// literalData is the "Literal data" line of rsync's --stats output: the bytes
// of file content that went over the wire.
func literalData(t *testing.T, out string) int64 {
	t.Helper()
	m := regexp.MustCompile(`Literal data: ([\d,]+) bytes`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no literal data in the stats\n%s", out)
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(m[1], ",", ""), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// uploadRelease sends the local directory to a release of the remote.
func uploadRelease(e *rsyncEnv, release string, args ...string) string {
	e.t.Helper()
	return e.mustRun(append(args, "-a", "--stats", e.local+"/", "host:site/"+release)...)
}

func TestLinkDestCopiesInStorage(t *testing.T) {
	e := newRsyncEnv(t)
	e.env = []string{"RSYNC_TEST_COPY_FILE=link"}
	writeFile(t, filepath.Join(e.local, "a.txt"), randomBytes(t, 70000))
	writeFile(t, filepath.Join(e.local, "sub/b.txt"), []byte("the second file"))

	uploadRelease(e, "v1")
	out := uploadRelease(e, "v2", "--link-dest=../v1")

	if n := literalData(t, out); n != 0 {
		t.Errorf("literal data = %d bytes, want none sent\n%s", n, out)
	}
	for _, name := range []string{"a.txt", "sub/b.txt"} {
		v1, err := os.Stat(filepath.Join(e.remote, "site/v1", name))
		if err != nil {
			t.Fatal(err)
		}
		v2, err := os.Stat(filepath.Join(e.remote, "site/v2", name))
		if err != nil {
			t.Fatalf("%s was not stored in v2: %v", name, err)
		}
		if !os.SameFile(v1, v2) {
			t.Errorf("%s in v2 is a file of its own, not the one v1 holds", name)
		}
	}
}

func TestLinkDestSendsOnlyWhatChanged(t *testing.T) {
	e := newRsyncEnv(t)
	e.env = []string{"RSYNC_TEST_COPY_FILE=link"}
	data := randomBytes(t, 200000)
	writeFile(t, filepath.Join(e.local, "a.txt"), data)
	writeFile(t, filepath.Join(e.local, "kept.txt"), randomBytes(t, 70000))

	uploadRelease(e, "v1")

	// One block of the big file changes; the other file does not. The new
	// file is given a later modification time, which a write in the same
	// second would not have: the quick check reads whole seconds, as rsync's
	// does.
	changed := append([]byte(nil), data...)
	copy(changed[100000:], randomBytes(t, 1000))
	writeFile(t, filepath.Join(e.local, "a.txt"), changed)
	later := time.Now().Add(10 * time.Second)
	if err := os.Chtimes(filepath.Join(e.local, "a.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	out := uploadRelease(e, "v2", "--link-dest=../v1")

	n := literalData(t, out)
	if n == 0 || n > 70000 {
		t.Errorf("literal data = %d bytes, want a fraction of the 200000 that changed\n%s", n, out)
	}
	stored, err := os.ReadFile(filepath.Join(e.remote, "site/v2/a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(changed) {
		t.Error("v2 does not hold the new file")
	}
	old, err := os.ReadFile(filepath.Join(e.remote, "site/v1/a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(old) != string(data) {
		t.Error("v1 no longer holds the old file")
	}
	v1, err := os.Stat(filepath.Join(e.remote, "site/v1/kept.txt"))
	if err != nil {
		t.Fatal(err)
	}
	v2, err := os.Stat(filepath.Join(e.remote, "site/v2/kept.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(v1, v2) {
		t.Error("the unchanged file was not copied in storage")
	}
}

// An FS that cannot copy still gets the file, with the basis directory's copy
// as the delta basis, so almost nothing goes over the wire.
func TestLinkDestWithoutACopierStoresTheFile(t *testing.T) {
	e := newRsyncEnv(t)
	data := randomBytes(t, 200000)
	writeFile(t, filepath.Join(e.local, "a.txt"), data)

	uploadRelease(e, "v1")
	out := uploadRelease(e, "v2", "--link-dest=../v1")

	if n := literalData(t, out); n != 0 {
		t.Errorf("literal data = %d bytes, want the basis to cover the file\n%s", n, out)
	}
	stored, err := os.ReadFile(filepath.Join(e.remote, "site/v2/a.txt"))
	if err != nil {
		t.Fatalf("v2 holds no copy of its own: %v", err)
	}
	if string(stored) != string(data) {
		t.Error("v2 does not hold the file")
	}
	v1, err := os.Stat(filepath.Join(e.remote, "site/v1/a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	v2, err := os.Stat(filepath.Join(e.remote, "site/v2/a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(v1, v2) {
		t.Error("the file was shared by an FS that cannot copy")
	}
}

// One file written to a name of its own: the basis directory is relative to
// the directory that holds it, and holds the file under the destination's
// name, as rsync's own receiver does from its working directory.
func TestLinkDestForOneFile(t *testing.T) {
	e := newRsyncEnv(t)
	e.env = []string{"RSYNC_TEST_COPY_FILE=link"}
	data := randomBytes(t, 70000)
	writeFile(t, filepath.Join(e.local, "a.txt"), data)
	e.mustRun("-a", e.local+"/a.txt", "host:site/v1/a.txt")

	out := e.mustRun("-a", "--stats", "--link-dest=../v1", e.local+"/a.txt", "host:site/v2/a.txt")

	if n := literalData(t, out); n != 0 {
		t.Errorf("literal data = %d bytes, want none sent\n%s", n, out)
	}
	v1, err := os.Stat(filepath.Join(e.remote, "site/v1/a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	v2, err := os.Stat(filepath.Join(e.remote, "site/v2/a.txt"))
	if err != nil {
		t.Fatalf("the file was not stored: %v", err)
	}
	if !os.SameFile(v1, v2) {
		t.Error("the file was not copied in storage")
	}
}

// A release to link against that nobody uploaded is nothing to fail over:
// the client is told and sends the files as it would without the option.
func TestLinkDestThatIsNotThere(t *testing.T) {
	e := newRsyncEnv(t)
	e.env = []string{"RSYNC_TEST_COPY_FILE=link"}
	data := randomBytes(t, 70000)
	writeFile(t, filepath.Join(e.local, "a.txt"), data)

	out := uploadRelease(e, "v2", "--link-dest=../v1")

	if n := literalData(t, out); n != int64(len(data)) {
		t.Errorf("literal data = %d bytes, want the whole file\n%s", n, out)
	}
	if !strings.Contains(out, "--link-dest arg does not exist: /site/v1") {
		t.Errorf("the client was not told the release is not there\n%s", out)
	}
	stored, err := os.ReadFile(filepath.Join(e.remote, "site/v2/a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(data) {
		t.Error("v2 does not hold the file")
	}
}

// Storage whose paths mean something resolves a basis directory its own way,
// through the hook, and the transfer links against what that answered.
func TestLinkDestBasisDirsHook(t *testing.T) {
	tests := []struct {
		name string
		arg  string
		ok   bool
	}{
		{
			name: "a release of this site",
			arg:  "--link-dest=v1",
			ok:   true,
		},
		{
			name: "this site's own release, named in full",
			arg:  "--link-dest=site/v1",
			ok:   true,
		},
		{
			name: "another site",
			arg:  "--link-dest=other/v1",
		},
		{
			name: "climbing out",
			arg:  "--link-dest=../v1",
		},
		{
			name: "below a release",
			arg:  "--link-dest=v1/sub",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newRsyncEnv(t)
			e.env = []string{"RSYNC_TEST_BASIS_DIRS=same-site", "RSYNC_TEST_COPY_FILE=link"}
			data := randomBytes(t, 70000)
			writeFile(t, filepath.Join(e.local, "a.txt"), data)
			e.mustRun("-a", e.local+"/", "host:site/v1")

			out, err := e.run(tt.arg, "-a", "--stats", e.local+"/", "host:site/v2")
			if !tt.ok {
				if err == nil {
					t.Fatalf("%s was served\n%s", tt.arg, out)
				}
				if !strings.Contains(out, "is not a release of") {
					t.Errorf("the client was not told why\n%s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("%s was refused: %v\n%s", tt.arg, err, out)
			}
			// The hook named site/v1, so the file is already there.
			if n := literalData(t, out); n != 0 {
				t.Errorf("literal data = %d bytes, want the hook's directory linked\n%s", n, out)
			}
		})
	}
}

func TestLinkDestRefusals(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "out of the transfer root",
			args: []string{"--link-dest=../../.."},
			want: "escapes the transfer root",
		},
		{
			name: "compare-dest",
			args: []string{"--compare-dest=../v1"},
			want: "--compare-dest is not supported",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newRsyncEnv(t)
			writeFile(t, filepath.Join(e.local, "a.txt"), []byte("hello"))

			out, err := e.run(append(tt.args, "-a", e.local+"/", "host:site/v2")...)
			if err == nil {
				t.Fatalf("the transfer was served\n%s", out)
			}
			if !strings.Contains(out, tt.want) {
				t.Errorf("the client was not told %q\n%s", tt.want, out)
			}
		})
	}
}

// The three alternate destination options are one setting, so only one kind
// of them can be in force. The client refuses the mix too, before the server
// ever sees it.
func TestAltDestKindsDoNotMix(t *testing.T) {
	tests := []struct {
		name string
		args []string
		kind rsyncopts.AltDestType
		err  bool
	}{
		{
			name: "none",
			args: []string{"--server", "-logDtpre.iLsfxC", ".", "site/v2"},
			kind: rsyncopts.AltDestNone,
		},
		{
			name: "link-dest",
			args: []string{"--server", "-logDtpre.iLsfxC", "--link-dest", "../v1", ".", "site/v2"},
			kind: rsyncopts.AltDestLink,
		},
		{
			name: "copy-dest",
			args: []string{"--server", "-logDtpre.iLsfxC", "--copy-dest", "../v1", ".", "site/v2"},
			kind: rsyncopts.AltDestCopy,
		},
		{
			name: "compare-dest",
			args: []string{"--server", "-logDtpre.iLsfxC", "--compare-dest", "../v1", ".", "site/v2"},
			kind: rsyncopts.AltDestCompare,
		},
		{
			name: "the same kind twice",
			args: []string{"--server", "-logDtpre.iLsfxC", "--link-dest", "../v1", "--link-dest", "../v2", ".", "site/v2"},
			kind: rsyncopts.AltDestLink,
		},
		{
			name: "two kinds",
			args: []string{"--server", "-logDtpre.iLsfxC", "--link-dest", "../v1", "--copy-dest", "../v2", ".", "site/v2"},
			err:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pc, err := rsyncopts.ParseArguments(tt.args)
			if tt.err {
				if err == nil {
					t.Fatal("the mix was accepted")
				}
				if !strings.Contains(err.Error(), "cannot mix") {
					t.Errorf("error = %v, want it to say the kinds cannot mix", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := pc.Options.AltDestType(); got != tt.kind {
				t.Errorf("AltDestType() = %d, want %d", got, tt.kind)
			}
		})
	}
}

func TestBasisDirsAsRsync(t *testing.T) {
	tests := []struct {
		name string
		dirs []string
		dest string
		want []string
		err  bool
	}{
		{
			name: "a sibling of the destination",
			dirs: []string{"../v1"},
			dest: "site/v2",
			want: []string{"site/v1"},
		},
		{
			name: "under the destination",
			dirs: []string{"old"},
			dest: "site/v2",
			want: []string{"site/v2/old"},
		},
		{
			name: "absolute, from the root of the storage",
			dirs: []string{"/other/v1"},
			dest: "site/v2",
			want: []string{"other/v1"},
		},
		{
			name: "several, in order",
			dirs: []string{"../v2", "../v1"},
			dest: "site/v3",
			want: []string{"site/v2", "site/v1"},
		},
		{
			name: "a trailing slash",
			dirs: []string{"../v1/"},
			dest: "site/v2",
			want: []string{"site/v1"},
		},
		{
			name: "the root of the storage",
			dirs: []string{"../.."},
			dest: "site/v2",
			want: []string{""},
		},
		{
			name: "past the root",
			dirs: []string{"../../.."},
			dest: "site/v2",
			err:  true,
		},
		{
			name: "absolute and past the root",
			dirs: []string{"/../elsewhere"},
			dest: "site/v2",
			err:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := basisDirsAsRsync("--link-dest", tt.dirs, tt.dest)
			if tt.err {
				if err == nil {
					t.Fatalf("resolveBasisDirs(%q, %q) = %q, want an error", tt.dirs, tt.dest, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, ":") != strings.Join(tt.want, ":") {
				t.Errorf("resolveBasisDirs(%q, %q) = %q, want %q", tt.dirs, tt.dest, got, tt.want)
			}
		})
	}
}
