package server

import (
	"context"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/sandbox"
)

func TestAdminSystemStorageSandbox(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	root.project("Hello")
	var sys struct {
		Database struct{ Users, Projects int }
		Checks   []healthCheck
	}
	root.must(200, "GET", "/api/admin/system", nil, &sys)
	if sys.Database.Projects != 1 || len(sys.Checks) < 8 {
		t.Fatalf("system = %+v", sys)
	}
	for _, c := range sys.Checks {
		if c.ID == "db" && c.State != "ok" {
			t.Errorf("db check: %+v", c)
		}
	}
	var st struct {
		Disks []struct {
			SizeGB float64 `json:"size_gb"`
		}
		Repos []struct{ Branches int }
	}
	root.must(200, "GET", "/api/admin/storage", nil, &st)
	if len(st.Disks) == 0 || st.Disks[0].SizeGB == 0 || len(st.Repos) != 1 || st.Repos[0].Branches != 1 {
		t.Fatalf("storage = %+v", st)
	}
	root.must(200, "GET", "/api/admin/sandbox", nil, nil)
	h.as("bob").must(403, "GET", "/api/admin/system", nil, nil)
}

type templateSandbox struct {
	*fakeSandbox
	ts []sandbox.Template
}

func (t templateSandbox) Templates(context.Context) ([]sandbox.Template, error) { return t.ts, nil }

// The System page fails a template missing what the design promises.
func TestSandboxIsolationCheck(t *testing.T) {
	h := newHarness(t)
	check := func(ts ...sandbox.Template) healthCheck {
		h.srv.sandbox = templateSandbox{h.sb, ts}
		for _, c := range h.srv.checks(t.Context()) {
			if c.ID == "runtime" {
				return c
			}
		}
		t.Fatal("no isolation check")
		return healthCheck{}
	}
	good := sandbox.Template{ID: "garth-session", Runtime: "gvisor", ReadOnlyRoot: true, OwnNodes: true}
	if c := check(good); c.State != "ok" {
		t.Errorf("good template: %+v", c)
	}
	bad := good
	bad.ReadOnlyRoot = false
	if c := check(good, bad); c.State != "fail" || !strings.Contains(c.Detail, "read-only") {
		t.Errorf("writable root: %+v", c)
	}
	runc := good
	runc.Runtime = ""
	if c := check(runc); c.State != "fail" || !strings.Contains(c.Detail, "gVisor") {
		t.Errorf("runc: %+v", c)
	}
}
