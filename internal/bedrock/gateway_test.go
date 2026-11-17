package bedrock

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
)

type hooks struct {
	mu     sync.Mutex
	calls  []Call
	refuse error
}

func (h *hooks) Resolve(_ context.Context, tok string) (Caller, bool) {
	return Caller{SessionID: "s1", UserID: 1, Username: "dana", ProjectID: "p1"}, tok == "good"
}
func (h *hooks) Admit(context.Context, Caller, string) error { return h.refuse }
func (h *hooks) Record(_ context.Context, _ Caller, c Call) {
	h.mu.Lock()
	h.calls = append(h.calls, c)
	h.mu.Unlock()
}

func newGW(t *testing.T, upstream http.HandlerFunc) (*Gateway, *hooks) {
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	h := &hooks{}
	g := New(aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider("AK", "SK", "")), "us-east-1", h)
	g.SetEndpoint(up.URL)
	return g, h
}

func post(g http.Handler, path, tok string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(`{"messages":[]}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	return rec
}

func TestConverseIsMeteredAndSigned(t *testing.T) {
	var sawAuth string
	g, h := newGW(t, func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		io.WriteString(w, `{"output":{},"usage":{"inputTokens":120,"outputTokens":30,"cacheReadInputTokens":1000,"cacheWriteInputTokens":5}}`)
	})
	if rec := post(g, "/model/m1/converse", "bad"); rec.Code != 401 {
		t.Fatalf("bad token: %d", rec.Code)
	}
	if rec := post(g, "/model/m1/invoke", "good"); rec.Code != 403 {
		t.Fatalf("InvokeModel let through: %d", rec.Code)
	}
	rec := post(g, "/model/m1/converse", "good")
	if rec.Code != 200 || !strings.HasPrefix(sawAuth, "AWS4-HMAC-SHA256") {
		t.Fatalf("converse: %d auth=%q", rec.Code, sawAuth)
	}
	if len(h.calls) != 1 || h.calls[0].Usage != (Usage{120, 30, 1000, 5}) || h.calls[0].Model != "m1" {
		t.Fatalf("calls = %+v", h.calls)
	}
	h.refuse = &Refusal{Status: 429, Message: "budget_exceeded: your daily budget"}
	if rec := post(g, "/model/m1/converse", "good"); rec.Code != 429 || !strings.Contains(rec.Body.String(), "budget_exceeded") {
		t.Fatalf("refusal: %d %s", rec.Code, rec.Body.String())
	}
}

func TestConverseStreamUsage(t *testing.T) {
	var body bytes.Buffer
	body.Write(encodeEvent("messageStart", []byte(`{"role":"assistant"}`)))
	body.Write(encodeEvent("contentBlockDelta", []byte(`{"delta":{"text":"hello"}}`)))
	body.Write(encodeEvent("metadata", []byte(`{"usage":{"inputTokens":7,"outputTokens":3,"cacheReadInputTokens":2},"metrics":{"latencyMs":9}}`)))
	raw := body.Bytes()
	g, h := newGW(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		// Dribble it out in odd-sized pieces, as the network would.
		for i := 0; i < len(raw); i += 7 {
			w.Write(raw[i:min(i+7, len(raw))])
			w.(http.Flusher).Flush()
		}
	})
	rec := post(g, "/model/us.anthropic.claude-haiku-4-5-20251001-v1%3A0/converse-stream", "good")
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), raw) {
		t.Fatalf("stream not passed through intact: %d", rec.Code)
	}
	if len(h.calls) != 1 || h.calls[0].Usage != (Usage{Input: 7, Output: 3, CacheRead: 2}) {
		t.Fatalf("calls = %+v", h.calls)
	}
}
