package raychat

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apv022/sol/sdk/go/sol"
)

type profileAvatarAPI struct {
	sol.API
	contacts []sol.Contact
	offline  bool
	calls    int
}

func (p *profileAvatarAPI) People(context.Context) ([]sol.Contact, error) {
	if p.offline {
		return nil, errors.New("offline")
	}
	return p.contacts, nil
}

func (p *profileAvatarAPI) Devices(context.Context) ([]sol.Device, error) { return nil, nil }
func (p *profileAvatarAPI) WhoAmI(context.Context) (sol.WhoAmI, error)    { return sol.WhoAmI{}, nil }
func (p *profileAvatarAPI) Avatar(context.Context, string) (io.ReadCloser, string, error) {
	p.calls++
	return io.NopCloser(strings.NewReader("\x89PNG\r\n\x1a\nsynthetic")), "image/png", nil
}

func TestAvatarRouteTracksCurrentContact(t *testing.T) {
	old, next := strings.Repeat("a", 64), strings.Repeat("b", 64)
	api := &profileAvatarAPI{contacts: []sol.Contact{{ID: "peer", Avatar: "sha256:" + old}}}
	a := New(api, Config{})
	h := a.buildHandler()
	check := func(hash string, status, calls int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/avatar/"+hash, nil))
		if w.Code != status || api.calls != calls || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("status=%d lookup calls=%d cache=%q; want status=%d calls=%d and no-store", w.Code, api.calls, w.Header().Get("Cache-Control"), status, calls)
		}
	}
	check(old, 200, 1)
	check(next, 404, 1)
	api.contacts[0].Avatar = "sha256:" + next
	check(old, 404, 1)
	check(next, 200, 2)
	api.offline = true
	check(next, 404, 2)
	api.offline = false
	api.contacts = nil
	check(next, 404, 2)
}
