package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func mustKey(t *testing.T) *PrivateKey {
	t.Helper()
	k, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpenEveryRecipient(t *testing.T) {
	a, b, c := mustKey(t), mustKey(t), mustKey(t)
	to := []Recipient{{"dev-a", a.Public()}, {"dev-b", b.Public()}, {"dev-c", c.Public()}}
	msg := []byte(`{"t":"msg","text":"hello"}`)
	env, err := Seal("alice/raychat/dm.bob", "id1", msg, to)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(env.CT, []byte("hello")) {
		t.Fatal("plaintext in ciphertext")
	}
	for _, r := range []struct {
		dev string
		k   *PrivateKey
	}{{"dev-a", a}, {"dev-b", b}, {"dev-c", c}} {
		pt, err := Open("alice/raychat/dm.bob", env, r.dev, r.k)
		if err != nil || !bytes.Equal(pt, msg) {
			t.Fatalf("%s: %q %v", r.dev, pt, err)
		}
	}
}

func TestOpenRefusesWrongContextDeviceAndTamper(t *testing.T) {
	a, other := mustKey(t), mustKey(t)
	env, err := Seal("ctx", "id1", []byte("secret"), []Recipient{{"dev-a", a.Public()}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open("other-ctx", env, "dev-a", a); !errors.Is(err, ErrOpen) {
		t.Fatalf("moved to another feed: %v", err)
	}
	moved := env
	moved.ID = "id2"
	if _, err := Open("ctx", moved, "dev-a", a); !errors.Is(err, ErrOpen) {
		t.Fatalf("new id: %v", err)
	}
	if _, err := Open("ctx", env, "dev-x", a); !errors.Is(err, ErrNoKey) {
		t.Fatalf("other device: %v", err)
	}
	if _, err := Open("ctx", env, "dev-a", other); !errors.Is(err, ErrNoKey) {
		t.Fatalf("other key: %v", err)
	}
	// A wrap relabelled for another device does not open there (the info binds the device).
	relabel := env
	relabel.Wraps = []Wrap{{Device: "dev-b", KeyID: env.Wraps[0].KeyID, Key: env.Wraps[0].Key}}
	if _, err := Open("ctx", relabel, "dev-b", a); !errors.Is(err, ErrOpen) {
		t.Fatalf("relabelled wrap: %v", err)
	}
	flip := env
	flip.CT = append([]byte(nil), env.CT...)
	flip.CT[0] ^= 1
	if _, err := Open("ctx", flip, "dev-a", a); !errors.Is(err, ErrOpen) {
		t.Fatalf("tampered: %v", err)
	}
}

func TestKeyRoundTripAndJSON(t *testing.T) {
	a := mustKey(t)
	raw, err := a.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParsePrivateKey(raw)
	if err != nil || !bytes.Equal(a.Public(), b.Public()) {
		t.Fatalf("round trip: %v", err)
	}
	if !ValidPublicKey(a.Public()) || ValidPublicKey([]byte("short")) {
		t.Fatal("ValidPublicKey")
	}
	env, err := Seal("ctx", "id", []byte("hi"), []Recipient{{"d", a.Public()}})
	if err != nil {
		t.Fatal(err)
	}
	j, _ := json.Marshal(env)
	var back Envelope
	if err := json.Unmarshal(j, &back); err != nil {
		t.Fatal(err)
	}
	if pt, err := Open("ctx", back, "d", b); err != nil || string(pt) != "hi" {
		t.Fatalf("after JSON: %q %v", pt, err)
	}
	if fp := Fingerprint(a.Public()); len(fp) != 29 || strings.Count(fp, " ") != 4 {
		t.Fatalf("fingerprint %q", fp)
	}
}

func TestLimits(t *testing.T) {
	a := mustKey(t)
	if _, err := Seal("c", "i", []byte("x"), nil); err == nil {
		t.Fatal("no recipients accepted")
	}
	if _, err := Seal("c", "i", make([]byte, MaxPlaintext+1), []Recipient{{"d", a.Public()}}); err == nil {
		t.Fatal("oversize accepted")
	}
	many := make([]Recipient, MaxRecipients+1)
	for i := range many {
		many[i] = Recipient{string(rune('a' + i)), a.Public()}
	}
	if _, err := Seal("c", "i", []byte("x"), many); err == nil {
		t.Fatal("too many recipients accepted")
	}
	if _, err := Open("c", Envelope{V: 2}, "d", a); !errors.Is(err, ErrOpen) {
		t.Fatal("bad version opened")
	}
}
