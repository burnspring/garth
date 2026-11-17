package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A sandbox client that knows its warm pool and what a pod waits on.
type notingSandbox struct {
	fakeSandbox
	warm int
}

func (n *notingSandbox) WarmReady(context.Context, string) (int, error) { return n.warm, nil }

func (n *notingSandbox) AddressNoting(_ context.Context, _ string, _ time.Duration, note func(string)) (string, error) {
	note("waiting for the controller")
	note("waiting for the controller") // said once
	note("ContainersNotReady: shim")
	return "127.0.0.1", nil
}

func startTexts(s *Server, id string) []string {
	msgs, _ := s.startLogFor(id).since(0)
	var out []string
	for _, m := range msgs {
		var v map[string]string
		_ = json.Unmarshal(m, &v)
		if v["step"] != "sandbox" || v["at"] == "" {
			return []string{"bad note: " + string(m)}
		}
		out = append(out, v["text"])
	}
	return out
}

// The start-up says whether a warm sandbox was there and what a new one waits on.
func TestStartNotes(t *testing.T) {
	for _, c := range []struct {
		name           string
		warm           int
		pool, template string
		want           []string
	}{
		{"warm", 2, "fast", "", []string{"Looking for a warm sandbox in “fast”…", "Taking a warm sandbox from “fast” (2 ready)…", "Sandbox: waiting for the controller…", "Sandbox not ready yet: ContainersNotReady: shim", "Took a warm sandbox."}},
		{"none free", 0, "", "", []string{"Looking for a warm sandbox in the default pool…", "No warm sandbox is free in the default pool, so a new one is starting; that takes longer…", "Sandbox: waiting for the controller…", "Sandbox not ready yet: ContainersNotReady: shim", "The sandbox is up."}},
		{"no pool", 0, "", "gpu", []string{"This template has no warm pool, so a new sandbox is starting; that takes longer…", "Sandbox: waiting for the controller…", "Sandbox not ready yet: ContainersNotReady: shim", "The sandbox is up."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			sb := &notingSandbox{fakeSandbox: fakeSandbox{claimed: map[string]map[string]string{}}, warm: c.warm}
			s := &Server{sandbox: sb, cfg: Config{StartTimeout: time.Second}}
			if err := s.claimNoting(context.Background(), "x1", "garth-x1", c.pool, c.template, nil); err != nil {
				t.Fatal(err)
			}
			if got := startTexts(s, "x1"); strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("notes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}
