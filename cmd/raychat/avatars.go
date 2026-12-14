package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

// avatarAPI adds just the documented people-scope avatar route to the typed SDK client.
type avatarAPI struct {
	sol.API
	base, token string
	client      *http.Client
}

var sha256Avatar = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func withAvatars(api sol.API, endpoint, token string) sol.API {
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return api
	}
	var network, addr string
	switch u.Scheme {
	case "unix":
		if u.Host != "" || !strings.HasPrefix(u.Path, "/") {
			return api
		}
		network, addr = "unix", u.Path
	case "http":
		if u.Host == "" || (u.Path != "" && u.Path != "/") {
			return api
		}
		network, addr = "tcp", u.Host
	default:
		return api
	}
	client := &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       5 * time.Second,
	}
	return &avatarAPI{API: api, base: "http://sol", token: token, client: client}
}

func (a *avatarAPI) Avatar(ctx context.Context, hash string) (io.ReadCloser, string, error) {
	if !sha256Avatar.MatchString(hash) {
		return nil, "", errors.New("raychat: invalid avatar hash")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/v1/avatars/"+strings.TrimPrefix(hash, "sha256:"), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, "", errors.New("raychat: avatar unavailable")
	}
	return resp.Body, resp.Header.Get("Content-Type"), nil
}
