package rsync

import (
	"errors"
	"io"
	"time"
)

// ErrFileIgnored lets Put skip a file without failing the transfer or
// acknowledging it for --remove-source-files.
var ErrFileIgnored = errors.New("file ignored")

// FileInfo describes an entry in an FS.
type FileInfo struct {
	// Name is slash-separated and relative to the directory being listed.
	Name    string
	Size    int64
	ModTime time.Time
	IsDir   bool
}

// File is a file opened for reading.
type File interface {
	io.ReaderAt
	io.Closer
}

// FS is the storage the server reads from and writes to. Paths are
// slash-separated, relative to the root of the storage, and never start
// with a slash. The root itself is "".
type FS interface {
	// Stat returns the entry at name, or an error wrapping fs.ErrNotExist.
	Stat(name string) (FileInfo, error)
	// ReadDir returns the entries below dir with names relative to dir,
	// descending into subdirectories when recursive is set.
	ReadDir(dir string, recursive bool) ([]FileInfo, error)
	// Open opens a regular file for reading.
	Open(name string) (File, FileInfo, error)
	// Put stores a regular file with the data read from r. If the transfer
	// fails, r returns an error instead of io.EOF and Put must not keep
	// what it read. The returned message, if any, is shown to the user.
	// Return an error wrapping ErrFileIgnored for an intentional skip.
	Put(name string, info FileInfo, r io.Reader) (string, error)
	// Remove deletes a file or an empty directory.
	Remove(name string, isDir bool) error
}

// FileCopier is an FS that can copy a file from one path to another itself,
// without the data going over the wire or through the server. It is what
// makes --link-dest and --copy-dest worth having on storage that has no
// hard links: a file an earlier transfer already stored is copied inside the
// storage instead of being sent again. Storage that can share the bytes --
// an object store that deduplicates, a filesystem with reflinks -- pays
// almost nothing for it.
//
// info describes the file as the sender has it, so dst must end up with that
// modification time, which is not necessarily src's. An FS that does not
// implement this is not asked twice: the transfer falls back to sending the
// file, with src as the basis for its delta, which is correct but not free.
type FileCopier interface {
	CopyFile(dst string, src string, info FileInfo) error
}

// FileChecksummer is an FS that already knows a file's --checksum digest, so
// that the server need not read the file to compute it. It is optional: an FS
// that does not implement it, or that holds no digest for the file, is read
// as before. Storage that keeps the digest beside the file -- an object
// store's user metadata, say -- turns a whole-file read per file in the list
// into whatever its Stat already costs.
//
// kind is rsync's name for the digest the session negotiated: "xxh64", "md5"
// or "md4". The --checksum digest is taken over the file's bytes alone,
// unseeded, so one computed in an earlier session is still true in this one.
// sum is the raw digest, as many bytes as that kind has, little-endian for
// xxh64 as rsync sends it; a sum of the wrong length fails the transfer
// rather than being quietly compared. ok false means the FS has no digest to
// offer, which is not an error.
type FileChecksummer interface {
	FileChecksum(name string, kind string) (sum []byte, ok bool, err error)
}

// SessionAware is an FS that is told how this transfer compares files, once
// the handshake has settled it and before anything is read or written. It is
// optional, and an FS that does not implement it is simply not told.
//
// What it is for: a quick check that compares digests never looks at
// FileInfo.ModTime, so an FS whose ModTime costs a request of its own -- an
// object store that keeps it in user metadata, where a listing answers the
// key, the size and the ETag but no metadata of the caller's -- can leave it
// out for such a transfer and answer Stat from cheaper ground. An FS
// that does so must still answer ModTime for every transfer that compares it,
// which is any of them where neither AlwaysChecksum nor SizeOnly is set, and
// any with UpdateOnly whatever else it says.
type SessionAware interface {
	Session(info SessionInfo)
}

// SessionInfo is what the handshake settled about a transfer, as far as an FS
// has any use for it.
type SessionInfo struct {
	// Sender is set when the server sends the files and the client receives
	// them. A sending server puts ModTime in the file list for every file it
	// offers, so it is needed whatever the comparison does with it.
	Sender bool
	// AlwaysChecksum is --checksum: a file is unchanged when its size and
	// its whole-file digest match, and ModTime is not compared.
	AlwaysChecksum bool
	// SizeOnly is --size-only: size alone decides, and ModTime is not
	// compared either.
	SizeOnly bool
	// UpdateOnly is --update, which compares ModTime to leave a newer file
	// alone, whatever AlwaysChecksum or SizeOnly say.
	UpdateOnly bool
	// ChecksumKind is rsync's name for the digest this session negotiated,
	// the same name FileChecksummer is asked with: "xxh64", "md5", "md4", or
	// "" where none was settled.
	ChecksumKind string
}

// mapFile gives windowed access to a file being sent, like rsync's
// map_ptr. Returned slices are valid until the next call. After a read error
// it returns zeroes and records the error, which the caller checks once the
// file is done.
type mapFile struct {
	r       io.ReaderAt
	size    int64
	window  []byte
	start   int64
	defSize int64
	err     error
}

func newMapFile(r io.ReaderAt, size int64, readSize int64, blength int32) *mapFile {
	if blength > 0 && readSize%int64(blength) != 0 {
		readSize += int64(blength) - readSize%int64(blength)
	}
	return &mapFile{r: r, size: size, defSize: alignUp(readSize)}
}

func alignUp(n int64) int64 { return (n + 1023) &^ 1023 }

func (m *mapFile) ptr(offset int64, n int) []byte {
	if n == 0 {
		return nil
	}
	if m.err != nil {
		return make([]byte, n)
	}
	end := offset + int64(n)
	if offset >= m.start && end <= m.start+int64(len(m.window)) {
		return m.window[offset-m.start : end-m.start]
	}
	start := offset &^ 1023
	size := max(m.defSize, alignUp(end-start))
	if start+size > m.size {
		size = m.size - start
	}
	buf := make([]byte, size)
	// Reuse the overlap with the current window.
	read := buf
	readAt := start
	if start >= m.start && start < m.start+int64(len(m.window)) {
		k := copy(buf, m.window[start-m.start:])
		read = buf[k:]
		readAt = start + int64(k)
	}
	if len(read) > 0 {
		if err := readFullAt(m.r, read, readAt); err != nil {
			m.err = err
			return make([]byte, n)
		}
	}
	m.window = buf
	m.start = start
	return m.window[offset-m.start : end-m.start]
}
