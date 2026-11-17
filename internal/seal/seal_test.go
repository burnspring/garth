package seal

import (
	"path/filepath"
	"testing"
)

func TestLocalRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seal.key")
	s, err := Local(path)
	if err != nil {
		t.Fatal(err)
	}
	v, err := SealString(s, "hunter2")
	if err != nil || v == "hunter2" {
		t.Fatalf("seal: %q %v", v, err)
	}
	again, _ := Local(path) // the same key, read back
	got, err := OpenString(again, v)
	if err != nil || got != "hunter2" {
		t.Fatalf("open: %q %v", got, err)
	}
	other := Static(make([]byte, 32))
	if _, err := other.Open(v); err == nil {
		t.Error("another key opened the value")
	}
	if e, _ := SealString(s, ""); e != "" {
		t.Error("empty should stay empty")
	}
}
