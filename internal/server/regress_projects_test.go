package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

func TestOwningGroupSerialisesLowercase(t *testing.T) {
	b, _ := json.Marshal(extrasOut{OwnerGroup: &ownerGroup{"g1", "Data"}})
	if !strings.Contains(string(b), `"owner_group":{"id":"g1","name":"Data"}`) {
		t.Errorf("extras = %s", b)
	}
}

func TestShareWithRecordedOwnerOfGroupProject(t *testing.T) {
	h := newHarness(t)
	dana := h.as("dana")
	pid := dana.project("Warehouse")
	var g store.Group
	dana.must(201, "POST", "/api/groups", map[string]string{"name": "Data platform"}, &g)
	dana.must(200, "POST", "/api/projects/"+pid+"/transfer", map[string]string{"group_id": g.ID}, nil)
	var out []store.Member
	dana.must(200, "PUT", "/api/projects/"+pid+"/members", []map[string]string{{"username": "dana", "role": "editor"}}, &out)
	if len(out) != 1 || out[0].Username != "dana" {
		t.Fatalf("members = %+v", out)
	}
}

func TestCreateProjectRefusals(t *testing.T) {
	h := newHarness(t)
	dana := h.as("dana")
	// A share that is refused leaves no project behind.
	dana.must(400, "POST", "/api/projects", map[string]any{"name": "X", "members": []map[string]string{{"username": "bob", "role": "admin"}}}, nil)
	var list []projectOut
	dana.must(200, "GET", "/api/projects", nil, &list)
	if len(list) != 0 {
		t.Fatalf("projects = %+v", list)
	}
	// No credential in an upstream URL.
	dana.must(400, "POST", "/api/projects", map[string]any{"name": "Y", "upstream_url": "https://x-access-token:ghp_secret@github.com/acme/lib.git"}, nil)
	dana.must(400, "POST", "/api/projects", map[string]any{"name": "Y", "upstream_url": "https://ghp_secret@github.com/acme/lib.git"}, nil)
}

// git keeps a trailing U+00A0 in a ref name; the check must too.
func TestPushedRefsKeepsUnicodeSpace(t *testing.T) {
	pkt := func(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }
	z := strings.Repeat("0", 40)
	body := pkt(z+" "+strings.Repeat("a", 40)+" refs/heads/session/dana/x \x00report-status") + "0000PACK"
	refs, err := pushedRefs([]byte(body), false)
	if err != nil || len(refs) != 1 || refs[0].name != "refs/heads/session/dana/x " {
		t.Fatalf("refs = %+v %v", refs, err)
	}
}
