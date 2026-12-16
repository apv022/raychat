package raychat

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"

	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/js"
	"github.com/apv022/sol/ui/kit"
)

// The web UI (ui/), the Sol UI kit at /kit/ and the SDK's sol.js bridge at /sol.js, the same
// layout as Sol's own apps. The UI holds no keys: it asks for everything through actions, and
// the backend decrypts.

//go:embed ui
var uiFS embed.FS

func (a *App) buildHandler() http.Handler {
	mux := http.NewServeMux()
	act := sol.NewActions(a.manifest)
	a.registerActions(act)
	if miss := act.Missing(); len(miss) > 0 {
		panic("raychat: actions without a handler: " + strings.Join(miss, ", "))
	}
	mux.Handle("POST /_sol/actions/", act)
	mux.HandleFunc("GET /avatar/{hash}", a.serveAvatar)
	mux.HandleFunc("PUT /upload", a.serveUpload)
	mux.HandleFunc("GET /file/{peer}/{from}/{id}", a.serveFile)
	mux.HandleFunc("GET /call/{id}", a.serveCallStream)
	mux.Handle("GET /kit/", http.StripPrefix("/kit/", http.FileServerFS(kit.FS)))
	mux.HandleFunc("GET /sol.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		b, _ := js.FS.ReadFile("sol.js")
		_, _ = w.Write(b)
	})
	ui, _ := fs.Sub(uiFS, "ui")
	mux.Handle("GET /", http.FileServerFS(ui))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// Decrypted messages pass through action responses: never let anything cache them.
		if strings.HasPrefix(r.URL.Path, "/_sol/actions/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		mux.ServeHTTP(w, r)
	})
}
