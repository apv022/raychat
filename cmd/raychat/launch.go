package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Started by hand (no SOL_API: Sol did not launch it), raychat is only a launcher. Raychat
// always runs as a Sol app, so Sol serves it at its own app origin and supervises the one
// backend; a second listener of our own would be a different URL with a different origin.
// `raychat web` (also `open`, or no argument) registers this build with Sol when it is not
// installed yet, then asks Sol to open it. `raychat install` only registers (or updates) it.

// solCLI runs `sol <args>` and returns its stdout; tests replace it.
type solCLI func(args ...string) ([]byte, error)

func execSol(bin string) solCLI {
	return func(args ...string) ([]byte, error) {
		cmd := exec.Command(bin, args...)
		cmd.Stderr = os.Stderr
		return cmd.Output()
	}
}

// findSol returns the sol binary: $SOL_BIN, then PATH, then ~/.local/bin/sol.
func findSol() (string, error) {
	if b := os.Getenv("SOL_BIN"); b != "" {
		return b, nil
	}
	if p, err := exec.LookPath("sol"); err == nil {
		return p, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".local", "bin", "sol")
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", errors.New("Sol is not installed (no `sol` on PATH): install Sol first, then run this again")
}

// installed reports whether Sol lists the raychat app.
func installed(sol solCLI) (bool, error) {
	out, err := sol("apps", "--json")
	if err != nil {
		return false, err
	}
	var apps []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(out, &apps); err != nil {
		return false, err
	}
	for _, a := range apps {
		if a.ID == "raychat" {
			return true, nil
		}
	}
	return false, nil
}

// launch implements the standalone commands. pkg is the directory holding app.json and the
// binary (the unpacked release or build/raychat-app). It returns what to print.
func launch(sol solCLI, pkg string, args []string) (string, error) {
	cmd := "web"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "web", "open", "install":
	default:
		return "", fmt.Errorf("unknown command %q; use: raychat web | raychat install", cmd)
	}
	ok, err := installed(sol)
	if err != nil {
		// Sol's daemon may simply not be running yet.
		if _, serr := sol("start"); serr != nil {
			return "", fmt.Errorf("Sol is not reachable: %w", err)
		}
		if ok, err = installed(sol); err != nil {
			return "", fmt.Errorf("Sol is not reachable: %w", err)
		}
	}
	if !ok || cmd == "install" {
		if _, err := os.Stat(filepath.Join(pkg, "app.json")); err != nil {
			return "", fmt.Errorf("no app.json next to the raychat binary (%s): run it from the unpacked release or `make package`", pkg)
		}
		if _, err := sol("app", "install", pkg); err != nil {
			return "", fmt.Errorf("sol app install: %w", err)
		}
	}
	if cmd == "install" {
		return "Raychat is installed in Sol. Open it with: sol open raychat", nil
	}
	out, err := sol("open", "raychat")
	if err != nil {
		return "", fmt.Errorf("sol open raychat: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// standalone is main's path when Sol did not launch the process.
func standalone(args []string) error {
	bin, err := findSol()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	msg, err := launch(execSol(bin), filepath.Dir(exe), args)
	if msg != "" {
		fmt.Println(msg)
	}
	return err
}
