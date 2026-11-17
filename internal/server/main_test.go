package server

import (
	"os"
	"testing"

	"github.com/burnspring/garth/internal/gitsvc"
)

// The hooks exec the binary that serves the push, here this test binary.
func TestMain(m *testing.M) {
	gitsvc.RunHook()
	os.Exit(m.Run())
}
