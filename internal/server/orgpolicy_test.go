package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

func TestOrgPolicy(t *testing.T) {
	h := newHarness(t)
	root, dana := h.as("root"), h.as("dana")
	pol := root.project("Org policy")
	work := dana.project("App")

	// Only administrators pick it; only a hosted, live project can be it.
	dana.must(403, "PUT", "/api/admin/org-policy", map[string]string{"project_id": pol}, nil)
	root.must(404, "PUT", "/api/admin/org-policy", map[string]string{"project_id": "nope"}, nil)
	var st orgPolicyOut
	root.must(200, "PUT", "/api/admin/org-policy", map[string]string{"project_id": pol}, &st)
	if st.Project == nil || st.Project.ID != pol || st.Error != "" || st.Commit == "" {
		t.Fatalf("state = %+v", st)
	}

	// Everyone signed in may read it; it can't be archived, deleted, or
	// have owner-only merges turned off.
	var pr struct{ Project projectOut }
	dana.must(200, "GET", "/api/projects/"+pol, nil, &pr)
	if pr.Project.Role != store.RoleViewer {
		t.Fatalf("dana's role = %q", pr.Project.Role)
	}
	// ...but it isn't in her projects: it's not one she works in. Its owner
	// still has it listed.
	listed := func(c *client) bool {
		var ps []projectOut
		c.must(200, "GET", "/api/projects", nil, &ps)
		for _, p := range ps {
			if p.ID == pol {
				return true
			}
		}
		return false
	}
	if listed(dana) || !listed(root) {
		t.Fatalf("listed for dana %v, for its owner %v", listed(dana), listed(root))
	}
	root.must(409, "POST", "/api/projects/"+pol+"/archive", nil, nil)
	root.must(409, "DELETE", "/api/projects/"+pol, nil, nil)
	root.must(400, "PATCH", "/api/projects/"+pol+"/settings", map[string]any{"owner_merges_instructions": false}, nil)

	// A baseline arrives through a confirmed merge of policy/.
	var x store.Session
	root.must(201, "POST", "/api/projects/"+pol+"/sessions", nil, &x)
	h.pushBranch(pol, x.Branch, map[string]string{
		"policy/base/SYSTEM.md":                "Never put customer data in fixtures.\n",
		"policy/base/skills/org-look/SKILL.md": "---\nname: org-look\ndescription: The org's look.\n---\nUse our colors.\n",
		"policy/base/skills/org-look/logo.png": "\x89PNG\r\n\x1a\n\x00\x00binary",
		"policy/base/prompts/review.md":        "Review this.\n",
	})
	var conflict map[string]any
	code, body := root.do("POST", "/api/sessions/"+x.ID+"/merge", map[string]any{}, nil)
	if code != 409 || !strings.Contains(body, "policy/base/SYSTEM.md") {
		t.Fatalf("unconfirmed merge = %d %s", code, body)
	}
	_ = json.Unmarshal([]byte(body), &conflict)
	head, _ := conflict["head"].(string)
	root.must(200, "POST", "/api/sessions/"+x.ID+"/merge", map[string]any{"confirm_instructions": true, "head": head}, nil)
	root.must(200, "GET", "/api/admin/org-policy", nil, &st)
	if st.Error != "" || !st.System || len(st.Skills) != 1 || st.Skills[0] != "org-look" || len(st.Prompts) != 1 || st.LastChange == nil {
		t.Fatalf("after merge = %+v", st)
	}

	// A baseline that would break is refused at the merge, with the reason.
	h.pushBranch(pol, x.Branch, map[string]string{"policy/base/skills/toft-cli/SKILL.md": "---\ndescription: mine\n---\n"}, true)
	code, body = root.do("POST", "/api/sessions/"+x.ID+"/merge", map[string]any{"confirm_instructions": true, "head": h.git.BranchHead(t.Context(), pol, x.Branch)}, nil)
	if code != 422 || !strings.Contains(body, "built-in skill") {
		t.Fatalf("bad baseline merge = %d %s", code, body)
	}
	h.pushBranch(pol, x.Branch, map[string]string{"policy/base/tool.bin": "\x00\x01\x02"}, true)
	code, body = root.do("POST", "/api/sessions/"+x.ID+"/merge", map[string]any{"confirm_instructions": true, "head": h.git.BranchHead(t.Context(), pol, x.Branch)}, nil)
	if code != 422 {
		t.Fatalf("binary in baseline merge = %d %s", code, body)
	}

	// A new session fixes the commit and gets the baseline in its init.
	var y store.Session
	dana.must(201, "POST", "/api/projects/"+work+"/sessions", nil, &y)
	if y.PolicyProject != pol || y.PolicyCommit != st.Commit {
		t.Fatalf("session policy = %q@%q, want %q@%q", y.PolicyProject, y.PolicyCommit, pol, st.Commit)
	}
	live, _ := h.st.Session(t.Context(), y.ID)
	m, err := h.srv.initFor(t.Context(), live)
	if err != nil || m.Policy == nil || !strings.Contains(m.Policy.System, "customer data") || len(m.Policy.Files) != 3 {
		t.Fatalf("init policy = %+v, %v", m.Policy, err)
	}
	var ins instructionsOut
	dana.must(200, "GET", "/api/sessions/"+y.ID+"/instructions", nil, &ins)
	if ins.Org == nil || ins.Org.Commit != st.Commit || ins.Org.ProjectName != "Org policy" {
		t.Fatalf("instructions = %+v", ins)
	}

	// The policy project's audit trail says who set it and when it applied.
	evs, _ := h.st.AuditEvents(t.Context(), store.AuditQuery{})
	var set, started bool
	for _, e := range evs {
		set = set || (e.Action == "policy.project" && e.Detail == "set")
		started = started || (e.Action == "session.start" && strings.Contains(e.Detail, "org policy "+st.Commit[:10]))
	}
	if !set || !started {
		t.Fatalf("audit: set=%v started=%v", set, started)
	}

	// Unreadable: sessions don't start, and say why.
	_ = h.git.Remove(pol)
	carol := h.as("carol")
	other := carol.project("Other")
	code, body = carol.do("POST", "/api/projects/"+other+"/sessions", nil, nil)
	if code != 503 || !strings.Contains(body, "org policy couldn't be read") {
		t.Fatalf("start with unreadable policy = %d %s", code, body)
	}

	// Cleared: no org layer, as before.
	root.must(200, "PUT", "/api/admin/org-policy", map[string]string{"project_id": ""}, &st)
	if st.Project != nil {
		t.Fatalf("cleared = %+v", st)
	}
	var z store.Session
	carol.must(201, "POST", "/api/projects/"+other+"/sessions", nil, &z)
	if z.PolicyCommit != "" {
		t.Fatalf("session after clearing = %+v", z)
	}
}
