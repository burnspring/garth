package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"

	"github.com/burnspring/garth/internal/bedrock"
	"github.com/burnspring/garth/internal/store"
)

// gateway is a model gateway on the harness's server, in front of a fake
// Bedrock that reports fixed usage.
func (h *harness) gateway() http.Handler {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"usage":{"inputTokens":1000000,"outputTokens":100000}}`)
	}))
	h.t.Cleanup(up.Close)
	g := bedrock.New(aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider("a", "b", "")), "us-east-1", h.srv.GatewayHooks())
	g.SetEndpoint(up.URL)
	return g
}

func callModel(gw http.Handler, token, model string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/model/"+model+"/converse", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	return rec
}

func TestMeteringBudgetsAndSpend(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	// $1 in, $5 out per million: each fake call costs $1.50.
	h.st.PutModel(ctx, store.Model{ID: "m-default", Label: "Default", Enabled: true, InputPerMTok: 1, OutputPerMTok: 5})
	dana := h.as("dana")
	pid := dana.project("Hello")
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	tok := h.live(x.ID)
	gw := h.gateway()

	if rec := callModel(gw, tok.Token, "m-nope"); rec.Code != 403 {
		t.Fatalf("an unoffered model: %d", rec.Code)
	}
	for i := 0; i < 2; i++ {
		if rec := callModel(gw, tok.Token, "m-default"); rec.Code != 200 {
			t.Fatalf("call: %d %s", rec.Code, rec.Body)
		}
	}
	var use struct {
		Today, Month float64
		ByProject    []breakdown `json:"by_project"`
		Recent       []sessionRow
	}
	dana.must(200, "GET", "/api/me/usage", nil, &use)
	if use.Today != 3 || use.Month != 3 || len(use.ByProject) != 1 || use.ByProject[0].Label != "Hello" || use.Recent[0].Cost != 3 {
		t.Fatalf("usage = %+v", use)
	}
	var rep spendReport
	dana.must(200, "GET", "/api/projects/"+pid+"/spend?split=person", nil, &rep)
	if rep.Total != 3 || len(rep.Series) != 1 || rep.Series[0].Key != "dana" || rep.Series[0].Requests != 2 || len(rep.Monthly) != 12 {
		t.Fatalf("project spend = %+v", rep)
	}
	if code, body := dana.do("GET", "/api/me/spend?format=csv", nil, nil); code != 200 || !strings.Contains(body, ",Hello,3.000000") {
		t.Errorf("csv: %d %q", code, body)
	}
	dana.must(400, "GET", "/api/me/spend?from=2026-02-01&to=2026-01-01", nil, nil)

	// A $2 daily budget: warn lets the third call through, block stops it.
	root := h.as("root")
	root.must(200, "PATCH", "/api/admin/users/dana", map[string]any{"daily_budget": 2}, nil)
	if rec := callModel(gw, tok.Token, "m-default"); rec.Code != 200 {
		t.Fatalf("warn mode blocked: %d", rec.Code)
	}
	h.st.PutSetting(ctx, "policies", map[string]any{"on_budget_exceeded": "block"})
	rec := callModel(gw, tok.Token, "m-default")
	if rec.Code != 429 || !strings.Contains(rec.Body.String(), "budget_exceeded") || !strings.Contains(rec.Body.String(), "daily budget") {
		t.Fatalf("block mode: %d %s", rec.Code, rec.Body)
	}

	var ov struct {
		Today        float64
		LiveSessions int                         `json:"live_sessions"`
		PerMinute    []struct{ Cost float64 }    `json:"per_minute"`
		TopUsers     []struct{ Username string } `json:"top_users"`
	}
	root.must(200, "GET", "/api/admin/overview", nil, &ov)
	if ov.Today != 4.5 || len(ov.PerMinute) != 60 || len(ov.TopUsers) != 1 || ov.TopUsers[0].Username != "dana" {
		t.Fatalf("overview = %+v", ov)
	}
	var models []modelOut
	root.must(200, "GET", "/api/admin/models", nil, &models)
	if len(models) != 2 || !models[0].IsDefault || models[0].MonthCost != 4.5 {
		t.Fatalf("models = %+v", models)
	}
	root.must(400, "PATCH", "/api/admin/models/m-default", map[string]any{"enabled": false}, nil)
	root.must(200, "PATCH", "/api/admin/models/m-other", map[string]any{"is_default": true}, &models)
	root.must(200, "DELETE", "/api/admin/models/m-default", nil, &models)
	if len(models) != 1 || models[0].ID != "m-other" {
		t.Fatalf("after remove: %+v", models)
	}
	var detail map[string]any
	root.must(200, "GET", "/api/admin/users/dana", nil, &detail)
	if detail["month_cost"].(float64) != 4.5 || detail["daily_budget"].(float64) != 2 {
		t.Fatalf("detail = %v", detail)
	}
}
