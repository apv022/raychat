package e2e

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
)

// Files (attachments and voice messages) are encrypted apart from the envelope, because they are
// too big for a feed entry: a fresh random 32-byte file key encrypts the file in chunks with
// AES-256-GCM, the ciphertext goes into a Sol blob, and the key travels inside the sealed op
// (design/DESIGN.md "Attachments"). Chunking lets a player or a download read any byte range
// without fetching or decrypting the whole file.
//
// The construction is the STREAM construction (Hoang, Reyhanitabar, Rogaway, Vizár 2015, as used
// by age): each chunk's nonce is its index, with a flag on the last chunk, so chunks cannot be
// reordered, dropped, repeated or cut off at a chunk boundary without the open failing. The key
// is used for one file only, so the counter nonces never repeat under one key.

// FileChunk is the plaintext size of every chunk but the last.
const FileChunk = 64 << 10

// FileKeySize is the size of a file key.
const FileKeySize = 32

const fileOverhead = 16 // the GCM tag of each chunk

var fileAAD = []byte("raychat v1 file")

// ErrFile means a file's ciphertext is the wrong size or does not authenticate.
var ErrFile = errors.New("e2e: file does not open")

// NewFileKey returns a fresh random file key.
func NewFileKey() []byte {
	k := make([]byte, FileKeySize)
	_, _ = rand.Read(k)
	return k
}

// FileChunks is the number of chunks of a file of size bytes (an empty file is one empty chunk).
func FileChunks(size int64) int64 {
	if size <= 0 {
		return 1
	}
	return (size + FileChunk - 1) / FileChunk
}

// FileCipherSize is the ciphertext size of a file of size plaintext bytes.
func FileCipherSize(size int64) int64 { return size + FileChunks(size)*fileOverhead }

func chunkNonce(i int64, last bool) []byte {
	n := make([]byte, 12)
	binary.BigEndian.PutUint64(n[3:11], uint64(i))
	if last {
		n[11] = 1
	}
	return n
}

func fileGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != FileKeySize {
		return nil, ErrFile
	}
	return newGCM(key)
}

// SealFile encrypts everything read from r to w under key and returns the plaintext size. It
// reads one chunk ahead so it knows which chunk is the last.
func SealFile(w io.Writer, r io.Reader, key []byte) (int64, error) {
	gcm, err := fileGCM(key)
	if err != nil {
		return 0, err
	}
	cur := make([]byte, FileChunk)
	next := make([]byte, FileChunk)
	n, err := io.ReadFull(r, cur)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return 0, err
	}
	var total int64
	out := make([]byte, 0, FileChunk+fileOverhead)
	for i := int64(0); ; i++ {
		m := 0
		if n == FileChunk {
			m, err = io.ReadFull(r, next)
			if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
				return total, err
			}
		}
		last := m == 0
		out = gcm.Seal(out[:0], chunkNonce(i, last), cur[:n], fileAAD)
		if _, err := w.Write(out); err != nil {
			return total, err
		}
		total += int64(n)
		if last {
			return total, nil
		}
		cur, next, n = next, cur, m
	}
}

// FileReader reads a decrypted file of a known plaintext size from its ciphertext, fetching
// ciphertext ranges on demand, so it can seek (http.ServeContent serves Range requests from it).
// Every byte it returns has been authenticated; a chunk that does not open is ErrFile.
type FileReader struct {
	gcm   cipher.AEAD
	size  int64
	fetch func(off int64) (io.ReadCloser, error)

	pos   int64         // plaintext position of the next Read
	src   io.ReadCloser // open ciphertext stream, positioned at chunk srcAt
	srcAt int64
	buf   []byte // decrypted chunk bufAt, or nil
	bufAt int64
	ct    []byte
}

// NewFileReader returns a reader for a file of size plaintext bytes. fetch opens the ciphertext
// from byte offset off to its end.
func NewFileReader(key []byte, size int64, fetch func(off int64) (io.ReadCloser, error)) (*FileReader, error) {
	gcm, err := fileGCM(key)
	if err != nil {
		return nil, err
	}
	if size < 0 {
		return nil, ErrFile
	}
	return &FileReader{gcm: gcm, size: size, fetch: fetch, bufAt: -1, srcAt: -1, ct: make([]byte, FileChunk+fileOverhead)}, nil
}

// Size is the plaintext size.
func (f *FileReader) Size() int64 { return f.size }

// chunk decrypts chunk i into f.buf.
func (f *FileReader) chunk(i int64) error {
	if f.bufAt == i && f.buf != nil {
		return nil
	}
	chunks := FileChunks(f.size)
	if i < 0 || i >= chunks {
		return io.EOF
	}
	if f.src == nil || f.srcAt != i {
		if f.src != nil {
			f.src.Close()
			f.src = nil
		}
		src, err := f.fetch(i * (FileChunk + fileOverhead))
		if err != nil {
			return err
		}
		f.src, f.srcAt = src, i
	}
	last := i == chunks-1
	want := FileChunk
	if last {
		want = int(f.size - i*FileChunk)
	}
	ct := f.ct[:want+fileOverhead]
	if _, err := io.ReadFull(f.src, ct); err != nil {
		f.src.Close()
		f.src = nil
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return ErrFile // shorter than the size the sender stated
		}
		return err
	}
	f.srcAt++
	pt, err := f.gcm.Open(f.buf[:0], chunkNonce(i, last), ct, fileAAD)
	if err != nil {
		f.buf, f.bufAt = nil, -1
		return ErrFile
	}
	f.buf, f.bufAt = pt, i
	return nil
}

// Read reads decrypted bytes from the current position.
func (f *FileReader) Read(p []byte) (int, error) {
	if f.pos >= f.size {
		return 0, io.EOF
	}
	i := f.pos / FileChunk
	if err := f.chunk(i); err != nil {
		return 0, err
	}
	off := int(f.pos - i*FileChunk)
	n := copy(p, f.buf[off:])
	f.pos += int64(n)
	return n, nil
}

// Seek moves the position (io.SeekStart, io.SeekCurrent, io.SeekEnd).
func (f *FileReader) Seek(offset int64, whence int) (int64, error) {
	var to int64
	switch whence {
	case io.SeekStart:
		to = offset
	case io.SeekCurrent:
		to = f.pos + offset
	case io.SeekEnd:
		to = f.size + offset
	default:
		return f.pos, errors.New("e2e: bad whence")
	}
	if to < 0 {
		return f.pos, errors.New("e2e: negative position")
	}
	f.pos = to
	return to, nil
}

// Close releases the ciphertext stream.
func (f *FileReader) Close() error {
	if f.src != nil {
		err := f.src.Close()
		f.src = nil
		return err
	}
	return nil
}
