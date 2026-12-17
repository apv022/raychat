package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/apv022/raychat"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
	"github.com/apv022/sol/sdk/js"
	"github.com/apv022/sol/ui/kit"
)

// appServer serves the real Raychat (its backend on an in-memory Sol, as Alice) at "/", the way
// Sol serves an app origin, for suites in ui/apptest: those pages drive the app in an iframe
// and change the world through /__ctl/. Everything is synthetic; nothing touches a real Sol.
//
//	/__ctl/ids                          JSON: person ids of Bob, Carol, Dave, Eve
//	/__ctl/rename?who=Bob&name=Robert   Sol now shows that person under another name
//	/__ctl/avatar?who=Bob&url=/x        ... and with this picture ("" removes it)
//	/__ctl/pair?who=Eve                 pair Alice with a person who was a stranger
//
// Alice talks with Bob (ready, a short conversation); Carol is paired but has not opened
// Raychat; Dave is a stranger; Eve is one until /__ctl/pair.
type appServer struct {
	net        *memsol.Network
	people     map[string]*memsol.Person
	mu         sync.Mutex
	pics       map[string]string
	holdEvents chan struct{}
	app        *raychat.App
	apps       map[string]*raychat.App
}

func newAppServer(ctx context.Context, results chan<- string) (http.Handler, func(), error) {
	n := memsol.New()
	s := &appServer{net: n, people: map[string]*memsol.Person{}, pics: map[string]string{}}
	for _, name := range []string{"Alice", "Bob", "Carol", "Dave", "Eve"} {
		s.people[name] = n.AddPerson(name)
	}
	n.Pair(s.people["Alice"], s.people["Bob"])
	n.Pair(s.people["Alice"], s.people["Carol"])
	m, err := sol.ParseManifest(raychat.ManifestJSON)
	if err != nil {
		return nil, nil, err
	}
	var apps []*raychat.App
	start := func(name string, cfg raychat.Config) (*raychat.App, error) {
		p := s.people[name]
		a := raychat.New(p.Devices[0].Client(raychat.AppID), cfg)
		p.Install(m, a.Handler())
		return a, a.Start(ctx)
	}
	stop := func() {
		for _, a := range apps {
			a.Stop()
		}
	}
	if s.app, err = start("Alice", raychat.Config{Avatar: s.avatar}); err != nil {
		return nil, nil, err
	}
	apps = append(apps, s.app)
	bob, err := start("Bob", raychat.Config{})
	if err != nil {
		stop()
		return nil, nil, err
	}
	apps = append(apps, bob)
	s.apps = map[string]*raychat.App{"Alice": s.app, "Bob": bob}
	for _, step := range [][3]string{{"Bob", "Alice", "synthetic hello from bob"}, {"Alice", "Bob", "synthetic reply from alice"}} {
		if err := s.send(step[0], step[1], step[2]); err != nil {
			stop()
			return nil, nil, err
		}
	}
	alice := s.people["Alice"]
	bridge := http.StripPrefix("/_sol", memsol.NewServer(n))
	tok := alice.Devices[0].Client(raychat.AppID).Token()
	kitFiles := http.StripPrefix("/kit/", http.FileServerFS(kit.FS))
	tests := http.StripPrefix("/apptest/", http.FileServer(http.Dir("ui/apptest")))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "style-src 'self'")
		switch {
		case r.URL.Path == "/__result" && r.Method == "POST":
			b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			select {
			case results <- string(b):
			default:
			}
		case strings.HasPrefix(r.URL.Path, "/__ctl/"):
			s.ctl(w, r)
		case strings.HasPrefix(r.URL.Path, "/apptest/"):
			tests.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/kit/"):
			kitFiles.ServeHTTP(w, r)
		case r.URL.Path == "/sol.js":
			http.ServeFileFS(w, r, js.FS, "sol.js")
		case strings.HasPrefix(r.URL.Path, "/_sol/v1/"):
			if r.URL.Path == "/_sol/v1/events" && r.URL.Query().Get("people") == "1" {
				s.mu.Lock()
				hold := s.holdEvents
				s.mu.Unlock()
				if hold != nil {
					select {
					case <-hold:
					case <-r.Context().Done():
						return
					}
				}
			}
			r.Header.Set("Authorization", "Bearer "+tok)
			bridge.ServeHTTP(w, r)
		default:
			r.Header.Set("Sol-Person", alice.ID)
			r.Header.Set("Sol-Device", alice.Devices[0].ID)
			r.Header.Set("Sol-Self", "1")
			s.app.Handler().ServeHTTP(w, r)
		}
	}), stop, nil
}

func (s *appServer) avatar(person string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pics[person]
}

// send writes a message through the owner's own action handler.
func (s *appServer) send(owner, to, text string) error {
	p := s.people[owner]
	body, _ := json.Marshal(map[string]any{"to": to, "text": text})
	r, _ := http.NewRequest("POST", "/_sol/actions/raychat.send", strings.NewReader(string(body)))
	r.Header.Set("Sol-Person", p.ID)
	r.Header.Set("Sol-Device", p.Devices[0].ID)
	r.Header.Set("Sol-Self", "1")
	rec := &recorder{h: http.Header{}}
	s.apps[owner].Handler().ServeHTTP(rec, r)
	if rec.code != 0 && rec.code != 200 {
		return fmt.Errorf("send: %d", rec.code)
	}
	return nil
}

type recorder struct {
	h    http.Header
	code int
}

func (r *recorder) Header() http.Header         { return r.h }
func (r *recorder) Write(b []byte) (int, error) { return len(b), nil }
func (r *recorder) WriteHeader(c int)           { r.code = c }

func (s *appServer) ctl(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := s.people[q.Get("who")]
	switch strings.TrimPrefix(r.URL.Path, "/__ctl/") {
	case "hold-events":
		s.mu.Lock()
		if s.holdEvents == nil {
			s.holdEvents = make(chan struct{})
		}
		s.mu.Unlock()
		return
	case "resume-events":
		s.mu.Lock()
		if s.holdEvents != nil {
			close(s.holdEvents)
			s.holdEvents = nil
		}
		s.mu.Unlock()
		return
	case "ids":
		ids := map[string]string{}
		for name, p := range s.people {
			ids[name] = p.ID
		}
		_ = json.NewEncoder(w).Encode(ids)
		return
	case "rename":
		if p == nil {
			break
		}
		p.Rename(q.Get("name"))
	case "avatar":
		if p == nil {
			break
		}
		s.mu.Lock()
		s.pics[p.ID] = q.Get("url")
		s.mu.Unlock()
		s.net.Pair(s.people["Alice"], s.people["Bob"])
	case "pair":
		if p == nil {
			break
		}
		s.net.Pair(s.people["Alice"], p)
	default:
		http.NotFound(w, r)
		return
	}
	if p == nil {
		http.Error(w, "no such person", 400)
		return
	}
	fmt.Fprintln(w, "ok")
}
