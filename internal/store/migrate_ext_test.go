package store

import (
	"os"
	"testing"
)

// TestMigrateExisting opens a copy of a real database when one is named.
func TestMigrateExisting(t *testing.T) {
	path := os.Getenv("GARTH_MIGRATE_DB")
	if path == "" {
		t.Skip("GARTH_MIGRATE_DB not set")
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	us, err := s.Users(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d users after migration", len(us))
}
