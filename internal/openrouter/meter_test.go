package openrouter

import (
	"strings"
	"testing"
)

// A stream longer than any buffer still has its final usage read (B35).
func TestMeterReadsUsageAtEndOfLongStream(t *testing.T) {
	m := &meter{sse: true}
	chunk := "data: {\"choices\":[{\"delta\":{\"content\":\"" + strings.Repeat("x", 1000) + "\"}}]}\n\n"
	for range 12 << 10 { // ~12 MiB
		_, _ = m.Write([]byte(chunk))
	}
	// One line longer than maxLine is skipped, not fatal.
	_, _ = m.Write([]byte("data: " + strings.Repeat("y", maxLine+10) + "\n"))
	// The usage line, split across writes, with no final newline.
	last := `data: {"usage":{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":40}}}`
	_, _ = m.Write([]byte(last[:20]))
	_, _ = m.Write([]byte(last[20:]))
	u, _ := m.result()
	if u.Input != 60 || u.Output != 7 || u.CacheRead != 40 {
		t.Fatalf("usage = %+v", u)
	}
}
