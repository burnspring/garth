package server

import (
	"testing"

	"github.com/burnspring/garth/internal/store"
)

func TestAlertsFireOnceAndReachTheBell(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	h.st.PutModel(ctx, store.Model{ID: "m-default", Label: "Default", Enabled: true, InputPerMTok: 1, OutputPerMTok: 5})
	root, dana := h.as("root"), h.as("dana")
	pid := dana.project("Hello")
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	tok := h.live(x.ID)
	gw := h.gateway()

	// dana: $2 today, her own rule; root: 80% of a $5 daily budget for everyone.
	var mine alertRuleOut
	dana.must(200, "POST", "/api/alerts", map[string]any{"scope": "self", "metric": "day", "threshold": 2, "unit": "usd", "channels": []string{"in_app"}}, &mine)
	dana.must(403, "POST", "/api/alerts", map[string]any{"scope": "org", "metric": "day", "threshold": 2, "unit": "usd", "channels": []string{"in_app"}, "audience": "admins"}, nil)
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"default_user_daily_budget": 5}, nil)
	var each alertRuleOut
	root.must(200, "POST", "/api/alerts", map[string]any{"scope": "each_user", "metric": "day", "threshold": 80, "unit": "budget_pct", "channels": []string{"in_app"}, "audience": "both"}, &each)
	root.must(400, "POST", "/api/alerts", map[string]any{"scope": "org", "metric": "rate", "threshold": 50, "unit": "budget_pct", "channels": []string{"in_app"}, "audience": "admins"}, nil)

	for i := 0; i < 3; i++ { // $4.50
		if rec := callModel(gw, tok.Token, "m-default"); rec.Code != 200 {
			t.Fatalf("call %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	if tot, _ := h.st.Total(ctx, store.UsageFilter{}); tot.Cost != 4.5 {
		t.Fatalf("total = %v", tot.Cost)
	}
	h.srv.EvaluateAlerts(ctx)
	h.srv.EvaluateAlerts(ctx) // still over: no second event

	var bell []map[string]any
	dana.must(200, "GET", "/api/me/notifications", nil, &bell)
	if len(bell) != 2 || bell[0]["read"] != false {
		t.Fatalf("dana's bell = %v", bell)
	}
	var mineNow []alertRuleOut
	dana.must(200, "GET", "/api/me/alerts", nil, &mineNow)
	if len(mineNow) != 1 || !mineNow[0].Firing || mineNow[0].Current != 4.5 || mineNow[0].LastFired == nil {
		t.Fatalf("dana's rules = %+v", mineNow)
	}
	var rules []alertRuleOut
	root.must(200, "GET", "/api/admin/alerts", nil, &rules)
	if len(rules) != 1 || rules[0].LimitUSD != 4 || !rules[0].Firing {
		t.Fatalf("admin rules = %+v", rules)
	}
	var rootBell []map[string]any
	root.must(200, "GET", "/api/me/notifications", nil, &rootBell)
	if len(rootBell) != 1 || rootBell[0]["subject"] != "dana" {
		t.Fatalf("root's bell = %v", rootBell)
	}
	dana.must(200, "POST", "/api/me/notifications/read", nil, nil)
	dana.must(200, "GET", "/api/me/notifications", nil, &bell)
	if bell[0]["read"] != true {
		t.Fatal("not marked read")
	}
	root.must(403, "DELETE", "/api/alerts/"+mine.ID, nil, nil)
	dana.must(200, "DELETE", "/api/alerts/"+mine.ID, nil, nil)
}
