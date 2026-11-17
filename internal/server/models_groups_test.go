package server

import (
	"testing"

	"github.com/burnspring/garth/internal/bedrock"
	"github.com/burnspring/garth/internal/store"
)

func TestModelsLimitedToGroups(t *testing.T) {
	h := newHarness(t)
	root, dana, bob := h.as("root"), h.as("dana"), h.as("bob")
	var g store.Group
	root.must(201, "POST", "/api/groups", map[string]string{"name": "Research"}, &g)
	root.must(200, "PATCH", "/api/groups/"+g.ID, map[string]any{"members": []map[string]string{{"username": "root", "role": "manager"}, {"username": "dana", "role": "member"}}}, nil)

	root.must(400, "PATCH", "/api/admin/models/m-default", map[string]any{"groups": []string{g.ID}}, nil)
	root.must(400, "PATCH", "/api/admin/models/m-other", map[string]any{"groups": []string{"nope"}}, nil)
	root.must(200, "PATCH", "/api/admin/models/m-other", map[string]any{"groups": []string{g.ID}}, nil)

	avail := func(c *client) map[string]bool {
		var ms []modelChoice
		c.must(200, "GET", "/api/models", nil, &ms)
		out := map[string]bool{}
		for _, m := range ms {
			out[m.ID] = m.Available
		}
		return out
	}
	if a := avail(dana); !a["m-other"] || !a["m-default"] {
		t.Fatalf("dana: %v", a)
	}
	if a := avail(bob); a["m-other"] || !a["m-default"] {
		t.Fatalf("bob: %v", a)
	}
	bobU, _ := h.st.UserByName(t.Context(), "bob")
	danaU, _ := h.st.UserByName(t.Context(), "dana")
	m := meter{h.srv}
	if err := m.Admit(t.Context(), bedrock.Caller{UserID: bobU.ID}, "m-other"); err == nil {
		t.Fatal("the gateway let bob use a group's model")
	}
	if err := m.Admit(t.Context(), bedrock.Caller{UserID: danaU.ID}, "m-other"); err != nil {
		t.Fatal(err)
	}
	if got := h.srv.modelFor(t.Context(), bobU, "m-other"); got != "m-default" {
		t.Fatalf("bob's session model = %s", got)
	}
	// Asking puts a notice in the administrators' bell.
	dana.must(409, "POST", "/api/models/m-other/request", nil, nil)
	bob.must(200, "POST", "/api/models/m-other/request", map[string]string{"reason": "evals"}, nil)
	var bell []store.AlertEvent
	root.must(200, "GET", "/api/me/notifications", nil, &bell)
	if len(bell) != 1 || bell[0].Text != "bob asks to use m-other: “evals”" || bell[0].Link != "/admin/models" {
		t.Fatalf("bell = %+v", bell)
	}
	var history []store.AlertEvent
	root.must(200, "GET", "/api/admin/alerts/events", nil, &history)
	if len(history) != 0 {
		t.Fatalf("a notice is in the alert history: %+v", history)
	}
	root.must(200, "PATCH", "/api/admin/models/m-other", map[string]any{"groups": []string{}}, nil)
	if a := avail(bob); !a["m-other"] {
		t.Fatal("back to everyone")
	}
}

func TestSpendByGroup(t *testing.T) {
	h := newHarness(t)
	root, dana := h.as("root"), h.as("dana")
	var a, b store.Group
	root.must(201, "POST", "/api/groups", map[string]string{"name": "A"}, &a)
	root.must(201, "POST", "/api/groups", map[string]string{"name": "B"}, &b)
	for _, g := range []store.Group{a, b} {
		root.must(200, "PATCH", "/api/groups/"+g.ID, map[string]any{"members": []map[string]string{{"username": "root", "role": "manager"}, {"username": "dana", "role": "member"}}}, nil)
	}
	pid := dana.project("P")
	danaU, _ := h.st.UserByName(t.Context(), "dana")
	if err := h.st.RecordCall(t.Context(), store.Call{SessionID: "s", UserID: danaU.ID, ProjectID: pid, Model: "m-default", Cost: 4, Status: 200}); err != nil {
		t.Fatal(err)
	}
	var rep spendReport
	root.must(200, "GET", "/api/admin/spend?split=group", nil, &rep)
	got := map[string]float64{}
	for _, x := range rep.Series {
		got[x.Label] = x.Cost
	}
	if rep.Total != 4 || got["A"] != 2 || got["B"] != 2 {
		t.Fatalf("by group: total %v %v", rep.Total, got)
	}
	dana.must(403, "GET", "/api/admin/spend", nil, nil)
}

func TestGroupDefaultsAndBulkAdd(t *testing.T) {
	h := newHarness(t)
	root, dana := h.as("root"), h.as("dana")
	h.as("bob")
	_ = h.st.PatchUser(t.Context(), mustUser(t, h, "bob").ID, store.UserPatch{Email: ptr("bob@example.com")})
	var g store.Group
	root.must(201, "POST", "/api/groups", map[string]string{"name": "Analysts"}, &g)
	var res struct {
		Added   []string
		Skipped []struct{ Name, Why string }
	}
	root.must(200, "POST", "/api/groups/"+g.ID+"/members", map[string]string{"names": "dana, Bob@example.com\nghost@example.com root bad!name"}, &res)
	if len(res.Added) != 2 || res.Added[0] != "dana" || res.Added[1] != "bob" || len(res.Skipped) != 3 {
		t.Fatalf("bulk add: %+v", res)
	}
	dana.must(403, "POST", "/api/groups/"+g.ID+"/members", map[string]string{"names": "carol"}, nil)
	dana.must(403, "PUT", "/api/admin/groups/"+g.ID+"/defaults", map[string]any{"default_model": "m-other"}, nil)
	root.must(400, "PUT", "/api/admin/groups/"+g.ID+"/defaults", map[string]any{"default_model": "nope"}, nil)
	root.must(200, "PUT", "/api/admin/groups/"+g.ID+"/defaults", map[string]any{"default_model": "m-other", "member_budget": 50, "member_daily_budget": 5}, nil)
	du := mustUser(t, h, "dana")
	if m := h.srv.modelFor(t.Context(), du, ""); m != "m-other" {
		t.Fatalf("group default model = %s", m)
	}
	day, month := h.srv.userBudgets(t.Context(), du)
	if day == nil || *day != 5 || month == nil || *month != 50 {
		t.Fatalf("group budgets = %v %v", day, month)
	}
}

func mustUser(t *testing.T, h *harness, name string) store.User {
	u, err := h.st.UserByName(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
