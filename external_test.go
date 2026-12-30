package raychat

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExternalBridge(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, "")
	bob := start(t, b.Devices[0], b, "")

	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	srv.Config.Handler = alice.app.ExternalHandler(addr, "s3cret")
	srv.Start()
	defer srv.Close()
	base := "http://" + addr

	do := func(method, path, body string, cookie bool, hdr map[string]string) (int, string) {
		t.Helper()
		r, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		if cookie {
			r.AddCookie(&http.Cookie{Name: UICookie, Value: "s3cret"})
		}
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out)
	}
	origin := map[string]string{"Origin": base, "Content-Type": "application/json"}

	if code, _ := do("GET", "/", "", false, nil); code != 403 {
		t.Fatalf("no cookie: %d", code)
	}
	r, _ := http.NewRequest("GET", base+"/", nil)
	r.Host = "evil.example:80"
	r.AddCookie(&http.Cookie{Name: UICookie, Value: "s3cret"})
	if resp, err := http.DefaultClient.Do(r); err != nil || resp.StatusCode != 403 {
		t.Fatalf("other host: %v %v", resp, err)
	}
	if code, _ := do("POST", "/_sol/v1/actions/call", `{"action":"raychat.conversations"}`, true, map[string]string{"Origin": "http://evil.example"}); code != 403 {
		t.Fatalf("cross-origin POST: %d", code)
	}
	if code, body := do("GET", "/", "", true, nil); code != 200 || !strings.Contains(body, "Raychat") {
		t.Fatalf("UI: %d", code)
	}
	if code, body := do("POST", "/_sol/v1/actions/call", `{"action":"files.list"}`, true, origin); code != 501 || !strings.Contains(body, "not_implemented") {
		t.Fatalf("another app's action: %d %s", code, body)
	}
	// The bridge runs actions as my own device, whatever headers the page sends.
	if code, body := do("POST", "/_sol/v1/actions/call", `{"action":"raychat.send","args":{"to":"Bob","text":"from android"}}`, true,
		map[string]string{"Origin": base, "Sol-Self": "0", "Sol-Person": b.ID}); code != 200 || !strings.Contains(body, `"me":true`) {
		t.Fatalf("send through bridge: %d %s", code, body)
	}
	if h := bob.history("Alice"); len(h.Messages) != 1 || h.Messages[0].Text != "from android" {
		t.Fatalf("bob: %+v", h)
	}

	// What the APK does with a file shared from another app: PUT /upload with the cookie and
	// its own Origin, send by upload id, then Save/Open with downloads it the same way.
	if code, _ := do("PUT", "/upload?name=shared.txt&type=text/plain", "shared bytes", true, nil); code != 403 {
		t.Fatalf("upload without Origin: %d", code)
	}
	code, body := do("PUT", "/upload?name=shared.txt&type=text%2Fplain", "shared bytes", true, map[string]string{"Origin": base})
	if code != 200 || !strings.Contains(body, `"upload":`) {
		t.Fatalf("upload: %d %s", code, body)
	}
	var up struct{ Upload string }
	if err := json.Unmarshal([]byte(body), &up); err != nil {
		t.Fatal(err)
	}
	if code, body := do("POST", "/_sol/v1/actions/call", `{"action":"raychat.send","args":{"to":"Bob","upload":"`+up.Upload+`"}}`, true, origin); code != 200 {
		t.Fatalf("send shared: %d %s", code, body)
	}
	h := bob.history("Alice")
	if f := lastFile(t, h); f.Name != "shared.txt" || f.Size != int64(len("shared bytes")) {
		t.Fatalf("bob's file: %+v", f)
	}
	mine := alice.history("Bob")
	if code, body := do("GET", lastFile(t, mine).URL+"?dl=1", "", true, nil); code != 200 || body != "shared bytes" {
		t.Fatalf("save on android: %d %q", code, body)
	}
	if code, _ := do("GET", lastFile(t, mine).URL+"?dl=1", "", false, nil); code != 403 {
		t.Fatalf("download without cookie: %d", code)
	}

	// Events are passed through.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	er, _ := http.NewRequestWithContext(ctx, "GET", base+"/_sol/v1/events", nil)
	er.AddCookie(&http.Cookie{Name: UICookie, Value: "s3cret"})
	resp, err := http.DefaultClient.Do(er)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("events: %v %v", resp, err)
	}
	defer resp.Body.Close()
	bob.must("raychat.send", map[string]any{"to": "Alice", "text": "pushed"})
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if sc.Text() == "event: entry" {
			return
		}
	}
	t.Fatal("no entry event on the bridge")
}
