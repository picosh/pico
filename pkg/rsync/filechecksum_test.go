package rsync

import (
	"bytes"
	"crypto/md5"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
)

// sumFS is a dirFS that keeps its files' --checksum digests, as an object
// store's user metadata would.
type sumFS struct {
	dirFS
	sums   map[string][]byte
	kinds  []string
	opened int
}

func (f *sumFS) FileChecksum(name string, kind string) ([]byte, bool, error) {
	f.kinds = append(f.kinds, kind)
	sum, ok := f.sums[name]
	return sum, ok, nil
}

func (f *sumFS) Open(name string) (File, FileInfo, error) {
	f.opened++
	return f.dirFS.Open(name)
}

func newSumFS(t *testing.T, data []byte) *sumFS {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.txt"), data)
	return &sumFS{
		dirFS: dirFS{root: root},
		sums:  map[string][]byte{},
	}
}

func testSession(fsys FS, file csumType) *session {
	s := &session{
		fs:     fsys,
		logger: slog.New(slog.DiscardHandler),
	}
	s.cs.file = file
	return s
}

func TestFileChecksumTakesWhatTheFSKeeps(t *testing.T) {
	data := []byte("the file's bytes")
	want := md5.Sum(data)
	fsys := newSumFS(t, data)
	fsys.sums["a.txt"] = want[:]

	got, err := testSession(fsys, csumMD5).fileChecksum("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want[:]) {
		t.Errorf("checksum = %x, want %x", got, want)
	}
	if fsys.opened != 0 {
		t.Errorf("the file was opened %d times, want none", fsys.opened)
	}
	if len(fsys.kinds) != 1 || fsys.kinds[0] != "md5" {
		t.Errorf("the FS was asked for %v, want one md5", fsys.kinds)
	}
}

func TestFileChecksumReadsWhatTheFSDoesNotKeep(t *testing.T) {
	data := []byte("the file's bytes")
	want := md5.Sum(data)
	fsys := newSumFS(t, data)

	got, err := testSession(fsys, csumMD5).fileChecksum("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want[:]) {
		t.Errorf("checksum = %x, want %x", got, want)
	}
	if fsys.opened != 1 {
		t.Errorf("the file was opened %d times, want one", fsys.opened)
	}
}

func TestFileChecksumRefusesASumOfTheWrongLength(t *testing.T) {
	fsys := newSumFS(t, []byte("the file's bytes"))
	fsys.sums["a.txt"] = []byte{1, 2, 3}

	if _, err := testSession(fsys, csumMD5).fileChecksum("a.txt"); err == nil {
		t.Error("a 3-byte md5 was accepted")
	}
}

func TestFileChecksumReadsAnFSThatKeepsNone(t *testing.T) {
	root := t.TempDir()
	data := []byte("the file's bytes")
	writeFile(t, filepath.Join(root, "a.txt"), data)
	want := md5.Sum(data)

	got, err := testSession(dirFS{root: root}, csumMD5).fileChecksum("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want[:]) {
		t.Errorf("checksum = %x, want %x", got, want)
	}
}

func TestChecksumKindNames(t *testing.T) {
	tests := []struct {
		typ  csumType
		want string
	}{
		{csumXXH64, "xxh64"},
		{csumMD5, "md5"},
		{csumMD4, "md4"},
		{csumMD4Old, "md4"},
		{csumNone, ""},
	}
	for _, tt := range tests {
		if got := tt.typ.name(); got != tt.want {
			t.Errorf("csumType(%d).name() = %q, want %q", tt.typ, got, tt.want)
		}
	}
	// A kind with no name is never asked of the FS.
	fsys := newSumFS(t, []byte("x"))
	fsys.sums["a.txt"] = []byte{0}
	if _, _, err := testSession(fsys, csumNone).storedChecksum("a.txt"); err != nil {
		t.Fatal(err)
	}
	if len(fsys.kinds) != 0 {
		t.Errorf("the FS was asked for %v, want nothing", fsys.kinds)
	}
}

// countingFS serves a file from memory and counts the reads, as an FS over
// an object store would spend a request on each.
type countingFS struct {
	dirFS
	data  []byte
	reads int
}

type countingFile struct {
	fs *countingFS
}

func (f countingFile) ReadAt(p []byte, off int64) (int, error) {
	f.fs.reads++
	if off >= int64(len(f.fs.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.fs.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (countingFile) Close() error { return nil }

func (f *countingFS) Open(string) (File, FileInfo, error) {
	return countingFile{fs: f}, FileInfo{
		Name: "a.txt",
		Size: int64(len(f.data)),
	}, nil
}

func TestFileChecksumReadsInWindowsAndNotInBuffers(t *testing.T) {
	// Five windows and a bit, so the tail is read too.
	data := bytes.Repeat([]byte("abcdefgh"), (5*checksumWindow+1024)/8)
	want := md5.Sum(data)
	fsys := &countingFS{data: data}

	got, err := testSession(fsys, csumMD5).fileChecksum("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want[:]) {
		t.Errorf("checksum = %x, want %x", got, want[:])
	}
	// One read a window, where io.Copy's 32 KiB buffer would have taken one
	// every 32 KiB: 160 of them for a window this size.
	wantReads := (len(data) + checksumWindow - 1) / checksumWindow
	if fsys.reads != wantReads {
		t.Errorf("%d reads of %d bytes, want %d", fsys.reads, len(data), wantReads)
	}
}

func TestFileChecksumOfAnEmptyFileReadsNothing(t *testing.T) {
	fsys := &countingFS{}
	want := md5.Sum(nil)

	got, err := testSession(fsys, csumMD5).fileChecksum("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want[:]) {
		t.Errorf("checksum = %x, want %x", got, want[:])
	}
	if fsys.reads != 0 {
		t.Errorf("%d reads of an empty file, want none", fsys.reads)
	}
}
