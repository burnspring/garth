// Package seal encrypts the secrets the control plane keeps at rest: SMTP
// passwords, Slack and OIDC client secrets, project secrets, git host tokens.
//
// A Sealer is AES-256-GCM under a data key. Local keeps that key in a file in
// the data directory (0600) — the development default, and what the System
// page reports as "local". KMS (kms.go) wraps the data key with an AWS KMS key
// so the file beside the database is useless on its own.
package seal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

type Sealer interface {
	// Seal encrypts plaintext; the result is printable and self-describing.
	Seal(plaintext []byte) (string, error)
	Open(sealed string) ([]byte, error)
	// Kind is "local" or "kms"; KeyID names the KMS key.
	Kind() string
	KeyID() string
}

const prefix = "wbs1:"

type gcmSealer struct {
	aead  cipher.AEAD
	kind  string
	keyID string
}

func fromKey(key []byte, kind, keyID string) (*gcmSealer, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("seal: key is %d bytes, want 32", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &gcmSealer{aead: aead, kind: kind, keyID: keyID}, nil
}

func (g *gcmSealer) Kind() string  { return g.kind }
func (g *gcmSealer) KeyID() string { return g.keyID }

func (g *gcmSealer) Seal(plaintext []byte) (string, error) {
	nonce := make([]byte, g.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := g.aead.Seal(nonce, nonce, plaintext, nil)
	return prefix + base64.RawStdEncoding.EncodeToString(out), nil
}

func (g *gcmSealer) Open(sealed string) ([]byte, error) {
	if !strings.HasPrefix(sealed, prefix) {
		return nil, errors.New("seal: not a sealed value")
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(sealed, prefix))
	if err != nil {
		return nil, err
	}
	n := g.aead.NonceSize()
	if len(raw) < n {
		return nil, errors.New("seal: too short")
	}
	return g.aead.Open(nil, raw[:n], raw[n:], nil)
}

// Local returns a sealer whose key lives in path, creating it on first use.
func Local(path string) (Sealer, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, key, 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return fromKey(key, "local", "")
}

// Static is a sealer over a fixed key, for tests.
func Static(key []byte) Sealer {
	s, err := fromKey(key, "local", "")
	if err != nil {
		panic(err)
	}
	return s
}

// SealString and OpenString are the common case; an empty value stays empty.
func SealString(s Sealer, v string) (string, error) {
	if v == "" {
		return "", nil
	}
	return s.Seal([]byte(v))
}

func OpenString(s Sealer, v string) (string, error) {
	if v == "" {
		return "", nil
	}
	b, err := s.Open(v)
	return string(b), err
}
