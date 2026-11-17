// Package openrouter is the model gateway's second road: from a session pod
// to OpenRouter's OpenAI-compatible API, metered like the Bedrock one.
//
// Pi's built-in "openrouter" provider is pointed here by baseUrl, with the
// session token as its OPENROUTER_API_KEY. The gateway resolves the token to
// a live session, lets the control plane refuse the call (a model not offered,
// a budget spent), swaps in the control plane's own key, streams the answer
// back, and reports what it used. The pod holds nothing that works against
// OpenRouter.
package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/burnspring/garth/internal/bedrock"
)

// DefaultURL is OpenRouter's API.
const DefaultURL = "https://openrouter.ai/api/v1"

// Gateway forwards chat completions to OpenRouter.
type Gateway struct {
	key    string
	base   string
	hooks  bedrock.Hooks
	client *http.Client
}

// New builds a gateway with the control plane's key. base is DefaultURL
// unless overridden (tests, a regional endpoint).
func New(key, base string, hooks bedrock.Hooks) *Gateway {
	if base == "" {
		base = DefaultURL
	}
	return &Gateway{key: key, base: strings.TrimRight(base, "/"), hooks: hooks, client: &http.Client{}}
}

// upstreamTimeout bounds one call to OpenRouter. The call runs on its own
// context, not the pod's request: a pod that hangs up mid-stream must not
// abort it, or the usage at its end is never read and the call is metered
// at zero.
const upstreamTimeout = 15 * time.Minute

// apiError answers in the shape OpenAI clients read: {"error": {"message"}}.
func apiError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": "garth: " + msg, "code": status}})
	_, _ = w.Write(b)
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	caller, ok := g.hooks.Resolve(r.Context(), token)
	if token == "" || !ok {
		apiError(w, http.StatusUnauthorized, "unknown or ended session")
		return
	}
	// Chat completions only: no key management, no credits, no other APIs.
	if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
		apiError(w, http.StatusNotFound, "only chat completions go through Garth")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		apiError(w, http.StatusBadRequest, "read body")
		return
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		apiError(w, http.StatusBadRequest, "the body is not a JSON object")
		return
	}
	var model string
	_ = json.Unmarshal(body["model"], &model)
	if model == "" {
		apiError(w, http.StatusBadRequest, "no model")
		return
	}
	// One model per call: OpenRouter's fallback list ("models") would let a
	// call reach a model the control plane never admitted.
	delete(body, "models")
	if err := g.hooks.Admit(r.Context(), caller, model); err != nil {
		var ref *bedrock.Refusal
		if errors.As(err, &ref) {
			apiError(w, ref.Status, ref.Message)
		} else {
			apiError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	defer bedrock.Release(g.hooks, caller)
	var streaming bool
	_ = json.Unmarshal(body["stream"], &streaming)
	// Ask for usage, so every call can be metered.
	body["usage"] = json.RawMessage(`{"include":true}`)
	if streaming {
		body["stream_options"] = json.RawMessage(`{"include_usage":true}`)
	}
	out, _ := json.Marshal(body)

	uctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), upstreamTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(uctx, http.MethodPost, g.base+"/chat/completions", bytes.NewReader(out))
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+g.key)
	if a := r.Header.Get("Accept"); a != "" {
		req.Header.Set("Accept", a)
	}
	// OpenRouter shows these on its dashboard; they name Garth, not the person.
	req.Header.Set("X-Title", "Garth")
	start := time.Now()
	resp, err := g.client.Do(req)
	if err != nil {
		apiError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Content-Type", "Cache-Control", "X-Request-Id"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	m := &meter{sse: streaming && resp.StatusCode == http.StatusOK}
	n := copyFlushing(w, io.TeeReader(resp.Body, m))
	u, cost := m.result()
	call := bedrock.Call{Model: model, Op: "chat", Status: resp.StatusCode, Usage: u, Duration: time.Since(start), Bytes: n, ReportedCost: cost}
	// Metering outlives the pod's request: a dropped connection still used tokens.
	g.hooks.Record(context.WithoutCancel(r.Context()), caller, call)
	slog.Info("openrouter", "session", caller.SessionID, "user", caller.Username, "model", model, "status", resp.StatusCode,
		"in", u.Input, "out", u.Output, "cache_read", u.CacheRead, "ms", call.Duration.Milliseconds())
}

