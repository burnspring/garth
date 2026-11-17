package password

import (
	"strings"
	"testing"
)

func TestHashVerify(t *testing.T) {
	h, err := Hash("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$pbkdf2-sha512$i=210000$") {
		t.Fatalf("hash = %q", h)
	}
	if !Verify(h, "correct horse battery") || Verify(h, "correct horse batter") {
		t.Fatal("verify")
	}
	h2, _ := Hash("correct horse battery")
	if h == h2 {
		t.Fatal("same salt twice")
	}
	for _, bad := range []string{"", "x", "$pbkdf2-sha512$", "$pbkdf2-sha512$i=0$AA$AA", "$pbkdf2-sha512$i=1$!!$AA"} {
		if Verify(bad, "") {
			t.Errorf("verified against %q", bad)
		}
	}
}

func TestGenerate(t *testing.T) {
	a, b := Generate(), Generate()
	if len(a) != 24 || a == b || Check(a) != nil {
		t.Fatalf("generated %q %q", a, b)
	}
	if Check("short") == nil {
		t.Fatal("a 5-character password passed")
	}
}
