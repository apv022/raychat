package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeSol struct {
	calls     []string
	apps      string
	installed bool
	down      bool
}

func (f *fakeSol) run(args ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "start":
		f.down = false
	case "apps":
		if f.down {
			return nil, os.ErrNotExist
		}
		if f.installed {
			return []byte(`[{"id":"files"},{"id":"raychat"}]`), nil
		}
		return []byte(`[{"id":"files"}]`), nil
	case "app":
		f.installed = true
	}
	return nil, nil
}

func pkgDir(t *testing.T) string {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "app.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestLaunchInstallsOnceThenOpens(t *testing.T) {
	f := &fakeSol{}
	pkg := pkgDir(t)
	if _, err := launch(f.run, pkg, []string{"web"}); err != nil {
		t.Fatal(err)
	}
	if _, err := launch(f.run, pkg, nil); err != nil {
		t.Fatal(err)
	}
	want := "apps --json|app install " + pkg + "|open raychat|apps --json|open raychat"
	if got := strings.Join(f.calls, "|"); got != want {
		t.Fatalf("calls %q, want %q", got, want)
	}
}

func TestLaunchStartsDaemon(t *testing.T) {
	f := &fakeSol{down: true, installed: true}
	if _, err := launch(f.run, pkgDir(t), []string{"open"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, "|"); got != "apps --json|start|apps --json|open raychat" {
		t.Fatal(got)
	}
}

func TestLaunchErrors(t *testing.T) {
	f := &fakeSol{}
	if _, err := launch(f.run, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "app.json") {
		t.Fatalf("missing app.json: %v", err)
	}
	if _, err := launch(f.run, pkgDir(t), []string{"bogus"}); err == nil {
		t.Fatal("unknown command accepted")
	}
}

func TestInstallUpdatesInPlace(t *testing.T) {
	f := &fakeSol{installed: true}
	if _, err := launch(f.run, pkgDir(t), []string{"install"}); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 2 || !strings.HasPrefix(f.calls[1], "app install ") {
		t.Fatal(f.calls)
	}
}
