package openrouter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/bedrock"
)

type hooks struct {
	calls []bedrock.Call
}

func (h *hooks) Resolve(_ context.Context, tok string) (bedrock.Caller, bool) {
	return bedrock.Caller{SessionID: "s1", Username: "dana"}, tok == "session-token"
}

func (h *hooks) Admit(_ context.Context, _ bedrock.Caller, model string) error {
	if model == "vendor/forbidden" {
		return &bedrock.Refusal{Status: http.StatusForbidden, Message: "not offered"}
	}
	return nil
}

func (h *hooks) Record(_ context.Context, _ bedrock.Caller, c bedrock.Call) {
	h.calls = append(h.calls, c)
}

func TestGateway(t *testing.T) {
	var got map[string]json.RawMessage
	var auth string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		got = nil
		_ = json.Unmarshal(b, &got)
		if strings.Contains(string(got["stream"]), "true") {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
			io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":120,\"completion_tokens\":7,\"prompt_tokens_details\":{\"cached_tokens\":100},\"cost\":0}}\n\n")
			io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":50,"completion_tokens":5,"cost":0.0012}}`)
	}))
	defer up.Close()
	h := &hooks{}
	gw := httptest.NewServer(New("sk-or-REAL", up.URL, h))
	defer gw.Close()

	post := func(path, tok, body string) (*http.Response, string) {
		req, _ := http.NewRequest(http.MethodPost, gw.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}

	if r, _ := post("/chat/completions", "wrong", `{"model":"a/b"}`); r.StatusCode != 401 {
		t.Fatalf("bad token: %d", r.StatusCode)
	}
	if r, _ := post("/keys", "session-token", `{}`); r.StatusCode != 404 {
		t.Fatalf("other API: %d", r.StatusCode)
	}
	if r, body := post("/chat/completions", "session-token", `{"model":"vendor/forbidden"}`); r.StatusCode != 403 || !strings.Contains(body, "not offered") {
		t.Fatalf("refused model: %d %s", r.StatusCode, body)
	}
	if len(h.calls) != 0 {
		t.Fatalf("refused calls were metered: %+v", h.calls)
	}

	// A plain answer: the real key goes up, the fallback list doesn't, the
	// reported cost is metered.
	r, body := post("/chat/completions", "session-token", `{"model":"vendor/m:free","models":["vendor/other"],"messages":[]}`)
	if r.StatusCode != 200 || !strings.Contains(body, "hi") {
		t.Fatalf("answer: %d %s", r.StatusCode, body)
	}
	if auth != "Bearer sk-or-REAL" {
		t.Fatalf("upstream auth = %q", auth)
	}
	if _, ok := got["models"]; ok {
		t.Fatal("the fallback model list reached OpenRouter")
	}
	c := h.calls[0]
	if c.Model != "vendor/m:free" || c.Usage.Input != 50 || c.Usage.Output != 5 || c.ReportedCost == nil || *c.ReportedCost != 0.0012 {
		t.Fatalf("metered = %+v", c)
	}

	// A stream: usage asked for, read from the last event, cache split out.
	r, body = post("/chat/completions", "session-token", `{"model":"vendor/m:free","stream":true,"messages":[]}`)
	if r.StatusCode != 200 || !strings.Contains(body, "[DONE]") || r.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %s", r.StatusCode, body)
	}
	if string(got["stream_options"]) != `{"include_usage":true}` {
		t.Fatalf("stream_options = %s", got["stream_options"])
	}
	c = h.calls[1]
	if c.Usage.Input != 20 || c.Usage.CacheRead != 100 || c.Usage.Output != 7 || c.ReportedCost == nil || *c.ReportedCost != 0 {
		t.Fatalf("stream metered = %+v", c)
	}
}

func TestCatalog(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[
			{"id":"z/paid","name":"Zed","context_length":200000,"pricing":{"prompt":"0.000003","completion":"0.000015"},"supported_parameters":["tools"]},
			{"id":"a/free:free","name":"Alpha (free)","context_length":32000,"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["temperature"]}]}`)
	}))
	defer up.Close()
	ms, err := NewCatalog("k", up.URL).Models(context.Background())
	if err != nil || len(ms) != 2 {
		t.Fatalf("models = %+v %v", ms, err)
	}
	if ms[0].ID != "a/free:free" || !ms[0].Free || ms[0].Tools {
		t.Fatalf("free one = %+v", ms[0])
	}
	if ms[1].InputPerMTok != 3 || ms[1].OutputPerMTok != 15 || ms[1].Free || !ms[1].Tools {
		t.Fatalf("paid one = %+v", ms[1])
	}
}
