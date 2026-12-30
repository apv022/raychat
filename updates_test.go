package raychat

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/apv022/sol/sdk/go/sol"
)

// The Android registration is deliberately narrower than the desktop app.
// Pin the public release identities independently of the packaged manifests.
func TestUpdateDeclarations(t *testing.T) {
	want := sol.UpdateSource{Method: "github-channel", Repository: "apv022/raychat", Publisher: "bja6x4jgzws63iiuez76niakqnlhqcryyhtb5vbtxkbrw2r3k3tq", Format: "sol-app"}
	desktop, err := sol.ParseManifest(ManifestJSON)
	if err != nil {
		t.Fatal(err)
	}
	if desktop.ID != "raychat" || desktop.Exec != "raychat" || desktop.Updates == nil || *desktop.Updates != want || !slices.Equal(desktop.Scopes, []string{"feeds", "blobs", "people", "dial", "inbox", "actions"}) || desktop.PairedUI {
		t.Fatal("desktop identity, permissions or channel changed")
	}
	data, err := os.ReadFile("android/res/raw/sol_connect.json")
	if err != nil {
		t.Fatal(err)
	}
	var mobile sol.Manifest
	if err = json.Unmarshal(data, &mobile); err != nil {
		t.Fatal(err)
	}
	want.Format = "apk"
	want.Package = "app.raychat"
	want.Cert = "4f2d2d0bbb2df01e7ee047f0c4cb69c0a55ba270fe08995c3192878fcf6370ea"
	if mobile.ID != desktop.ID || mobile.Name != desktop.Name || mobile.Description != desktop.Description || mobile.Updates == nil || *mobile.Updates != want ||
		!slices.Equal(mobile.Scopes, []string{"feeds", "blobs", "people", "dial", "inbox"}) || mobile.PairedUI || mobile.UI != "" || len(mobile.Actions)+len(mobile.Folders)+len(mobile.Reads)+len(mobile.Android) != 0 {
		t.Fatal("Android identity, permissions or channel changed")
	}
	// Sol supplies the verified calling package. Raychat supplies versionName.
	mobile.Exec, mobile.Version = "external:android:"+want.Package, desktop.Version
	if err := mobile.Validate(); err != nil {
		t.Fatal(err)
	}
	mobile.Exec = "external:android:app.other"
	if mobile.Validate() == nil {
		t.Fatal("accepted a different package")
	}
}
