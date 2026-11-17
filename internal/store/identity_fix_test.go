package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// B17: names that slug alike stay distinct groups; a group made with an
// old-style id keeps it.
func TestOIDCGroupsDoNotCollapse(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	a, _ := s.UpsertUser(ctx, "alice")
	b, _ := s.UpsertUser(ctx, "bob")
	if err := s.exec(ctx, `INSERT INTO groups (id, name, source, created_by, created_at) VALUES ('oidc-old', 'legacy', 'oidc', 'sign-in', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncOIDCGroups(ctx, a.ID, []string{"eng.admins", "légacy", "legacy"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncOIDCGroups(ctx, b.ID, []string{"eng-admins", "lègacy"}); err != nil {
		t.Fatal(err)
	}
	ids := func(id int64) map[string]string {
		gs, err := s.UserGroups(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, g := range gs {
			out[g.Name] = g.ID
		}
		return out
	}
	ag, bg := ids(a.ID), ids(b.ID)
	if ag["legacy"] != "oidc-old" {
		t.Errorf("old group's id changed: %v", ag)
	}
	for n, id := range ag {
		for m, id2 := range bg {
			if id == id2 {
				t.Errorf("%q and %q share group %s", n, m, id)
			}
		}
	}
	if len(ag) != 3 || len(bg) != 2 {
		t.Errorf("alice %v, bob %v", ag, bg)
	}
}

// B15: a name bound to another subject is not silently shared.
func TestBindSubjectTaken(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_, _ = s.UpsertUser(ctx, "dana")
	if err := s.BindSubject(ctx, "dana", "idp|1"); err != nil {
		t.Fatal(err)
	}
	if err := s.BindSubject(ctx, "dana", "idp|1"); err != nil {
		t.Fatalf("rebinding the same subject: %v", err)
	}
	if err := s.BindSubject(ctx, "dana", "idp|2"); !errors.Is(err, ErrSubjectTaken) {
		t.Fatalf("other subject: %v", err)
	}
}

// B59: refusing a person a project was shared with meanwhile works.
func TestDeleteUserWithShare(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	alice, _ := s.UpsertUser(ctx, "alice")
	if err := s.CreateProject(ctx, Project{ID: "aa", Name: "p", OwnerID: alice.ID, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMembers(ctx, "aa", alice.ID, []Member{{Username: "pat", Role: RoleViewer}}); err != nil {
		t.Fatal(err)
	}
	pat, err := s.UserByName(ctx, "pat")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, pat.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserByName(ctx, "pat"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pat still there: %v", err)
	}
	// One who owns a project is kept.
	if err := s.DeleteUser(ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserByName(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
}
