package raychat

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/apv022/raychat/e2e"
	"github.com/apv022/sol/sdk/go/sol"
)

// Attachments and voice messages (design/DESIGN.md "Attachments"). A file is encrypted with a
// fresh key (e2e/file.go), the ciphertext is put in a Sol blob, and the "msg" op carries the
// blob hash, the key and what the file is. The entry around the envelope names the blob in the
// clear ("blobs"), because that is how Sol lets the other person fetch it from me: Sol sees that
// a message carries a file and how big its ciphertext is, never its name, type or content.

// MaxFile is the largest file Raychat sends, in bytes.
const MaxFile = 2 << 30

// MaxWave is the most waveform bars a voice message carries.
const MaxWave = 256

// uploadTTL is how long an uploaded file waits to be sent before it is forgotten. Its blob is
// not pinned until it is sent, so Sol may collect it after that.
const uploadTTL = time.Hour

// fileRef is a file as the "msg" op carries it, inside the envelope.
type fileRef struct {
	Blob string `json:"blob"`           // "sha256:<hex>" of the ciphertext
	Size int64  `json:"size"`           // plaintext size
	Name string `json:"name"`           // file name, no directories
	Mime string `json:"mime,omitempty"` // the sender's guess; never trusted to render
	Key  []byte `json:"key"`            // the file key (FileKeySize bytes)
	Kind string `json:"kind,omitempty"` // "" a file, "voice" a voice message
	Dur  int64  `json:"dur,omitempty"`  // voice: length in milliseconds
	Wave []byte `json:"wave,omitempty"` // voice: up to MaxWave bar heights, 0..255
}

var blobRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (f *fileRef) valid() bool {
	return f != nil && blobRe.MatchString(f.Blob) && f.Size >= 0 && f.Size <= MaxFile && len(f.Key) == e2e.FileKeySize &&
		f.Name == cleanName(f.Name) && f.Name != "" && len(f.Mime) <= 100 && (f.Kind == "" || f.Kind == "voice") &&
		f.Dur >= 0 && f.Dur <= 24*3600*1000 && len(f.Wave) <= MaxWave
}

// cleanName makes a file name safe to show and to save under: no directories, no control or
// format characters, no leading dots, at most 120 bytes.
func cleanName(s string) string {
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`<>:"|?*`, r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimLeft(strings.TrimSpace(s), ". ")
	for len(s) > 120 {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return strings.TrimSpace(s)
}

// File is a message's attachment as actions return it.
type File struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	Mime       string `json:"mime,omitempty"`
	Kind       string `json:"kind"` // file, voice, image, audio, video
	DurationMS int64  `json:"duration_ms,omitempty"`
	Wave       []int  `json:"wave,omitempty"`
	// URL serves the decrypted file to this device's UI (Range requests work); with ?dl=1 it is
	// always a download.
	URL string `json:"url"`
}

// inlineTypes are the only types a received file is served as for viewing in the UI. Anything
// else (HTML, SVG, scripts, PDFs, …) is a download, so nothing received runs in the app's origin.
var inlineTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"audio/webm": true, "audio/ogg": true, "audio/mpeg": true, "audio/mp4": true, "audio/wav": true, "audio/x-wav": true,
	"video/mp4": true, "video/webm": true,
}

func baseMime(s string) string {
	t, _, err := mime.ParseMediaType(s)
	if err != nil {
		return ""
	}
	return t
}

func viewFile(peer, from, id string, f *fileRef) *File {
	out := &File{Name: f.Name, Size: f.Size, Mime: baseMime(f.Mime), Kind: "file", DurationMS: f.Dur,
		URL: "/file/" + url.PathEscape(peer) + "/" + url.PathEscape(from) + "/" + id}
	switch t := out.Mime; {
	case f.Kind == "voice":
		out.Kind = "voice"
	case inlineTypes[t] && strings.HasPrefix(t, "image/"):
		out.Kind = "image"
	case inlineTypes[t] && strings.HasPrefix(t, "audio/"):
		out.Kind = "audio"
	case inlineTypes[t] && strings.HasPrefix(t, "video/"):
		out.Kind = "video"
	}
	for _, b := range f.Wave {
		out.Wave = append(out.Wave, int(b))
	}
	return out
}

// upload is a file encrypted and put in a blob, waiting for raychat.send.
type upload struct {
	ref     fileRef
	expires time.Time
}

type uploads struct {
	mu sync.Mutex
	m  map[string]upload
}

