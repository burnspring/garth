package bedrock

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A pod that hangs up mid-stream is still metered (B03).
func TestStreamMeteredAfterHangUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	g, h := newGW(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.Write(encodeEvent("contentBlockDelta", []byte(`{"delta":{"text":"hello"}}`)))
		w.(http.Flusher).Flush()
		cancel() // the pod goes away
		w.Write(encodeEvent("metadata", []byte(`{"usage":{"inputTokens":7,"outputTokens":3}}`)))
	})
	req := httptest.NewRequest("POST", "/model/m1/converse-stream", strings.NewReader(`{}`)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer good")
	g.ServeHTTP(httptest.NewRecorder(), req)
	if len(h.calls) != 1 || h.calls[0].Usage != (Usage{Input: 7, Output: 3}) {
		t.Fatalf("calls = %+v", h.calls)
	}
}
