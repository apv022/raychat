package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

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
//	/__ctl/call?who=Bob                 POST {action, args}: Bob's own app runs it, JSON back
//	/__ctl/get?who=Bob&path=/file/..    GET through Bob's own app (his copy of a file)
//	/__ctl/sendfile?who=Bob&to=Alice&type=wav|png|bin&size=N&name=x&kind=voice
//	                                    Bob sends a synthetic file of that type
//	/__ctl/fail?what=send|upload&n=1    Alice's next n sends or uploads fail (a lost connection)
//	/__ctl/online?who=Bob&on=0          take a person's devices offline, or back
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
	fails      map[string]int
	tmp        string
}

func newAppServer(ctx context.Context, results chan<- string) (http.Handler, func(), error) {
	n := memsol.New()
	tmp, err := os.MkdirTemp("", "raychat-apptest")
	if err != nil {
		return nil, nil, err
	}
	s := &appServer{net: n, people: map[string]*memsol.Person{}, pics: map[string]string{}, fails: map[string]int{}, tmp: tmp}
	for _, name := range []string{"Alice", "Bob", "Carol", "Dave", "Eve"} {
		s.people[name] = n.AddPerson(name)
	}
	n.Pair(s.people["Alice"], s.people["Bob"])
	n.Pair(s.people["Alice"], s.people["Carol"])
	m, err := sol.ParseManifest(raychat.ManifestJSON)
	if err != nil {
		os.RemoveAll(tmp)
		return nil, nil, err
	}
	var apps []*raychat.App
	start := func(name string, cfg raychat.Config) (*raychat.App, error) {
		p := s.people[name]
		a := raychat.New(p.Devices[0].Client(raychat.AppID), cfg)
		p.Install(m, a.Handler())
		// Calls: the other device's backend reaches this one over a Sol stream (in Sol, the
		// app's handler accepts it; memsol hands it over directly).
		p.OnDial(raychat.AppID, a.ServeStream)
		return a, a.Start(ctx)
	}
	stop := func() {
		for _, a := range apps {
			a.Stop()
		}
		os.RemoveAll(tmp)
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
			if r.URL.Path == "/_sol/v1/actions/call" && s.failNext(w, r) {
				return
			}
			r.Header.Set("Authorization", "Bearer "+tok)
			bridge.ServeHTTP(w, r)
		case r.URL.Path == "/upload" && r.Method == "PUT" && s.take("upload"):
			io.Copy(io.Discard, r.Body) // read it all, so the browser sees an answer and not a reset
			http.Error(w, `{"error":{"code":"unavailable","message":"connection lost"}}`, http.StatusBadGateway)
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
	_, err := s.callAs(owner, "raychat.send", map[string]any{"to": to, "text": text})
	return err
}

// callAs runs an action of the owner's own app and returns its JSON output.
func (s *appServer) callAs(owner, action string, args any) ([]byte, error) {
	body, _ := json.Marshal(args)
	rec := s.as(owner, "POST", "/_sol/actions/"+action, bytes.NewReader(body))
	if rec.Code != 200 {
		return nil, fmt.Errorf("%s: %d %s", action, rec.Code, rec.Body.String())
	}
	return rec.Body.Bytes(), nil
}

// as makes a request of the owner's own app, as the owner on their first device.
func (s *appServer) as(owner, method, path string, body io.Reader) *httptest.ResponseRecorder {
	p := s.people[owner]
	r := httptest.NewRequest(method, path, body)
	r.Header.Set("Sol-Person", p.ID)
	r.Header.Set("Sol-Device", p.Devices[0].ID)
	r.Header.Set("Sol-Self", "1")
	rec := httptest.NewRecorder()
	s.apps[owner].Handler().ServeHTTP(rec, r)
	return rec
}

func (s *appServer) take(what string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fails[what] <= 0 {
		return false
	}
	s.fails[what]--
	return true
}

// failNext answers Alice's raychat.send with a lost connection when a failure is queued.
func (s *appServer) failNext(w http.ResponseWriter, r *http.Request) bool {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	r.Body = io.NopCloser(bytes.NewReader(b))
	var in struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(b, &in) != nil || in.Action != "raychat.send" || !s.take("send") {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadGateway)
	io.WriteString(w, `{"error":{"code":"unavailable","message":"connection lost"}}`)
	return true
}

// synthetic writes a file of a kind the browser can show or play: a two-second tone, a
// picture, or random bytes.
func synthetic(dir, kind, name string, size int) (string, error) {
	var b []byte
	switch kind {
	case "wav":
		const rate, secs = 8000, 2
		pcm := make([]byte, rate*secs*2)
		for i := 0; i < rate*secs; i++ {
			v := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/rate) * (0.4 + 0.6*math.Abs(math.Sin(float64(i)/1500))))
			binary.LittleEndian.PutUint16(pcm[2*i:], uint16(v))
		}
		h := make([]byte, 44)
		copy(h, "RIFF")
		binary.LittleEndian.PutUint32(h[4:], uint32(36+len(pcm)))
		copy(h[8:], "WAVEfmt ")
		binary.LittleEndian.PutUint32(h[16:], 16)
		binary.LittleEndian.PutUint16(h[20:], 1)
		binary.LittleEndian.PutUint16(h[22:], 1)
		binary.LittleEndian.PutUint32(h[24:], rate)
		binary.LittleEndian.PutUint32(h[28:], rate*2)
		binary.LittleEndian.PutUint16(h[32:], 2)
		binary.LittleEndian.PutUint16(h[34:], 16)
		copy(h[36:], "data")
		binary.LittleEndian.PutUint32(h[40:], uint32(len(pcm)))
		b = append(h, pcm...)
	case "png":
		img := image.NewRGBA(image.Rect(0, 0, 120, 80))
		for y := 0; y < 80; y++ {
			for x := 0; x < 120; x++ {
				img.Set(x, y, color.RGBA{uint8(x * 2), uint8(y * 3), 180, 255})
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return "", err
		}
		b = buf.Bytes()
	default:
		b = make([]byte, size)
		for i := range b {
			b[i] = byte(i*7 + i/251)
		}
	}
	p := filepath.Join(dir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(name)))
	return p, os.WriteFile(p, b, 0o600)
}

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
	case "online":
		if p == nil {
			break
		}
		p.SetOnline(q.Get("on") != "0")
	case "fail":
		n, _ := strconv.Atoi(q.Get("n"))
		s.mu.Lock()
		s.fails[q.Get("what")] = n
		s.mu.Unlock()
		fmt.Fprintln(w, "ok")
		return
	case "call", "get", "sendfile":
		if p == nil || s.apps[q.Get("who")] == nil {
			break
		}
		owner := q.Get("who")
		var out []byte
		var err error
		switch strings.TrimPrefix(r.URL.Path, "/__ctl/") {
		case "call":
			var in struct {
				Action string          `json:"action"`
				Args   json.RawMessage `json:"args"`
			}
			if err = json.NewDecoder(r.Body).Decode(&in); err == nil {
				out, err = s.callAs(owner, in.Action, in.Args)
			}
		case "get":
			rec := s.as(owner, "GET", q.Get("path"), nil)
			for k, v := range rec.Header() {
				w.Header()[k] = v
			}
			w.WriteHeader(rec.Code)
			w.Write(rec.Body.Bytes())
			return
		case "sendfile":
			size, _ := strconv.Atoi(q.Get("size"))
			var path string
			if path, err = synthetic(s.tmp, q.Get("type"), q.Get("name"), size); err == nil {
				args := map[string]any{"to": s.people[q.Get("to")].ID, "path": path, "name": q.Get("name")}
				if k := q.Get("kind"); k != "" {
					args["kind"] = k
				}
				if d, _ := strconv.Atoi(q.Get("dur")); d > 0 {
					args["duration_ms"] = d
				}
				if t := q.Get("text"); t != "" {
					args["text"] = t
				}
				out, err = s.callAs(owner, "raychat.send", args)
			}
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
		return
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
