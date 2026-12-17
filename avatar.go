package raychat

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// A Sol SDK client can resolve an avatar without the unrelated blobs scope.
type avatarSource interface {
	Avatar(ctx context.Context, hash string) (io.ReadCloser, string, error)
}

var avatarHash = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

const maxAvatarSize = 64 << 10

func (a *App) avatarURL(person, hash string) string {
	if a.cfg.Avatar != nil {
		return a.cfg.Avatar(person)
	}
	if _, ok := a.api.(avatarSource); !ok || !avatarHash.MatchString(hash) {
		return ""
	}
	return "/avatar/" + strings.TrimPrefix(hash, "sha256:")
}

func (a *App) serveAvatar(w http.ResponseWriter, r *http.Request) {
	// A denial must not outlive the directory snapshot either.
	w.Header().Set("Cache-Control", "private, no-store")
	source, ok := a.api.(avatarSource)
	hash := "sha256:" + r.PathValue("hash")
	if !ok || !avatarHash.MatchString(hash) {
		http.NotFound(w, r)
		return
	}
	// Match the requested hash to a current own/contact profile before invoking Sol.
	// No arbitrary URL, generic blob lookup, or cached permissions.
	d, err := a.directory(r.Context())
	allowed := d.meAvatar == hash
	for _, c := range d.contacts {
		allowed = allowed || c.Avatar == hash
	}
	if err != nil || !allowed {
		http.NotFound(w, r)
		return
	}
	body, media, err := source.Avatar(r.Context(), hash)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer body.Close()
	switch media {
	case "image/jpeg", "image/png", "image/webp":
	default:
		http.NotFound(w, r)
		return
	}
	b, err := io.ReadAll(io.LimitReader(body, maxAvatarSize+1))
	if err != nil || len(b) == 0 || len(b) > maxAvatarSize || http.DetectContentType(b) != media {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", media)
	_, _ = w.Write(b)
}