// copyFlushing copies a response, flushing as it goes so a stream reaches
// the agent as it is produced.
func copyFlushing(w http.ResponseWriter, r io.Reader) int64 {
	f, _ := w.(http.Flusher)
	buf := make([]byte, 16<<10)
	var n int64
	for {
		k, err := r.Read(buf)
		if k > 0 {
			if _, werr := w.Write(buf[:k]); werr != nil {
				// Keep reading so the meter still sees the usage at the end.
				_, _ = io.Copy(io.Discard, r)
				return n
			}
			n += int64(k)
			if f != nil {
				f.Flush()
			}
		}
		if err != nil {
			return n
		}
	}
}

// usage is OpenRouter's (OpenAI's) usage object. prompt_tokens counts cached
// tokens too; cost is what OpenRouter charged, in USD, when it says.
type usage struct {
	PromptTokens        int64    `json:"prompt_tokens"`
	CompletionTokens    int64    `json:"completion_tokens"`
	Cost                *float64 `json:"cost"`
	PromptTokensDetails struct {
		CachedTokens     int64 `json:"cached_tokens"`
		CacheWriteTokens int64 `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
}

// meter reads the usage from an answer: the JSON body, or the last SSE event
// that carries one. A stream is read line by line as it passes, so its
// length doesn't matter; only one line at a time is held.
type meter struct {
	sse  bool
	buf  bytes.Buffer
	skip bool // the current SSE line outgrew maxLine; drop it to its end
	last *usage
}

// maxLine is the longest SSE line read for usage.
const maxLine = 4 << 20

func (m *meter) Write(p []byte) (int, error) {
	if !m.sse {
		if m.buf.Len() < 8<<20 {
			m.buf.Write(p)
		}
		return len(p), nil
	}
	rest := p
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			if !m.skip {
				m.buf.Write(rest)
				if m.buf.Len() > maxLine {
					m.buf.Reset()
					m.skip = true
				}
			}
			break
		}
		if !m.skip {
			m.buf.Write(rest[:i])
			m.line(m.buf.Bytes())
		}
		m.buf.Reset()
		m.skip = false
		rest = rest[i+1:]
	}
	return len(p), nil
}

// line reads one SSE line, keeping the usage when it carries one.
func (m *meter) line(b []byte) {
	data, ok := bytes.CutPrefix(bytes.TrimRight(b, "\r"), []byte("data:"))
	if !ok || !bytes.Contains(data, []byte(`"usage"`)) {
		return
	}
	var ev struct {
		Usage *usage `json:"usage"`
	}
	if json.Unmarshal(bytes.TrimSpace(data), &ev) == nil && ev.Usage != nil {
		m.last = ev.Usage
	}
}

func (m *meter) result() (bedrock.Usage, *float64) {
	if m.sse {
		// A last line with no newline after it.
		if !m.skip && m.buf.Len() > 0 {
			m.line(m.buf.Bytes())
			m.buf.Reset()
		}
	} else {
		var v struct {
			Usage *usage `json:"usage"`
		}
		if json.Unmarshal(m.buf.Bytes(), &v) == nil {
			m.last = v.Usage
		}
	}
	if m.last == nil {
		return bedrock.Usage{}, nil
	}
	u := m.last
	cached := u.PromptTokensDetails.CachedTokens
	write := u.PromptTokensDetails.CacheWriteTokens
	return bedrock.Usage{Input: max(0, u.PromptTokens-cached-write), Output: u.CompletionTokens, CacheRead: cached, CacheWrite: write}, u.Cost
}
