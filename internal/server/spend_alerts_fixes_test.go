package server

import (
	"testing"

	"github.com/burnspring/garth/internal/store"
)

// The on/off switch sends {id, enabled}; an edit that changes the line
// starts afresh; a percent of no budget is refused (B12, B36, B52).
func TestAlertSwitchEditAndNoBudget(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	h.st.PutModel(ctx, store.Model{ID: "m-default", Label: "Default", Enabled: true, InputPerMTok: 1, OutputPerMTok: 5})
	dana := h.as("dana")
	pid := dana.project("Hello")
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	tok := h.live(x.ID)
	if rec := callModel(h.gateway(), tok.Token, "m-default"); rec.Code != 200 {
		t.Fatalf("call: %d %s", rec.Code, rec.Body)
	}

	dana.must(400, "POST", "/api/alerts", map[string]any{"scope": "self", "metric": "day", "threshold": 80, "unit": "budget_pct", "channels": []string{"in_app"}}, nil)

	var r alertRuleOut
	dana.must(200, "POST", "/api/alerts", map[string]any{"scope": "self", "metric": "day", "threshold": 1, "unit": "usd", "channels": []string{"in_app"}}, &r)
	if !r.Firing {
		t.Fatalf("not firing: %+v", r)
	}
	dana.must(200, "PUT", "/api/alerts/"+r.ID, map[string]any{"id": r.ID, "enabled": false}, &r)
	if r.Enabled || r.Metric != "day" || r.Threshold != 1 {
		t.Fatalf("after switch: %+v", r)
	}
	dana.must(200, "PUT", "/api/alerts/"+r.ID, map[string]any{"enabled": true, "threshold": 100}, &r)
	if !r.Enabled || r.Firing {
		t.Fatalf("after edit: %+v", r)
	}
	if f, _ := h.st.Firing(ctx); len(f[r.ID]) != 0 {
		t.Fatalf("old firing state kept: %v", f)
	}
}

// A project's spend never answers for another project (B13).
func TestProjectSpendStaysInItsProject(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	h.st.PutModel(ctx, store.Model{ID: "m-default", Label: "Default", Enabled: true, InputPerMTok: 1, OutputPerMTok: 5})
	dana, bob := h.as("dana"), h.as("bob")
	theirs := dana.project("Theirs")
	mine := bob.project("Mine")
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+theirs+"/sessions", nil, &x)
	if rec := callModel(h.gateway(), h.live(x.ID).Token, "m-default"); rec.Code != 200 {
		t.Fatalf("call: %d %s", rec.Code, rec.Body)
	}
	var rep spendReport
	bob.must(200, "GET", "/api/projects/"+mine+"/spend?split=person&project="+theirs, nil, &rep)
	if rep.Total != 0 {
		t.Fatalf("bob sees another project's spend: %+v", rep)
	}
}