func (u *uploads) put(ref fileRef) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	id := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.m == nil {
		u.m = map[string]upload{}
	}
	now := time.Now()
	for k, v := range u.m {
		if now.After(v.expires) {
			delete(u.m, k)
		}
	}
	u.m[id] = upload{ref: ref, expires: now.Add(uploadTTL)}
	return id
}

func (u *uploads) get(id string) (fileRef, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	v, ok := u.m[id]
	if !ok || time.Now().After(v.expires) {
		return fileRef{}, false
	}
	return v.ref, true
}

// errNoSpace is what a full disk on this device or in Sol reads as.
func noSpace(err error) bool {
	var se *sol.Error
	return errors.Is(err, syscall.ENOSPC) || (errors.As(err, &se) && (se.Code == "no_space" || se.Code == "insufficient_storage"))
}

// putFile encrypts r into a new blob and returns the file reference (without name or kind).
// Nothing is written to disk on this side: the ciphertext streams straight into Sol.
func (a *App) putFile(ctx context.Context, r io.Reader) (fileRef, error) {
	key := e2e.NewFileKey()
	pr, pw := io.Pipe()
	sealed := make(chan int64, 1)
	go func() {
		n, err := e2e.SealFile(pw, io.LimitReader(r, MaxFile+1), key)
		if err == nil && n > MaxFile {
			err = sol.Errorf("too_large", "files are at most 2 GiB")
		}
		pw.CloseWithError(err)
		sealed <- n
	}()
	info, err := a.api.PutBlob(ctx, pr, "")
	pr.CloseWithError(errors.New("raychat: upload ended")) // unblock the writer if PutBlob gave up early
	size := <-sealed
	if err != nil {
		if noSpace(err) {
			return fileRef{}, sol.Errorf("no_space", "there is not enough free space to keep this file")
		}
		return fileRef{}, err
	}
	if info.Size != e2e.FileCipherSize(size) {
		return fileRef{}, sol.Errorf("internal", "the file was not stored whole")
	}
	return fileRef{Blob: info.Hash, Size: size, Key: key}, nil
}

