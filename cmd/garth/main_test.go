package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/burnspring/garth/internal/seal"
)

// The cookie key is kept sealed; one left in the clear by an older Garth is
// sealed in place and stays the same key, so nobody is signed out.
func TestCookieKeyIsSealed(t *testing.T) {
	s := seal.Static(bytes.Repeat([]byte{7}, 32))
	path := filepath.Join(t.TempDir(), "cookie.key")
	old := bytes.Repeat([]byte{0xAB}, 32)
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	k, err := cookieKey(path, s)
	if err != nil || !bytes.Equal(k, old) {
		t.Fatalf("an existing key changed: %v", err)
	}
	onDisk, _ := os.ReadFile(path)
	if bytes.Contains(onDisk, old) || !bytes.HasPrefix(onDisk, []byte("wbs1:")) {
		t.Fatal("the key is still readable on disk")
	}
	if again, err := cookieKey(path, s); err != nil || !bytes.Equal(again, old) {
		t.Fatalf("the sealed key doesn't read back: %v", err)
	}
	if _, err := cookieKey(path, seal.Static(bytes.Repeat([]byte{9}, 32))); err == nil {
		t.Fatal("another sealing key opened it")
	}
	fresh := filepath.Join(t.TempDir(), "cookie.key")
	k1, err := cookieKey(fresh, s)
	k2, _ := cookieKey(fresh, s)
	if err != nil || len(k1) != 32 || !bytes.Equal(k1, k2) {
		t.Fatalf("a new key: %v", err)
	}
	if st, _ := os.Stat(fresh); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
}
