// Command browsertest runs Raychat's browser JavaScript test suites in a real headless browser,
// with no Node.js. It serves the repository root (plus /kit/ from Sol's ui/kit and /sol.js from
// Sol's sdk/js, the same paths the app serves), opens each suite's test/index.html in
// headless Firefox (one at a time, fresh profile each), and waits for the page to POST its
// result to /__result (ui/kit/testing.js does this). It exits non-zero if any suite fails or
// doesn't report in time.
//
//	go run ./cmd/browsertest              # every */test/index.html under the repo
//	go run ./cmd/browsertest sdk/js/test  # selected suites
//
// The browser is $SOL_BROWSER, else ~/.local/opt/firefox/firefox, else firefox on PATH.
package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/apv022/sol/sdk/js"
	"github.com/apv022/sol/ui/kit"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "browsertest:", err)
		os.Exit(1)
	}
}

func browser() (string, error) {
	if b := os.Getenv("SOL_BROWSER"); b != "" {
		return b, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".local/opt/firefox/firefox")
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return exec.LookPath("firefox")
}

func suites(args []string) ([]string, error) {
	if len(args) > 0 {
		return args, nil
	}
	var out []string
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "bin") {
			return filepath.SkipDir
		}
		if !d.IsDir() && d.Name() == "index.html" && (filepath.Base(filepath.Dir(p)) == "test" || filepath.Base(filepath.Dir(p)) == "apptest") {
			out = append(out, filepath.Dir(p))
		}
		return nil
	})
	return out, err
}

func run(args []string) error {
	bin, err := browser()
	if err != nil {
		return fmt.Errorf("no browser found (set SOL_BROWSER): %w", err)
	}
	list, err := suites(args)
	if err != nil {
		return err
	}
	results := make(chan string, 1)
	mux := http.NewServeMux()
	files := http.FileServer(http.Dir("."))
	// The style policy of every UI origin (internal/apphost.CSP), so a suite that renders an
	// inline style attribute fails (testing.js reports securitypolicyviolation). Scripts are
	// not restricted: the suite pages bootstrap with an inline module.
	kitFiles := http.StripPrefix("/kit/", http.FileServerFS(kit.FS))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "style-src 'self'")
		switch {
		case strings.HasPrefix(r.URL.Path, "/kit/"):
			kitFiles.ServeHTTP(w, r)
		case r.URL.Path == "/sol.js":
			http.ServeFileFS(w, r, js.FS, "sol.js")
		default:
			files.ServeHTTP(w, r)
		}
	}))
	mux.HandleFunc("POST /__result", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		select {
		case results <- string(b):
		default:
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	// Suites in an apptest directory drive the real app (app.go) on a second origin.
	appCtx, stopApp := context.WithCancel(context.Background())
	defer stopApp()
	var appAddr string
	failed := 0
	for _, s := range list {
		addr := ln.Addr().String()
		if filepath.Base(s) == "apptest" {
			if appAddr == "" {
				h, stop, err := newAppServer(appCtx, results)
				if err != nil {
					return err
				}
				defer stop()
				aln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					return err
				}
				asrv := &http.Server{Handler: h}
				go asrv.Serve(aln)
				defer asrv.Close()
				appAddr = aln.Addr().String()
			}
			addr = appAddr
		}
		res, err := runSuite(bin, addr, filepath.ToSlash(s), results)
		switch {
		case err != nil:
			failed++
			fmt.Printf("FAIL %s: %v\n", s, err)
		case strings.HasPrefix(res, "PASS"):
			fmt.Printf("%s  %s\n", firstLine(res), s)
		default:
			failed++
			fmt.Printf("%s  %s\n%s\n", firstLine(res), s, indent(res))
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d suites failed", failed, len(list))
	}
	return nil
}

func runSuite(bin, addr, suite string, results chan string) (string, error) {
	// Ubuntu's Firefox snap sees a private /tmp. Use a non-hidden home
	// directory so the browser reads the same profile that we write.
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	profile, err := os.MkdirTemp(home, "browsertest-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(profile)
	budget := time.Minute
	// The app suite records, plays back and exchanges media over WebRTC.
	// Give only its disposable headless Firefox profile synthetic devices
	// and an audio sink. Keep real peer connections and RTP assertions.
	if filepath.Base(suite) == "apptest" {
		// The sequential voice, video and Android answer scenarios can use
		// more than a minute in total. Let testing.js report each failure
		// without changing any per-operation deadline.
		budget = 3 * time.Minute
		const prefs = `user_pref("media.navigator.streams.fake", true);
user_pref("media.navigator.permission.disabled", true);
user_pref("media.autoplay.default", 0);
user_pref("media.cubeb.force_mock_context", true);
user_pref("media.peerconnection.ice.loopback", true);
`
		// Sol's test-firefox.sh writes user.js at launch to isolate network
		// traffic. Firefox loads prefs.js first, then applies those overrides.
		if err := os.WriteFile(filepath.Join(profile, "prefs.js"), []byte(prefs), 0600); err != nil {
			return "", err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	url := "http://" + addr + "/" + suite + "/index.html"
	if filepath.Base(suite) == "apptest" {
		url = "http://" + addr + "/apptest/index.html"
	}
	cmd := exec.CommandContext(ctx, bin, "--headless", "--no-remote", "--profile", profile, url)
	cmd.Env = append(os.Environ(), "MOZ_HEADLESS=1")
	if err := cmd.Start(); err != nil {
		return "", err
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	select {
	case r := <-results:
		return r, nil
	case <-ctx.Done():
		return "", fmt.Errorf("no result within %s", budget)
	}
}

func firstLine(s string) string { l, _, _ := strings.Cut(s, "\n"); return l }

func indent(s string) string {
	_, rest, _ := strings.Cut(s, "\n")
	return "    " + strings.ReplaceAll(rest, "\n", "\n    ")
}
