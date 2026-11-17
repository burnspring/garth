package bedrock

import "testing"

func TestLookup(t *testing.T) {
	for id, want := range map[string]string{
		"us.anthropic.claude-haiku-4-5-20251001-v1:0":  "Claude Haiku 4.5",
		"global.anthropic.claude-opus-5-5":             "Claude Opus 5.5",
		"us.anthropic.claude-opus-5":                   "Claude Opus 5",
		"us.anthropic.claude-fable-5-2":                "Claude Fable 5.2",
		"us.anthropic.claude-opus-4-6-v1":              "Claude Opus 4.6",
		"us.anthropic.claude-3-haiku-20240307-v1:0":    "Claude 3 Haiku",
		"us.anthropic.claude-sonnet-4-5-20250929-v1:0": "Claude Sonnet 4.5",
	} {
		got, _, ok := Lookup(id)
		if !ok || got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	if _, p, _ := Lookup("us.anthropic.claude-haiku-4-5-20251001-v1:0"); p.Input != 1 || p.Output != 5 {
		t.Errorf("haiku 4.5 price %+v", p)
	}
	if _, _, ok := Lookup("meta.llama3"); ok {
		t.Error("a non-Claude model was priced")
	}
}
