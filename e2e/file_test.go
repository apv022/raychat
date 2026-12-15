package e2e

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"testing"
)

func sealed(t *testing.T, pt, key []byte) []byte {
	t.Helper()
	var ct bytes.Buffer
	n, err := SealFile(&ct, bytes.NewReader(pt), key)
	if err != nil || n != int64(len(pt)) {
		t.Fatalf("SealFile = %d, %v", n, err)
	}
	if int64(ct.Len()) != FileCipherSize(int64(len(pt))) {
		t.Fatalf("cipher size %d, want %d", ct.Len(), FileCipherSize(int64(len(pt))))
	}
	return ct.Bytes()
}

func opener(ct []byte) func(int64) (io.ReadCloser, error) {
	return func(off int64) (io.ReadCloser, error) {
		if off > int64(len(ct)) {
			return io.NopCloser(bytes.NewReader(nil)), nil
		}
		return io.NopCloser(bytes.NewReader(ct[off:])), nil
	}
}

func TestFileRoundTripSizes(t *testing.T) {
	key := NewFileKey()
	for _, size := range []int{0, 1, FileChunk - 1, FileChunk, FileChunk + 1, 3*FileChunk + 17} {
		pt := make([]byte, size)
		rand.Read(pt)
		ct := sealed(t, pt, key)
		r, err := NewFileReader(key, int64(size), opener(ct))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, pt) {
			t.Fatalf("size %d: round trip failed: %v", size, err)
		}
	}
}

func TestFileSeek(t *testing.T) {
	key := NewFileKey()
	pt := make([]byte, 5*FileChunk+100)
	rand.Read(pt)
	r, _ := NewFileReader(key, int64(len(pt)), opener(sealed(t, pt, key)))
	for _, off := range []int64{int64(len(pt)) - 10, 0, FileChunk - 3, 3*FileChunk + 5, 2} {
		if _, err := r.Seek(off, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 20)
		n, err := io.ReadFull(r, buf)
		want := pt[off:min(off+20, int64(len(pt)))]
		if !bytes.Equal(buf[:n], want) || (err != nil && err != io.ErrUnexpectedEOF) {
			t.Fatalf("seek %d: got %d bytes, %v", off, n, err)
		}
	}
}

func TestFileTamper(t *testing.T) {
	key := NewFileKey()
	pt := make([]byte, 2*FileChunk+5)
	rand.Read(pt)
	ct := sealed(t, pt, key)
	read := func(ct []byte, size int64, k []byte) error {
		r, err := NewFileReader(k, size, opener(ct))
		if err != nil {
			return err
		}
		_, err = io.ReadAll(r)
		return err
	}
	flip := append([]byte(nil), ct...)
	flip[FileChunk+fileOverhead+3] ^= 1
	if err := read(flip, int64(len(pt)), key); !errors.Is(err, ErrFile) {
		t.Fatalf("flipped byte: %v", err)
	}
	// Truncated at a chunk boundary: the second chunk now claims to be last but was sealed as
	// not last, so it fails even with the size adjusted to match.
	cut := ct[:2*(FileChunk+fileOverhead)]
	if err := read(cut, 2*FileChunk, key); !errors.Is(err, ErrFile) {
		t.Fatalf("truncated file: %v", err)
	}
	if err := read(ct[:len(ct)-1], int64(len(pt)), key); !errors.Is(err, ErrFile) {
		t.Fatalf("short ciphertext: %v", err)
	}
	// Swapped chunks.
	sw := append([]byte(nil), ct...)
	c := FileChunk + fileOverhead
	copy(sw[:c], ct[c:2*c])
	copy(sw[c:2*c], ct[:c])
	if err := read(sw, int64(len(pt)), key); !errors.Is(err, ErrFile) {
		t.Fatalf("swapped chunks: %v", err)
	}
	if err := read(ct, int64(len(pt)), NewFileKey()); !errors.Is(err, ErrFile) {
		t.Fatalf("wrong key: %v", err)
	}
	if _, err := NewFileReader([]byte("short"), 1, opener(ct)); !errors.Is(err, ErrFile) {
		t.Fatalf("short key: %v", err)
	}
}
