// Package e2e is Raychat's end-to-end encryption: device keys and the sealed envelope every
// message travels in (design/DESIGN.md "Crypto"). Standard library only.
//
// Each device holds one HPKE key pair (ML-KEM-768 + X25519 hybrid, so a recorded conversation
// stays private even against a future quantum computer). A message is encrypted once with a
// fresh random content key (AES-256-GCM), and that content key is sealed with HPKE to every
// recipient device. Sol carries and stores only the envelope.
//
// Invariants:
//   - the content key is random per envelope and used once, so a random GCM nonce is safe;
//   - the content AAD binds the envelope to its context (the feed address: sender and
//     conversation) and its id, and each wrap's HPKE info also binds the recipient device, so an
//     envelope or a wrap copied anywhere else does not open;
//   - Open never returns partial plaintext, and its errors never contain key or message bytes;
//   - sender authenticity is not this package's job: the envelope sits in the sender's own Sol
//     feed, whose entries the daemon signs with the sender's device key and verifies.
package e2e

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// Suite names the algorithms of version 1, as published next to each device key.
const Suite = "hpke-mlkem768x25519-hkdfsha256-aes256gcm"

// Version is the envelope format version.
const Version = 1

// Limits that bound the work an untrusted envelope can cause.
const (
	// MaxRecipients is the most device wraps an envelope may carry.
	MaxRecipients = 32
	// MaxPlaintext is the largest plaintext Seal accepts (bytes).
	MaxPlaintext = 32 << 10
)

var (
	kem  = hpke.MLKEM768X25519()
	kdf  = hpke.HKDFSHA256()
	aead = hpke.AES256GCM()
)

// ErrNoKey means the envelope has no wrap for this device's key: it was sent before the device
// (or this key) existed.
var ErrNoKey = errors.New("e2e: not encrypted to this device")

// ErrOpen means the envelope is malformed or does not authenticate.
var ErrOpen = errors.New("e2e: envelope does not open")

// PrivateKey is one device's decryption key.
type PrivateKey struct {
	k   hpke.PrivateKey
	pub []byte
}

// Generate makes a new device key.
func Generate() (*PrivateKey, error) {
	k, err := kem.GenerateKey()
	if err != nil {
		return nil, err
	}
	return &PrivateKey{k: k, pub: k.PublicKey().Bytes()}, nil
}

// ParsePrivateKey restores a key from Bytes.
func ParsePrivateKey(b []byte) (*PrivateKey, error) {
	k, err := kem.NewPrivateKey(b)
	if err != nil {
		return nil, errors.New("e2e: bad private key")
	}
	return &PrivateKey{k: k, pub: k.PublicKey().Bytes()}, nil
}

// Bytes serialises the private key. It is a secret: store it 0600, never log it.
func (k *PrivateKey) Bytes() ([]byte, error) { return k.k.Bytes() }

// Public returns the public key bytes, which are published in the keys feed.
func (k *PrivateKey) Public() []byte { return append([]byte(nil), k.pub...) }

// KeyID is the short id of a public key: the first 8 bytes of its SHA-256, in hex.
func KeyID(pub []byte) string {
	s := sha256.Sum256(pub)
	return hex.EncodeToString(s[:8])
}

// Fingerprint is a public key's SHA-256 as five groups of five digits, for comparing keys by
// eye or voice.
func Fingerprint(pub []byte) string {
	s := sha256.Sum256(append([]byte("raychat fingerprint v1\x00"), pub...))
	out := make([]byte, 0, 29)
	for i := 0; i < 5; i++ {
		n := (uint32(s[i*4])<<24 | uint32(s[i*4+1])<<16 | uint32(s[i*4+2])<<8 | uint32(s[i*4+3])) % 100000
		if i > 0 {
			out = append(out, ' ')
		}
		out = fmt.Appendf(out, "%05d", n)
	}
	return string(out)
}

// ValidPublicKey reports whether b is a public key of this suite.
func ValidPublicKey(b []byte) bool {
	_, err := kem.NewPublicKey(b)
	return err == nil
}

// Recipient is a device to encrypt to.
type Recipient struct {
	Device string
	Public []byte
}

// Envelope is the sealed form of one message, as it is stored in a feed entry's body. []byte
// fields encode as standard base64 in JSON.
type Envelope struct {
	V     int    `json:"v"`
	ID    string `json:"id"`
	Nonce []byte `json:"n"`
	CT    []byte `json:"ct"`
	Wraps []Wrap `json:"to"`
}

// Wrap is the content key sealed to one device.
type Wrap struct {
	Device string `json:"d"`
	KeyID  string `json:"kid"`
	Key    []byte `json:"k"`
}

func contentAAD(context, id string) []byte {
	return []byte("raychat v1 content\x00" + context + "\x00" + id)
}

func wrapInfo(context, id, device string) []byte {
	return []byte("raychat v1 wrap\x00" + context + "\x00" + id + "\x00" + device)
}

// Seal encrypts plaintext to every recipient. context is the feed address the envelope will be
// stored in and id the envelope's unique id; both are needed again to open it.
func Seal(context, id string, plaintext []byte, to []Recipient) (Envelope, error) {
	if len(to) == 0 || len(to) > MaxRecipients {
		return Envelope{}, fmt.Errorf("e2e: %d recipients (1 to %d allowed)", len(to), MaxRecipients)
	}
	if len(plaintext) > MaxPlaintext {
		return Envelope{}, errors.New("e2e: message too long")
	}
	cek := make([]byte, 32)
	nonce := make([]byte, 12)
	_, _ = rand.Read(cek)
	_, _ = rand.Read(nonce)
	defer clear(cek)
	gcm, err := newGCM(cek)
	if err != nil {
		return Envelope{}, err
	}
	env := Envelope{V: Version, ID: id, Nonce: nonce, CT: gcm.Seal(nil, nonce, plaintext, contentAAD(context, id))}
	seen := map[string]bool{}
	for _, r := range to {
		if seen[r.Device] {
			continue
		}
		seen[r.Device] = true
		pk, err := kem.NewPublicKey(r.Public)
		if err != nil {
			return Envelope{}, fmt.Errorf("e2e: bad public key for device %s", r.Device)
		}
		k, err := hpke.Seal(pk, kdf, aead, wrapInfo(context, id, r.Device), cek)
		if err != nil {
			return Envelope{}, err
		}
		env.Wraps = append(env.Wraps, Wrap{Device: r.Device, KeyID: KeyID(r.Public), Key: k})
	}
	return env, nil
}

// Open decrypts an envelope as device holding key. It returns ErrNoKey when the envelope was
// not sealed to this device's key and ErrOpen when it is malformed or was tampered with.
func Open(context string, env Envelope, device string, key *PrivateKey) ([]byte, error) {
	if env.V != Version || len(env.Nonce) != 12 || len(env.Wraps) > MaxRecipients || len(env.CT) > MaxPlaintext+16 {
		return nil, ErrOpen
	}
	kid := KeyID(key.pub)
	for _, w := range env.Wraps {
		if w.Device != device || w.KeyID != kid {
			continue
		}
		cek, err := hpke.Open(key.k, kdf, aead, wrapInfo(context, env.ID, device), w.Key)
		if err != nil || len(cek) != 32 {
			return nil, ErrOpen
		}
		defer clear(cek)
		gcm, err := newGCM(cek)
		if err != nil {
			return nil, ErrOpen
		}
		pt, err := gcm.Open(nil, env.Nonce, env.CT, contentAAD(context, env.ID))
		if err != nil {
			return nil, ErrOpen
		}
		return pt, nil
	}
	return nil, ErrNoKey
}

func newGCM(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}
