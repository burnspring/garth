package server

import (
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

func TestToftAppLinks(t *testing.T) {
	h := newHarness(t)
	root, bob := h.as("root"), h.as("bob")
	root.must(200, "POST", "/api/admin/toft", map[string]string{"name": "Prod", "url": "https://toft.prod.example"}, nil)
	var installs []ToftInstall
	root.must(200, "GET", "/api/toft", nil, &installs)
	prod := ""
	for _, i := range installs {
		if i.Name == "Prod" {
			prod = i.ID
		}
	}
	pid := root.project("Dashboards")

	var apps []toftAppOut
	root.must(400, "POST", "/api/projects/"+pid+"/toft-apps", map[string]string{"install_id": prod, "app": "Not A Slug!"}, nil)
	root.must(400, "POST", "/api/projects/"+pid+"/toft-apps", map[string]string{"install_id": "nope", "app": "sales"}, nil)
	root.must(200, "POST", "/api/projects/"+pid+"/toft-apps", map[string]string{"install_id": prod, "app": "sales"}, &apps)
	if len(apps) != 1 || apps[0].InstallName != "Prod" || apps[0].AddedBy != "root" {
		t.Fatalf("apps = %+v", apps)
	}
	if p, _ := h.st.Project(t.Context(), pid); p.ToftInstall != prod {
		t.Fatalf("the first link didn't set the install: %q", p.ToftInstall)
	}
	// An app belongs to one project.
	other := root.project("Other")
	if body := root.must(409, "POST", "/api/projects/"+other+"/toft-apps", map[string]string{"install_id": prod, "app": "sales"}, nil); !strings.Contains(body, "Dashboards") {
		t.Fatalf("conflict: %s", body)
	}
	// Only the owner links, not an editor.
	root.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]any{{"username": "bob", "role": "editor"}}, nil)
	bob.must(403, "POST", "/api/projects/"+pid+"/toft-apps", map[string]string{"install_id": prod, "app": "x"}, nil)
	// An install with linked apps can't be removed.
	root.must(400, "DELETE", "/api/admin/toft/"+prod, nil, nil)

	type openOut struct {
		Install struct{ ID, Name string }
		Match   string
		Project *struct {
			ID        string
			CanManage bool `json:"can_manage"`
		}
		Import        bool
		ImportRefusal string `json:"import_refusal"`
	}
	var o openOut
	bob.must(200, "POST", "/api/open/toft", map[string]string{"toft": "https://TOFT.prod.example/", "app": "sales"}, &o)
	if o.Install.ID != prod || o.Match != "linked" || o.Project.ID != pid || o.Project.CanManage {
		t.Fatalf("linked: %+v", o)
	}
	bob.must(404, "POST", "/api/open/toft", map[string]string{"toft": "https://evil.example", "app": "sales"}, nil)
	bob.must(400, "POST", "/api/open/toft", map[string]string{"toft": "https://toft.prod.example", "app": "../x"}, nil)

	// An unlinked app on a project's repository finds that project.
	up := store.Project{ID: "upstream1", Name: "Billing", OwnerID: 1, UpstreamURL: "https://github.com/acme/billing.git", DefaultBranch: "main"}
	if err := h.st.CreateProject(t.Context(), up); err != nil {
		t.Fatal(err)
	}
	if err := h.st.SetProjectGroups(t.Context(), up.ID, []store.GroupGrant{{GroupID: store.EveryoneGroup, Role: store.RoleEditor}}); err != nil {
		t.Fatal(err)
	}
	o = openOut{}
	bob.must(200, "POST", "/api/open/toft", map[string]string{"toft": "https://toft.prod.example", "app": "billing", "repo": "git@github.com:acme/billing"}, &o)
	if o.Match != "repo" || o.Project == nil || o.Project.ID != up.ID {
		t.Fatalf("repo match: %+v", o)
	}
	// Otherwise it offers an import, subject to the trusted sources.
	o = openOut{}
	bob.must(200, "POST", "/api/open/toft", map[string]string{"toft": "https://toft.prod.example", "app": "new", "repo": "https://user:secret@github.com/acme/new"}, &o)
	if o.Match != "none" || !o.Import {
		t.Fatalf("import: %+v", o)
	}
	root.must(200, "PUT", "/api/admin/sources", SourcePolicy{Mode: "listed", Patterns: []string{"github.com/acme-labs/*"}}, nil)
	o = openOut{}
	bob.must(200, "POST", "/api/open/toft", map[string]string{"toft": "https://toft.prod.example", "app": "new", "repo": "https://github.com/acme/new"}, &o)
	if o.Import || o.ImportRefusal == "" {
		t.Fatalf("untrusted import offered: %+v", o)
	}

	root.must(200, "DELETE", "/api/projects/"+pid+"/toft-apps/"+prod+"/sales", nil, &apps)
	root.must(404, "DELETE", "/api/projects/"+pid+"/toft-apps/"+prod+"/sales", nil, nil)
	root.must(200, "DELETE", "/api/admin/toft/"+prod, nil, nil)
	if cleanRepo("https://user:secret@github.com/acme/new?x=1") != "https://github.com/acme/new" || cleanRepo("file:///etc") != "" {
		t.Fatal("cleanRepo")
	}
}