// serveUpload takes a file from the UI (PUT /upload?name=&type=&kind=voice&dur=&wave=), encrypts
// it into a blob and answers {"upload": id, "size": n}. The UI then sends it with raychat.send.
func (a *App) serveUpload(w http.ResponseWriter, r *http.Request) {
	if !sol.CallerOf(r).Self || !a.started {
		sol.WriteError(w, sol.Errorf("forbidden", "only your own devices can send files"))
		return
	}
	q := r.URL.Query()
	name := cleanName(q.Get("name"))
	if name == "" {
		name = "file"
	}
	if r.ContentLength > MaxFile {
		sol.WriteError(w, sol.Errorf("too_large", "files are at most 2 GiB"))
		return
	}
	ref, err := a.putFile(r.Context(), r.Body)
	if err != nil {
		if r.Context().Err() != nil {
			return // cancelled by the UI
		}
		a.logf("raychat: upload failed: %v", err)
		sol.WriteError(w, err)
		return
	}
	ref.Name, ref.Mime = name, baseMime(q.Get("type"))
	if q.Get("kind") == "voice" {
		ref.Kind = "voice"
		ref.Dur, _ = strconv.ParseInt(q.Get("dur"), 10, 64)
		ref.Wave = parseWave(q.Get("wave"))
	}
	if !ref.valid() {
		sol.WriteError(w, sol.Errorf("bad_request", "bad file details"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `{"upload":%q,"size":%d}`, a.uploads.put(ref), ref.Size)
}

// parseWave reads comma-separated bar heights 0..255.
func parseWave(s string) []byte {
	var out []byte
	for _, p := range strings.Split(s, ",") {
		if len(out) == MaxWave {
			break
		}
		if v, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && v >= 0 && v <= 255 {
			out = append(out, byte(v))
		}
	}
	return out
}

// fileOf finds the attachment of a message that is not deleted.
func (a *App) fileOf(peer, from, id string) (*fileRef, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.convos[peer]
	if c == nil || (from != a.me && from != peer) {
		return nil, false
	}
	k := from + "/" + id
	m := c.msgs[k]
	if m == nil || m.file == nil || c.deleted[k] {
		return nil, false
	}
	f := *m.file
	return &f, true
}

// openFile opens the decrypted file of a message for reading. My own files are local; the
// other person's come from them through Sol (and are kept locally once fetched).
func (a *App) openFile(ctx context.Context, peer, from, id string) (*e2e.FileReader, *fileRef, error) {
	f, ok := a.fileOf(peer, from, id)
	if !ok {
		return nil, nil, sol.Errorf("not_found", "no such file in this conversation")
	}
	o := sol.BlobOptions{}
	if from != a.me {
		o.From = from
	}
	st, err := a.api.StatBlob(ctx, f.Blob, o)
	if err != nil {
		var se *sol.Error
		if errors.As(err, &se) && se.Code == "unavailable" {
			return nil, nil, sol.Errorf("unavailable", "the sender's devices are offline: the file arrives when one of them is back")
		}
		return nil, nil, err
	}
	if st.Size != e2e.FileCipherSize(f.Size) {
		return nil, nil, sol.Errorf("conflict", "the file does not match its message")
	}
	fr, err := e2e.NewFileReader(f.Key, f.Size, func(off int64) (io.ReadCloser, error) {
		o := o
		o.Offset = off
		return a.api.GetBlob(ctx, f.Blob, o)
	})
	return fr, f, err
}

// serveFile serves a message's decrypted file to this device's UI: GET /file/{peer}/{from}/{id}.
// Only inlineTypes are served as themselves (and only when the content looks like that type);
// everything else, or any file with ?dl=1, is an attachment download of application/octet-stream.
func (a *App) serveFile(w http.ResponseWriter, r *http.Request) {
	if !sol.CallerOf(r).Self || !a.started {
		sol.WriteError(w, sol.Errorf("forbidden", "only your own devices can open files"))
		return
	}
	peer, from, id := r.PathValue("peer"), r.PathValue("from"), r.PathValue("id")
	if !idRe.MatchString(id) {
		sol.WriteError(w, sol.Errorf("not_found", "no such file"))
		return
	}
	fr, f, err := a.openFile(r.Context(), peer, from, id)
	if err != nil {
		sol.WriteError(w, err)
		return
	}
	defer fr.Close()
	typ := baseMime(f.Mime)
	inline := inlineTypes[typ] && r.URL.Query().Get("dl") != "1"
	if inline {
		head := make([]byte, 512)
		n, err := io.ReadFull(fr, head)
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			sol.WriteError(w, fileErr(err))
			return
		}
		inline = sniffAgrees(typ, http.DetectContentType(head[:n]))
		if _, err := fr.Seek(0, io.SeekStart); err != nil {
			sol.WriteError(w, err)
			return
		}
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	disp := "attachment"
	if inline {
		h.Set("Content-Type", typ)
		disp = "inline"
	} else {
		h.Set("Content-Type", "application/octet-stream")
	}
	h.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": f.Name}))
	http.ServeContent(w, r, "", time.Time{}, fr)
}

func fileErr(err error) error {
	if errors.Is(err, e2e.ErrFile) {
		return sol.Errorf("conflict", "the file is damaged or does not match its message")
	}
	return err
}

// sniffAgrees reports whether the start of a file looks like its declared inline type.
func sniffAgrees(declared, sniffed string) bool {
	sniffed = baseMime(sniffed)
	switch {
	case strings.HasPrefix(declared, "image/"):
		return sniffed == declared
	case strings.HasPrefix(declared, "audio/"), strings.HasPrefix(declared, "video/"):
		return strings.HasPrefix(sniffed, "audio/") || strings.HasPrefix(sniffed, "video/") ||
			sniffed == "application/ogg" || sniffed == "application/octet-stream"
	}
	return false
}

// saveFile writes a message's decrypted file to path, a new file in an existing directory. The
// saved copy is the person's own: deleting the message later does not touch it.
func (a *App) saveFile(ctx context.Context, peer, from, id, path string) (int64, error) {
	if !filepath.IsAbs(path) {
		return 0, sol.Errorf("bad_request", "path must be absolute")
	}
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		f, ok := a.fileOf(peer, from, id)
		if !ok {
			return 0, sol.Errorf("not_found", "no such file in this conversation")
		}
		path = filepath.Join(path, f.Name)
	}
	fr, _, err := a.openFile(ctx, peer, from, id)
	if err != nil {
		return 0, err
	}
	defer fr.Close()
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return 0, sol.Errorf("conflict", "a file with that name is already there")
		}
		return 0, sol.Errorf("bad_request", "cannot write there")
	}
	n, err := io.Copy(out, fr)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		if noSpace(err) {
			return 0, sol.Errorf("no_space", "there is not enough free space to save this file")
		}
		return 0, fileErr(err)
	}
	return n, nil
}
