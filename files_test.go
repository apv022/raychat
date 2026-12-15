package raychat

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raychat/e2e"
	"github.com/apv022/sol/sdk/go/sol"
)

// put uploads a file through the UI endpoint, as the person's own UI.
func (n *node) put(name, typ string, data []byte, extra string) (string, int) {
	n.t.Helper()
	r := httptest.NewRequest("PUT", "/upload?name="+url.QueryEscape(name)+"&type="+url.QueryEscape(typ)+extra, bytes.NewReader(data))
	r.Header.Set("Sol-Self", "1")
	w := httptest.NewRecorder()
	n.app.Handler().ServeHTTP(w, r)
	var out struct{ Upload string }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out.Upload, w.Code
}

// get fetches a message's file as the person's own UI.
func (n *node) get(url string, hdr map[string]string) *httptest.ResponseRecorder {
	n.t.Helper()
	r := httptest.NewRequest("GET", url, nil)
	r.Header.Set("Sol-Self", "1")
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	n.app.Handler().ServeHTTP(w, r)
	return w
}

func lastFile(t *testing.T, h History) *File {
	t.Helper()
	if len(h.Messages) == 0 || h.Messages[len(h.Messages)-1].File == nil {
		t.Fatalf("no file in %+v", h)
	}
	return h.Messages[len(h.Messages)-1].File
}

func TestFileEndToEnd(t *testing.T) {
	net, a, b := pair(t)
	alice := start(t, a.Devices[0], a, t.TempDir())
	bob := start(t, b.Devices[0], b, t.TempDir())

	data := make([]byte, 3*e2e.FileChunk+123)
	rand.Read(data)
	up, code := alice.put("report final.bin", "application/octet-stream", data, "")
	if code != 200 || up == "" {
		t.Fatalf("upload: %d", code)
	}
	id := strings.Repeat("a", 26)
	sent := alice.must("raychat.send", map[string]any{"to": "Bob", "text": "the numbers", "upload": up, "id": id})
	again := alice.must("raychat.send", map[string]any{"to": "Bob", "text": "the numbers", "upload": up, "id": id})
	if sent["message"].(map[string]any)["id"] != id || again["message"].(map[string]any)["id"] != id {
		t.Fatalf("idempotent send: %v / %v", sent, again)
	}
	if h := alice.history("Bob"); len(h.Messages) != 1 {
		t.Fatalf("a retried send made %d messages", len(h.Messages))
	}

	// Sol carries only ciphertext: no name, no type, no content, but the blob hash is in the clear.
	raw := rawBodies(t, alice.c, sol.Address(a.ID, AppID, "dm."+b.ID))
	if bytes.Contains(raw, []byte("report")) || bytes.Contains(raw, []byte("numbers")) || !bytes.Contains(raw, []byte(`"blobs":["sha256:`)) {
		t.Fatalf("entry body: %s", raw)
	}

	h := bob.history(a.ID)
	f := lastFile(t, h)
	if f.Name != "report final.bin" || f.Size != int64(len(data)) || f.Kind != "file" || h.Messages[0].Text != "the numbers" {
		t.Fatalf("bob sees %+v", f)
	}
	w := bob.get(f.URL, nil)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatalf("bob fetch: %d, %d bytes", w.Code, w.Body.Len())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("headers: %v", w.Header())
	}
	// Range requests (scrubbing, resumed downloads).
	w = bob.get(f.URL, map[string]string{"Range": "bytes=65530-65545"})
	if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), data[65530:65546]) {
		t.Fatalf("range: %d %d", w.Code, w.Body.Len())
	}

	// Saving makes a copy that outlives the message.
	dir := t.TempDir()
	bob.must("raychat.save_file", map[string]any{"with": "Alice", "id": id, "path": dir})
	saved, err := os.ReadFile(filepath.Join(dir, "report final.bin"))
	if err != nil || !bytes.Equal(saved, data) {
		t.Fatalf("saved: %v", err)
	}
	if _, code := bob.call("raychat.save_file", map[string]any{"with": "Alice", "id": id, "path": dir}); code != "conflict" {
		t.Fatalf("second save over the first: %q", code)
	}

	blob := raw[bytes.Index(raw, []byte("sha256:")):][:71]
	alice.must("raychat.delete", map[string]any{"with": "Bob", "id": id})
	if net.HasBlob(a.ID, string(blob)) {
		t.Fatal("deleting the message kept the sender's blob")
	}
	if h := bob.history(a.ID); h.Messages[0].File != nil || !h.Messages[0].Deleted {
		t.Fatalf("deleted message still has its file: %+v", h.Messages[0])
	}
	if w := bob.get(f.URL, nil); w.Code != 404 {
		t.Fatalf("file of a deleted message: %d", w.Code)
	}
	if again, _ := os.ReadFile(filepath.Join(dir, "report final.bin")); !bytes.Equal(again, data) {
		t.Fatal("deleting the message touched the saved copy")
	}
}

