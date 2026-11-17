package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/openrouter"
	"github.com/burnspring/garth/internal/store"
)

func TestOpenRouter(t *testing.T) {
	var upstreamKey string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			io.WriteString(w, `{"data":[{"id":"meta/llama:free","name":"Llama (free)","context_length":131072,"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["tools"]}]}`)
		case "/chat/completions":
			upstreamKey = r.Header.Get("Authorization")
			io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":40,"completion_tokens":4,"cost":0.25}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()
	h := newHarness(t)
	root, dana := h.as("root"), h.as("dana")

	// Not set up: it says so, and nothing can be added.
	var cat openRouterCatalogOut
	root.must(200, "GET", "/api/admin/models/openrouter", nil, &cat)
	if cat.Configured {
		t.Fatal("configured without a key")
	}
	root.must(400, "POST", "/api/admin/models", map[string]any{"id": "meta/llama:free", "provider": ProviderOpenRouter}, nil)

	h.srv.SetOpenRouter(openrouter.New("sk-or-REAL", up.URL, h.srv.GatewayHooks()), openrouter.NewCatalog("sk-or-REAL", up.URL))
	root.must(200, "GET", "/api/admin/models/openrouter", nil, &cat)
	if !cat.Configured || len(cat.Models) != 1 || !cat.Models[0].Free {
		t.Fatalf("catalog = %+v", cat)
	}
	dana.must(403, "POST", "/api/admin/models", map[string]any{"id": "meta/llama:free", "provider": ProviderOpenRouter}, nil)
	root.must(400, "POST", "/api/admin/models", map[string]any{"id": "nope/unlisted", "provider": ProviderOpenRouter}, nil)
	var ms []modelOut
	root.must(200, "POST", "/api/admin/models", map[string]any{"id": "meta/llama:free", "provider": ProviderOpenRouter, "enabled": true}, &ms)
	var added *modelOut
	for i := range ms {
		if ms[i].ID == "meta/llama:free" {
			added = &ms[i]
		}
	}
	if added == nil || added.Label != "Llama (free)" || added.Provider != ProviderOpenRouter || !added.Enabled {
		t.Fatalf("added = %+v", added)
	}
	// An id with a slash works in the admin addresses, escaped.
	esc := url.PathEscape("meta/llama:free")
	root.must(200, "PATCH", "/api/admin/models/"+esc, map[string]any{"enabled": true}, nil)

	// A session on the default (Bedrock) model still learns OpenRouter's
	// models; one whose person picked the OpenRouter model starts on it.
	pid := dana.project("App")
	var x store.Session
	dana.must(201, "POST", "/api/projects/"+pid+"/sessions", nil, &x)
	live, _ := h.st.Session(t.Context(), x.ID)
	m, err := h.srv.initFor(t.Context(), live)
	if err != nil || m.Provider != "amazon-bedrock" || m.OpenRouter == nil || !strings.HasSuffix(m.OpenRouter.URL, "/openrouter") ||
		len(m.OpenRouter.Models) != 1 || m.OpenRouter.Models[0].ID != "meta/llama:free" {
		t.Fatalf("init = provider %q, openrouter %+v, %v", m.Provider, m.OpenRouter, err)
	}
	dana.must(200, "PATCH", "/api/me/profile", map[string]any{"default_model": "meta/llama:free"}, nil)
	m, _ = h.srv.initFor(t.Context(), live)
	if m.Model != "meta/llama:free" || m.Provider != "openrouter" {
		t.Fatalf("init model = %q on %q", m.Model, m.Provider)
	}

	// A call through the pod listener: the real key goes up, the session's
	// never does, and the reported cost is what's metered.
	pod := httptest.NewServer(h.srv.PodHandler())
	defer pod.Close()
	req, _ := http.NewRequest("POST", pod.URL+"/openrouter/chat/completions", strings.NewReader(`{"model":"meta/llama:free","messages":[]}`))
	req.Header.Set("Authorization", "Bearer "+m.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "ok") || upstreamKey != "Bearer sk-or-REAL" {
		t.Fatalf("call = %d %s (upstream auth %q)", resp.StatusCode, body, upstreamKey)
	}
	tot, _ := h.st.Total(t.Context(), store.UsageFilter{SessionID: x.ID})
	if tot.Requests != 1 || tot.Cost != 0.25 || tot.Input != 40 || tot.Output != 4 {
		t.Fatalf("metered = %+v", tot)
	}

	// Switched off: refused at the gateway like a Bedrock model.
	root.must(200, "PATCH", "/api/admin/models/"+esc, map[string]any{"enabled": false}, nil)
	req, _ = http.NewRequest("POST", pod.URL+"/openrouter/chat/completions", strings.NewReader(`{"model":"meta/llama:free","messages":[]}`))
	req.Header.Set("Authorization", "Bearer "+m.Token)
	resp, _ = http.DefaultClient.Do(req)
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("disabled model = %d", resp.StatusCode)
	}
}

