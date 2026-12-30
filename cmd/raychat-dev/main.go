// Command raychat-dev runs Raychat against an in-memory Sol so the UI can be tried in a browser
// without a daemon: Alice and Bob, paired, each running their own Raychat on their own address
// with a short conversation already in it, and Carol, paired with Alice, who has not opened
// Raychat (so she shows as not ready). Write in one window and watch it arrive in the other.
// The memsol fake is served at /_sol/ on each origin, where the real daemon's bridge is.
//
//	go run ./cmd/raychat-dev    # Alice http://127.0.0.1:8793/  Bob http://127.0.0.1:8794/
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"strings"

	"github.com/apv022/raychat"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func main() {
	alice := flag.String("addr", "127.0.0.1:8793", "address of Alice's UI")
	bob := flag.String("bob", "127.0.0.1:8794", "address of Bob's UI (empty to skip)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *alice, *bob); err != nil {
		log.Fatal(err)
	}
}

type user struct {
	p   *memsol.Person
	app *raychat.App
	c   *memsol.Client
}

func run(ctx context.Context, aliceAddr, bobAddr string) error {
	n := memsol.New()
	a, b, carol := n.AddPerson("Alice"), n.AddPerson("Bob"), n.AddPerson("Carol")
	n.Pair(a, b)
	n.Pair(a, carol)
	m, err := sol.ParseManifest(raychat.ManifestJSON)
	if err != nil {
		return err
	}
	var users []*user
	for _, p := range []*memsol.Person{a, b} {
		c := p.Devices[0].Client(raychat.AppID)
		app := raychat.New(c, raychat.Config{Logf: log.Printf})
		p.Install(m, app.Handler())
		p.OnDial(raychat.AppID, app.ServeStream) // calls: the other backend reaches this one over a Sol stream
		if err := app.Start(ctx); err != nil {
			return err
		}
		defer app.Stop()
		users = append(users, &user{p, app, c})
	}
	if err := seed(users[0], users[1]); err != nil {
		return err
	}
	var servers []*http.Server
	for i, addr := range []string{aliceAddr, bobAddr} {
		if addr == "" {
			continue
		}
		u := users[i]
		bridge := http.StripPrefix("/_sol", memsol.NewServer(n))
		tok := u.c.Token()
		front := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/_sol/v1/") {
				r.Header.Set("Authorization", "Bearer "+tok)
				bridge.ServeHTTP(w, r)
				return
			}
			r.Header.Set("Sol-Person", u.p.ID)
			r.Header.Set("Sol-Device", u.p.Devices[0].ID)
			r.Header.Set("Sol-Self", "1")
			u.app.Handler().ServeHTTP(w, r)
		})
		srv := &http.Server{Addr: addr, Handler: front}
		servers = append(servers, srv)
		go func() {
			if err := srv.ListenAndServe(); err != nil && ctx.Err() == nil {
				log.Print(err)
			}
		}()
	}
	fmt.Printf("Raychat dev UI is running (keys live in memory: a restart starts fresh).\n  Alice  http://%s/\n", aliceAddr)
	if bobAddr != "" {
		fmt.Printf("  Bob    http://%s/\n", bobAddr)
	}
	fmt.Println("Ctrl-C to stop.")
	<-ctx.Done()
	for _, s := range servers {
		_ = s.Close()
	}
	return nil
}

// do runs an action on a user's app through its handler, as the person's own device.
func (u *user) do(name string, args map[string]any) (map[string]any, error) {
	body, _ := json.Marshal(args)
	r := httptest.NewRequest("POST", "/_sol/actions/"+name, bytes.NewReader(body))
	r.Header.Set("Sol-Person", u.p.ID)
	r.Header.Set("Sol-Device", u.p.Devices[0].ID)
	r.Header.Set("Sol-Self", "1")
	w := httptest.NewRecorder()
	u.app.Handler().ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 {
		return nil, fmt.Errorf("%s: %s", name, w.Body.String())
	}
	return out, nil
}

func seed(alice, bob *user) error {
	steps := []struct {
		u    *user
		to   string
		text string
	}{
		{alice, "Bob", "Are we still on for climbing tomorrow?"},
		{bob, "Alice", "Yes! 6pm at the usual place."},
		{bob, "Alice", "Bring the spare harness if you can"},
		{alice, "Bob", "Will do. This is all end-to-end encrypted by the way: Sol only ever carries ciphertext."},
	}
	for _, s := range steps {
		if _, err := s.u.do("raychat.send", map[string]any{"to": s.to, "text": s.text}); err != nil {
			return err
		}
	}
	_, err := alice.do("raychat.mark_read", map[string]any{"with": "Bob"})
	return err
}
