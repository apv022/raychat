package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apv022/raychat"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type avatarFixture struct {
	sol.API
	self, peer string
}

func (a avatarFixture) WhoAmI(ctx context.Context) (sol.WhoAmI, error) {
	w, err := a.API.WhoAmI(ctx)
	w.Person.ProfileName, w.Person.Avatar = "Alice profile", a.self
	return w, err
}

func (a avatarFixture) People(ctx context.Context) ([]sol.Contact, error) {
	p, err := a.API.People(ctx)
	for i := range p {
		p[i].Avatar = a.peer
	}
	return p, err
}

func TestLiveAvatarWiring(t *testing.T) {
	n := memsol.New()
	me, peer := n.AddPerson("Alice"), n.AddPerson("Bob")
	n.Pair(me, peer)
	m, err := sol.ParseManifest(raychat.ManifestJSON)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(b.Bytes()))
	missing := strings.Repeat("1", 64)
	var avatarCalls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		avatarCalls.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture-app-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v1/avatars/"+digest || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(b.Bytes())
	}))
	defer backend.Close()
	fixture := avatarFixture{API: me.Devices[0].Client(raychat.AppID), self: "sha256:" + digest, peer: "sha256:" + missing}
	api := withAvatars(fixture, backend.URL, "fixture-app-token")
	app := raychat.New(api, raychat.Config{DataDir: t.TempDir()})
	me.Install(m, app.Handler())
	if err := app.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer app.Stop()
	addr, secret := "127.0.0.1:12345", "fixture-webview"
	external := app.ExternalHandler(addr, secret)
	get := func(h http.Handler, path string, cookie bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://"+addr+path, nil)
		if cookie {
			r.AddCookie(&http.Cookie{Name: raychat.UICookie, Value: secret})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	// The shared action emits both real directory hashes as same-origin URL paths.
	r := httptest.NewRequest(http.MethodPost, "http://"+addr+"/_sol/actions/raychat.conversations", strings.NewReader("{}"))
	r.Header.Set("Sol-Person", me.ID)
	r.Header.Set("Sol-Device", me.Devices[0].ID)
	r.Header.Set("Sol-Self", "1")
	w := httptest.NewRecorder()
	app.Handler().ServeHTTP(w, r)
	for _, want := range []string{"/avatar/" + digest, "/avatar/" + missing, "Alice profile"} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("conversation output missing %q (status %d): %s", want, w.Code, w.Body.String())
		}
	}
	for _, h := range []http.Handler{app.Handler(), external} {
		w := get(h, "/avatar/"+digest, true)
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), b.Bytes()) {
			t.Fatalf("avatar response status %d, type %q", w.Code, w.Header().Get("Content-Type"))
		}
	}
	if n := get(external, "/avatar/"+digest, false).Code; n != 403 {
		t.Fatalf("unauthenticated Android request status %d", n)
	}
	for _, h := range []string{"invalid", strings.Repeat("2", 64)} {
		before := avatarCalls.Load()
		if n := get(external, "/avatar/"+h, true).Code; n != 404 || avatarCalls.Load() != before {
			t.Fatalf("unexpected request for unknown hash: status %d", n)
		}
	}
	if n := get(external, "/avatar/"+missing, true).Code; n != 404 {
		t.Fatalf("missing picture status %d", n)
	}
	noToken := withAvatars(fixture, backend.URL, "").(interface {
		Avatar(context.Context, string) (io.ReadCloser, string, error)
	})
	if body, _, err := noToken.Avatar(t.Context(), "sha256:"+digest); err == nil {
		body.Close()
		t.Fatal("avatar API accepted missing authorization")
	}
}