// The key can be saved on Admin → Models: checked with OpenRouter first,
// sealed, never shown again, in use at once, and removed again. A key from
// the environment can't be changed there.
func TestOpenRouterKeyInSettings(t *testing.T) {
	var used string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/key":
			if r.Header.Get("Authorization") != "Bearer sk-or-v1-good-0000abcd" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			io.WriteString(w, `{"data":{}}`)
		case "/models":
			used = r.Header.Get("Authorization")
			io.WriteString(w, `{"data":[{"id":"meta/llama:free","name":"Llama (free)","pricing":{"prompt":"0","completion":"0"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()
	h := newHarness(t, func(c *Config) { c.OpenRouterURL = up.URL })
	root, dana := h.as("root"), h.as("dana")

	var k openRouterKeyOut
	root.must(200, "GET", "/api/admin/openrouter/key", nil, &k)
	if k.Source != "" || k.Key != nil {
		t.Fatalf("before = %+v", k)
	}
	dana.must(403, "PUT", "/api/admin/openrouter/key", map[string]string{"key": "sk-or-v1-good-0000abcd"}, nil)
	root.must(400, "PUT", "/api/admin/openrouter/key", map[string]string{"key": "not-a-key"}, nil)
	if body := root.must(400, "PUT", "/api/admin/openrouter/key", map[string]string{"key": "sk-or-v1-bad-00000000"}, nil); !strings.Contains(body, "doesn’t accept") {
		t.Fatalf("refused key: %s", body)
	}
	body := root.must(200, "PUT", "/api/admin/openrouter/key", map[string]string{"key": " sk-or-v1-good-0000abcd "}, &k)
	if k.Source != "settings" || k.Key == nil || k.Key.Last4 != "abcd" || k.Key.SetBy != "root" || strings.Contains(body, "good-0000") {
		t.Fatalf("saved = %s", body)
	}
	// Sealed at rest, and in use without a restart.
	var raw string
	_ = h.st.GetSetting(t.Context(), "secret:"+openRouterSecret, &raw)
	if raw == "" || strings.Contains(raw, "sk-or") {
		t.Fatalf("stored = %q", raw)
	}
	var cat openRouterCatalogOut
	root.must(200, "GET", "/api/admin/models/openrouter", nil, &cat)
	if !cat.Configured || len(cat.Models) != 1 || used != "Bearer sk-or-v1-good-0000abcd" {
		t.Fatalf("catalog = %+v (key %q)", cat, used)
	}
	// A restart picks it up again.
	h.srv.installOpenRouterKey("")
	h.srv.LoadOpenRouterKey(t.Context())
	if gw, _ := h.srv.openRouter(); gw == nil {
		t.Fatal("not loaded at start")
	}

	k = openRouterKeyOut{}
	root.must(200, "DELETE", "/api/admin/openrouter/key", nil, &k)
	root.must(200, "GET", "/api/admin/models/openrouter", nil, &cat)
	if k.Source != "" || cat.Configured {
		t.Fatalf("after remove: %+v %+v", k, cat)
	}
}
