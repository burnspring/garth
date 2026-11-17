package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectVisibility(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	alice, _ := s.UpsertUser(ctx, "alice")
	bob, _ := s.UpsertUser(ctx, "bob")
	carol, _ := s.UpsertUser(ctx, "carol")

	if err := s.CreateProject(ctx, Project{ID: "aa", Name: "private", OwnerID: alice.ID, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateProject(ctx, Project{ID: "bb", Name: "shared", OwnerID: alice.ID, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMembers(ctx, "bb", alice.ID, []Member{{Username: "bob", Role: RoleEditor}, {Username: "dave", Role: RoleViewer}, {Username: "alice", Role: RoleViewer}}); err != nil {
		t.Fatal(err)
	}

	names := func(u User) map[string]string {
		ps, err := s.ProjectsFor(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, p := range ps {
			out[p.Name] = p.Role
		}
		return out
	}
	if got := names(alice); got["private"] != RoleOwner || got["shared"] != RoleOwner {
		t.Errorf("alice sees %v, want owner of both (listing herself as a member must not demote her)", got)
	}
	if got := names(bob); len(got) != 1 || got["shared"] != RoleEditor {
		t.Errorf("bob sees %v, want only shared as editor", got)
	}
	if got := names(carol); len(got) != 0 {
		t.Errorf("carol sees %v, want nothing", got)
	}
	if _, err := s.ProjectFor(ctx, "aa", bob.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob reading alice's private project: err = %v, want ErrNotFound", err)
	}
	dave, err := s.UserByName(ctx, "dave")
	if err != nil {
		t.Fatalf("sharing with a name that never signed in should create it: %v", err)
	}
	if p, err := s.ProjectFor(ctx, "bb", dave.ID); err != nil || p.Role != RoleViewer || !p.Shared {
		t.Errorf("dave on shared: %+v, %v", p, err)
	}
	if err := s.SetMembers(ctx, "bb", alice.ID, []Member{{Username: "bob", Role: "admin"}}); err == nil {
		t.Error("an unknown role was accepted")
	}
}

func TestSessionToken(t *testing.T) {
	ctx := context.Background()
	s, _ := Open(filepath.Join(t.TempDir(), "t.db"))
	defer s.Close()
	u, _ := s.UpsertUser(ctx, "alice")
	_ = s.CreateProject(ctx, Project{ID: "aa", Name: "p", OwnerID: u.ID, DefaultBranch: "main"})
	_ = s.CreateSession(ctx, Session{ID: "s1", ProjectID: "aa", UserID: u.ID, Branch: "session/alice/s1", Claim: "garth-s1", Token: "tok", State: SessionRunning})
	if x, err := s.SessionByToken(ctx, "tok"); err != nil || x.ID != "s1" {
		t.Fatalf("live token: %+v %v", x, err)
	}
	_ = s.SetSessionState(ctx, "s1", SessionStopped, "")
	if _, err := s.SessionByToken(ctx, "tok"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a stopped session's token still resolves: %v", err)
	}
}

// A session from before tokens were hashed keeps working, and afterwards
// nothing in the table is the token itself.
func TestSessionTokensAreHashed(t *testing.T) {
	ctx := context.Background()
	s, _ := Open(filepath.Join(t.TempDir(), "t.db"))
	defer s.Close()
	u, _ := s.UpsertUser(ctx, "alice")
	_ = s.CreateProject(ctx, Project{ID: "aa", Name: "p", OwnerID: u.ID, DefaultBranch: "main"})
	// As an older Garth wrote them.
	for _, r := range [][2]string{{"live", SessionRunning}, {"gone", SessionStopped}} {
		if _, err := s.DB().Exec(`INSERT INTO sessions (id, project_id, user_id, branch, claim, token, state, created_at) VALUES (?, 'aa', ?, 'b', 'c', ?, ?, 0)`, r[0], u.ID, "tok-"+r[0], r[1]); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.CreateSession(ctx, Session{ID: "new", ProjectID: "aa", UserID: u.ID, Branch: "b2", Claim: "c2", Token: "tok-new", TokenSealed: "sealed:tok-new", State: SessionRunning})
	sealed := 0
	if err := s.HashSessionTokens(ctx, func(v string) (string, error) { sealed++; return "sealed:" + v, nil }); err != nil {
		t.Fatal(err)
	}
	if sealed != 1 {
		t.Errorf("sealed %d tokens, want the one live", sealed)
	}
	if err := s.HashSessionTokens(ctx, func(v string) (string, error) { t.Error("converted twice"); return v, nil }); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{"tok-live", "tok-new"} {
		x, err := s.SessionByToken(ctx, tok)
		if err != nil || x.TokenSealed != "sealed:"+tok {
			t.Errorf("%s: %+v %v", tok, x, err)
		}
	}
	var n int
	_ = s.DB().QueryRow(`SELECT count(*) FROM sessions WHERE token IN ('tok-live','tok-gone','tok-new')`).Scan(&n)
	if n != 0 {
		t.Errorf("%d rows hold a token in the clear", n)
	}
}

func TestDatabaseIsOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = s.Audit(context.Background(), "a", "x", "y", "z")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		fi, err := os.Stat(path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if m := fi.Mode().Perm(); m != 0o600 {
			t.Errorf("%s: %o", suffix, m)
		}
	}
}

// A deleted project keeps its name and owner, a person's or a group's, for
// the spend reports.
func TestDeletedProjectKeepsItsLabel(t *testing.T) {
	ctx := context.Background()
	s, _ := Open(filepath.Join(t.TempDir(), "t.db"))
	u, _ := s.EnsureUser(ctx, "ada")
	if err := s.CreateGroup(ctx, Group{ID: "g1", Name: "Platform", Source: "local"}, u.ID); err != nil {
		t.Fatal(err)
	}
	s.CreateProject(ctx, Project{ID: "p1", Name: "Mine", OwnerID: u.ID, DefaultBranch: "main"})
	s.CreateProject(ctx, Project{ID: "p2", Name: "Ours", OwnerID: u.ID, OwnerGroupID: "g1", DefaultBranch: "main"})
	s.CreateProject(ctx, Project{ID: "p3", Name: "Live", OwnerID: u.ID, DefaultBranch: "main"})
	for _, id := range []string{"p1", "p2"} {
		if err := s.DeleteProject(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ProjectLabels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]ProjectLabel{
		"p1": {Name: "Mine", Owner: "ada", Deleted: true},
		"p2": {Name: "Ours", Owner: "Platform", OwnerIsGroup: true, Deleted: true},
		"p3": {Name: "Live", Owner: "ada"},
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s = %+v, want %+v", id, got[id], w)
		}
	}
}

// The activity log's filters: kinds (any of several prefixes), a search over
// every field, leaving Garth's own out, and continuing from an event.
func TestAuditFilters(t *testing.T) {
	ctx := context.Background()
	s, _ := Open(filepath.Join(t.TempDir(), "t.db"))
	for _, e := range [][4]string{
		{"ada", "session.start", "Shop", "session/ada/1"},
		{"garth", "session.stop", "Shop", "past the age limit"},
		{"ada", "policy.change", "policies", "warm_sandboxes: 3"},
		{"bob", "model.add", "claude", "100% off_peak"},
		{"bob", "user.sign_in", "bob", ""},
	} {
		s.Audit(ctx, e[0], e[1], e[2], e[3])
	}
	actions := func(q AuditQuery) string {
		evs, err := s.AuditEvents(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range evs {
			out = append(out, e.Action)
		}
		return strings.Join(out, " ")
	}
	if got := actions(AuditQuery{Actions: []string{"policy.", "model."}}); got != "model.add policy.change" {
		t.Errorf("kinds: %q", got)
	}
	if got := actions(AuditQuery{Actions: []string{"session."}, NotActor: "garth"}); got != "session.start" {
		t.Errorf("without Garth: %q", got)
	}
	if got := actions(AuditQuery{Search: "WARM"}); got != "policy.change" {
		t.Errorf("search: %q", got)
	}
	if got := actions(AuditQuery{Search: "100%"}); got != "model.add" {
		t.Errorf("a %% in the search is literal: %q", got)
	}
	if got := actions(AuditQuery{Search: "off_"}); got != "model.add" {
		t.Errorf("an _ in the search is literal: %q", got)
	}
	page, _ := s.AuditEvents(ctx, AuditQuery{Limit: 2})
	if got := actions(AuditQuery{BeforeID: page[1].ID}); got != "policy.change session.stop session.start" {
		t.Errorf("after the first page: %q", got)
	}
}
