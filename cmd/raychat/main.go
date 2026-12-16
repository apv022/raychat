// Command raychat is Raychat as Sol runs it: it reads SOL_API and SOL_APP_TOKEN (the daemon's
// API and this app's token) and serves the UI and actions on SOL_APP_LISTEN, keeping its device
// key in SOL_APP_DATA. Install it with `sol app install <dir>` (see README.md); it is not meant
// to be started by hand: run by hand (`raychat web`), it only registers itself with Sol and runs
// `sol open raychat`, so there is one backend, supervised by Sol, at Sol's app URL.
//
// External mode (the Android APK, design/DESIGN.md "Android"): when RAYCHAT_UI_SECRET is set,
// it listens on a free loopback port instead, prints "RAYCHAT_LISTEN 127.0.0.1:<port>" as its
// first line on stdout, and serves the UI with a minimal bridge to the WebView that holds the
// secret as a cookie. New messages are reported on stdout as "RAYCHAT_NOTIFY <json Alert>" and
// read conversations as "RAYCHAT_READ <person>", for the APK's notifications. Exit status 3 means
// Sol refused the token (connect again).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/apv022/raychat"
	"github.com/apv022/sol/sdk/go/sol"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("raychat: ")
	secret := os.Getenv("RAYCHAT_UI_SECRET")
	_ = os.Unsetenv("RAYCHAT_UI_SECRET")
	if os.Getenv("SOL_API") == "" && os.Getenv("SOL_APP_TOKEN") == "" {
		// Started by hand, not by Sol: register with Sol and open Sol's Raychat URL.
		if err := standalone(os.Args[1:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	api, err := sol.FromEnv()
	if err != nil {
		log.Fatal(err)
	}
	appAPI := withAvatars(api, os.Getenv("SOL_API"), os.Getenv("SOL_APP_TOKEN"))
	_ = os.Unsetenv("SOL_APP_TOKEN")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Logs carry no secrets: the app never passes message text or keys to Logf.
	cfg := raychat.Config{Logf: log.Printf}
	if secret == "" {
		if err := raychat.New(appAPI, cfg).Run(ctx); err != nil {
			exit(err)
		}
		return
	}
	cfg.NoStreams = true // Sol cannot dial an app it did not start (calls: the other device dials)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	// The APK shows its own notifications, with the text: stdout is a pipe to the APK alone
	// (never logged), and the alert never passes through Sol.
	var outMu sync.Mutex
	say := func(line string) {
		outMu.Lock()
		defer outMu.Unlock()
		fmt.Println(line)
	}
	cfg.Notify = func(al raychat.Alert) {
		b, _ := json.Marshal(al)
		say("RAYCHAT_NOTIFY " + string(b))
	}
	cfg.Read = func(peer string) { say("RAYCHAT_READ " + peer) }
	app := raychat.New(appAPI, cfg)
	if err := app.Start(ctx); err != nil {
		exit(err)
	}
	defer app.Stop()
	addr := ln.Addr().String()
	say("RAYCHAT_LISTEN " + addr)
	if err := sol.ServeListener(ctx, ln, api, app.ExternalHandler(addr, secret)); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

// exit reports a start failure; a token Sol no longer accepts exits 3 so the APK asks to
// connect again.
func exit(err error) {
	log.Print(err)
	if errors.Is(err, sol.ErrUnauthorized) {
		os.Exit(3)
	}
	os.Exit(1)
}
