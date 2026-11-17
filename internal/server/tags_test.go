package server

import (
	"testing"

	"github.com/burnspring/garth/internal/store"
)

func TestTagsAndCostByTag(t *testing.T) {
	h := newHarness(t)
	root, dana := h.as("root"), h.as("dana")
	h.as("bob")
	h.as("carol")
	h.as("erin")

	// Only administrators manage tags; keys are checked.
	dana.must(403, "POST", "/api/admin/tags", map[string]any{"key": "cost-center"}, nil)
	root.must(400, "POST", "/api/admin/tags", map[string]any{"key": "Cost Center"}, nil)
	var tags []store.Tag
	root.must(200, "POST", "/api/admin/tags", map[string]any{"key": "cost-center", "description": "Finance's cost centers", "cost_allocation": true}, &tags)
	root.must(200, "POST", "/api/admin/tags", map[string]any{"key": "location"}, &tags)
	root.must(400, "POST", "/api/admin/tags", map[string]any{"key": "location"}, nil)

	// Values: on people directly, on groups, and on Everyone as the default.
	root.must(400, "PUT", "/api/admin/users/dana/tags", map[string]string{"nope": "x"}, nil)
	root.must(400, "PUT", "/api/admin/users/dana/tags", map[string]string{"cost-center": " "}, nil)
	root.must(200, "PUT", "/api/admin/users/dana/tags", map[string]string{"cost-center": "4410", "location": "Leeds"}, nil)
	dana.must(403, "PUT", "/api/admin/users/dana/tags", map[string]string{}, nil)
	var a, b store.Group
	root.must(201, "POST", "/api/groups", map[string]any{"name": "A"}, &a)
	root.must(201, "POST", "/api/groups", map[string]any{"name": "B"}, &b)
	root.must(200, "PATCH", "/api/groups/"+a.ID, map[string]any{"members": []map[string]string{{"username": "root", "role": "manager"}, {"username": "dana", "role": "member"}, {"username": "bob", "role": "member"}, {"username": "carol", "role": "member"}}}, nil)
	root.must(200, "PATCH", "/api/groups/"+b.ID, map[string]any{"members": []map[string]string{{"username": "root", "role": "manager"}, {"username": "carol", "role": "member"}}}, nil)
	root.must(200, "PUT", "/api/admin/groups/"+a.ID+"/tags", map[string]string{"cost-center": "5500"}, &a)
	if a.Tags["cost-center"] != "5500" {
		t.Fatalf("group tags = %v", a.Tags)
	}
	root.must(200, "PUT", "/api/admin/groups/"+b.ID+"/tags", map[string]string{"cost-center": "6600"}, nil)
	root.must(200, "PUT", "/api/admin/groups/"+store.EveryoneGroup+"/tags", map[string]string{"cost-center": "1000"}, nil)

	// dana: own 4410 beats group A. bob: A's 5500. carol: A and B, split.
	// erin: no group of her own, so Everyone's 1000. root: in A and B too.
	pid := root.project("P")
	for _, c := range []struct {
		who  string
		cost float64
	}{{"dana", 10}, {"bob", 20}, {"carol", 40}, {"erin", 8}} {
		u := mustUser(t, h, c.who)
		if err := h.st.RecordCall(t.Context(), store.Call{SessionID: "s-" + c.who, UserID: u.ID, ProjectID: pid, Model: "m-default", Cost: c.cost, Status: 200}); err != nil {
			t.Fatal(err)
		}
	}
	var rep spendReport
	root.must(200, "GET", "/api/admin/spend?split=tag:cost-center", nil, &rep)
	got := map[string]float64{}
	for _, x := range rep.Series {
		got[x.Label] = x.Cost
	}
	want := map[string]float64{"4410": 10, "5500": 40, "6600": 20, "1000": 8}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("by cost-center: %v, want %v", got, want)
		}
	}
	if rep.Total != 78 {
		t.Fatalf("total = %v", rep.Total)
	}

	// Without Everyone's default, erin is Untagged.
	root.must(200, "PUT", "/api/admin/groups/"+store.EveryoneGroup+"/tags", map[string]string{}, nil)
	root.must(200, "GET", "/api/admin/spend?split=tag:cost-center", nil, &rep)
	for _, x := range rep.Series {
		got[x.Label] = x.Cost
	}
	if got[store.Untagged] != 8 {
		t.Fatalf("untagged = %v", got)
	}

	// Only a cost-allocation tag splits spend, and only the organization's.
	root.must(400, "GET", "/api/admin/spend?split=tag:location", nil, nil)
	root.must(400, "GET", "/api/me/spend?split=tag:cost-center", nil, nil)
	root.must(200, "PATCH", "/api/admin/tags/location", map[string]any{"cost_allocation": true}, nil)
	root.must(200, "GET", "/api/admin/spend?split=tag:location", nil, nil)

	// Listing counts and values; deleting takes the values with it.
	root.must(200, "GET", "/api/admin/tags", nil, &tags)
	if len(tags) != 2 || tags[0].Key != "cost-center" || tags[0].People != 1 || tags[0].Groups != 2 || len(tags[0].Values) != 3 {
		t.Fatalf("tags = %+v", tags)
	}
	root.must(204, "DELETE", "/api/admin/tags/cost-center", nil, nil)
	aID := a.ID
	a = store.Group{}
	root.must(200, "GET", "/api/groups/"+aID, nil, &a)
	if len(a.Tags) != 0 {
		t.Fatalf("after delete: %v", a.Tags)
	}
	root.must(400, "GET", "/api/admin/spend?split=tag:cost-center", nil, nil)
}
