package gitsvc

import (
	"os"
	"testing"
)

// The hooks exec the binary that serves the push, here this test binary.
func TestMain(m *testing.M) {
	RunHook()
	os.Exit(m.Run())
}