func TestFileOfflineSenderAndRetry(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, t.TempDir())
	bob := start(t, b.Devices[0], b, t.TempDir())
	up, _ := alice.put("a.txt", "text/plain", []byte("hello"), "")
	alice.must("raychat.send", map[string]any{"to": "Bob", "upload": up})
	f := lastFile(t, bob.history(a.ID))
	a.SetOnline(false)
	w := bob.get(f.URL, nil)
	if w.Code == 200 || !strings.Contains(w.Body.String(), "unavailable") {
		t.Fatalf("offline sender: %d %s", w.Code, w.Body)
	}
	a.SetOnline(true)
	if w := bob.get(f.URL, nil); w.Code != 200 || w.Body.String() != "hello" {
		t.Fatalf("after the sender is back: %d %q", w.Code, w.Body)
	}
	// Once fetched it is local: readable with the sender offline again.
	a.SetOnline(false)
	if w := bob.get(f.URL, nil); w.Code != 200 {
		t.Fatalf("fetched file with the sender offline: %d", w.Code)
	}
}

func TestFileTypesAreNeverActive(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, t.TempDir())
	bob := start(t, b.Devices[0], b, t.TempDir())
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	cases := []struct {
		name, typ string
		data      []byte
		inline    string
	}{
		{"a.png", "image/png", png, "image/png"},
		{"evil.png", "image/png", []byte("<html><script>alert(1)</script>"), ""}, // lies about its type
		{"page.html", "text/html", []byte("<script>alert(1)</script>"), ""},
		{"pic.svg", "image/svg+xml", []byte("<svg onload=alert(1)>"), ""},
	}
	for _, c := range cases {
		up, code := alice.put(c.name, c.typ, c.data, "")
		if code != 200 {
			t.Fatalf("%s: upload %d", c.name, code)
		}
		alice.must("raychat.send", map[string]any{"to": "Bob", "upload": up})
		f := lastFile(t, bob.history(a.ID))
		w := bob.get(f.URL, nil)
		ct, cd := w.Header().Get("Content-Type"), w.Header().Get("Content-Disposition")
		if c.inline != "" && (ct != c.inline || !strings.HasPrefix(cd, "inline") || f.Kind != "image") {
			t.Fatalf("%s: %s %s kind %s", c.name, ct, cd, f.Kind)
		}
		if c.inline == "" && (ct != "application/octet-stream" || !strings.HasPrefix(cd, "attachment")) {
			t.Fatalf("%s served as %s %s", c.name, ct, cd)
		}
		if w := bob.get(f.URL+"?dl=1", nil); w.Header().Get("Content-Type") != "application/octet-stream" {
			t.Fatalf("%s: dl=1 is not a download", c.name)
		}
	}
}

func TestVoiceMessage(t *testing.T) {
	_, a, b := pair(t)
	notes := &alerts{}
	alice := start(t, a.Devices[0], a, t.TempDir())
	bob := startCfg(t, b.Devices[0], b, notes.cfg(t.TempDir(), t))
	up, code := alice.put("Voice message.webm", "audio/webm;codecs=opus", []byte("\x1a\x45\xdf\xa3voice"), "&kind=voice&dur=12400&wave=0,10,255,999,40")
	if code != 200 {
		t.Fatalf("upload %d", code)
	}
	alice.must("raychat.send", map[string]any{"to": "Bob", "upload": up})
	f := lastFile(t, bob.history(a.ID))
	if f.Kind != "voice" || f.DurationMS != 12400 || len(f.Wave) != 4 || f.Wave[2] != 255 || f.Mime != "audio/webm" {
		t.Fatalf("voice: %+v", f)
	}
	eventually(t, "an alert", func() bool { return len(notes.texts()) == 1 })
	if got := notes.texts()[0]; got != "Voice message (0:12)" {
		t.Fatalf("alert text %q", got)
	}
	if c := row(t, bob.convs(), a.ID); c.Last != "Voice message (0:12)" {
		t.Fatalf("preview %q", c.Last)
	}
}

func TestUploadAndFileNeedSelf(t *testing.T) {
	_, a, _ := pair(t)
	alice := start(t, a.Devices[0], a, t.TempDir())
	for _, r := range []*http.Request{
		httptest.NewRequest("PUT", "/upload?name=x", strings.NewReader("x")),
		httptest.NewRequest("GET", "/file/x/y/"+strings.Repeat("a", 26), nil),
	} {
		w := httptest.NewRecorder()
		alice.app.Handler().ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("%s %s without Sol-Self: %d", r.Method, r.URL.Path, w.Code)
		}
	}
	if _, code := alice.call("raychat.send", map[string]any{"to": "Bob", "upload": "nope"}); code != "not_found" {
		t.Fatalf("unknown upload: %q", code)
	}
}

func TestSendLocalPath(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, t.TempDir())
	bob := start(t, b.Devices[0], b, t.TempDir())
	p := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(p, []byte("from the cli"), 0o600)
	alice.must("raychat.send", map[string]any{"to": "Bob", "path": p})
	f := lastFile(t, bob.history(a.ID))
	if f.Name != "notes.txt" {
		t.Fatalf("%+v", f)
	}
	w := bob.get(f.URL, nil)
	if b, _ := io.ReadAll(w.Body); string(b) != "from the cli" {
		t.Fatalf("got %q", b)
	}
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"../../etc/passwd": "passwd", `C:\x\y.doc`: "y.doc", ".hidden": "hidden", "a\u202eb.exe": "ab.exe",
		"ok name.pdf": "ok name.pdf", "a\x00b": "ab", "": "",
	} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
}