func TestArchiveProject(t *testing.T) {
	h := newHarness(t)
	root, bob := h.as("root"), h.as("bob")
	pid := root.project("Old")
	root.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]any{{"username": "bob", "role": "editor"}}, nil)
	bob.must(403, "POST", "/api/projects/"+pid+"/archive", nil, nil)
	var x store.Session
	bob.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	root.must(409, "POST", "/api/projects/"+pid+"/archive", nil, nil)
	bob.must(204, "DELETE", "/api/sessions/"+x.ID, nil, nil)
	var p store.Project
	root.must(200, "POST", "/api/projects/"+pid+"/archive", nil, &p)
	if p.ArchivedAt == nil {
		t.Fatal("not archived")
	}
	bob.must(200, "GET", "/api/projects/"+pid, nil, nil)
	bob.must(409, "POST", "/api/projects/"+pid+"/sessions", nil, nil)
	var rows []adminProjectOut
	root.must(200, "GET", "/api/admin/projects", nil, &rows)
	if len(rows) != 1 || rows[0].ArchivedAt == nil || rows[0].Idle {
		t.Fatalf("admin rows = %+v", rows)
	}
	root.must(200, "DELETE", "/api/projects/"+pid+"/archive", nil, &p)
	bob.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, nil)
}

// A link is matched on the app's id: a new app under a deleted app's slug is
// not the old one, while a link typed by slug (no id yet) still opens.
func TestToftAppLinkByID(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	root.must(200, "POST", "/api/admin/toft", map[string]string{"name": "Prod", "url": "https://toft.prod.example"}, nil)
	var installs []ToftInstall
	root.must(200, "GET", "/api/toft", nil, &installs)
	prod := ""
	for _, i := range installs {
		if i.Name == "Prod" {
			prod = i.ID
		}
	}
	type openOut struct {
		Match   string
		Project *struct{ ID string }
	}
	open := func(appID string) openOut {
		var o openOut
		root.must(200, "POST", "/api/open/toft", map[string]string{"toft": "https://toft.prod.example", "app": "sales", "app_id": appID}, &o)
		return o
	}

	old := root.project("Old sales")
	root.must(200, "POST", "/api/projects/"+old+"/toft-apps", map[string]string{"install_id": prod, "app": "sales", "app_id": "app-1"}, nil)
	if o := open("app-1"); o.Match != "linked" || o.Project.ID != old {
		t.Fatalf("same id: %+v", o)
	}
	// app-1 is deleted on Toft and a new app takes its slug.
	if o := open("app-2"); o.Match != "none" {
		t.Fatalf("a reused slug opened the old app's project: %+v", o)
	}
	// The new app can be linked to another project, slug and all.
	fresh := root.project("New sales")
	root.must(200, "POST", "/api/projects/"+fresh+"/toft-apps", map[string]string{"install_id": prod, "app": "sales", "app_id": "app-2"}, nil)
	if o := open("app-2"); o.Match != "linked" || o.Project.ID != fresh {
		t.Fatalf("new app: %+v", o)
	}
	root.must(409, "POST", "/api/projects/"+old+"/toft-apps", map[string]string{"install_id": prod, "app": "sales", "app_id": "app-2"}, nil)
	root.must(400, "POST", "/api/open/toft", map[string]string{"toft": "https://toft.prod.example", "app": "sales", "app_id": "../x"}, nil)

	// A link typed by slug has no id, and opens for an app with any id until
	// it learns one; once bound it opens for that one only.
	typed := root.project("Typed")
	root.must(200, "POST", "/api/projects/"+typed+"/toft-apps", map[string]string{"install_id": prod, "app": "billing"}, nil)
	var o openOut
	root.must(200, "POST", "/api/open/toft", map[string]string{"toft": "https://toft.prod.example", "app": "billing", "app_id": "app-3"}, &o)
	if o.Match != "linked" || o.Project.ID != typed {
		t.Fatalf("typed link: %+v", o)
	}
	if _, err := h.st.BindToftApp(t.Context(), typed, prod, "billing", "app-3"); err != nil {
		t.Fatal(err)
	}
	o = openOut{}
	root.must(200, "POST", "/api/open/toft", map[string]string{"toft": "https://toft.prod.example", "app": "billing", "app_id": "app-4"}, &o)
	if o.Match != "none" {
		t.Fatalf("bound link opened for another app: %+v", o)
	}
}
