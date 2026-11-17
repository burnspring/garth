package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// A session's start-up, told step by step to whoever has the page open:
// bringUp and the hub's connect note what they are doing (finding a warm
// sandbox, starting a new one, what the pod is waiting on, connecting), and
// the relay streams the notes until the sandbox answers, when the shim's own
// steps (the project, saved work, the agent) take over.
//
// Each note is a status message with a step: the page draws one row per step,
// starting at its first note and showing its latest.
type startLog struct {
	mu   sync.Mutex
	msgs [][]byte
	wake chan struct{} // closed and replaced on every note
}

// startStepSandbox is the control plane's step; the shim's are project,
// restore and agent.
const startStepSandbox = "sandbox"

func (s *Server) startLogFor(id string) *startLog {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.startLogs == nil {
		s.startLogs = map[string]*startLog{}
	}
	l, ok := s.startLogs[id]
	if !ok {
		l = &startLog{wake: make(chan struct{})}
		s.startLogs[id] = l
	}
	return l
}

// startNote adds a note to the session's start-up.
func (s *Server) startNote(id, text string) {
	msg, _ := json.Marshal(map[string]string{"type": "status", "step": startStepSandbox, "text": text, "at": time.Now().UTC().Format(time.RFC3339Nano)})
	l := s.startLogFor(id)
	l.mu.Lock()
	l.msgs = append(l.msgs, msg)
	close(l.wake)
	l.wake = make(chan struct{})
	l.mu.Unlock()
}

// since returns the notes after the first n, and a channel closed at the next.
func (l *startLog) since(n int) ([][]byte, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n > len(l.msgs) {
		n = len(l.msgs)
	}
	return l.msgs[n:], l.wake
}

// forgetStart drops a start-up's notes a while after it is over: a page
// opened just after still shows how it went, and the shim's history has
// the rest.
func (s *Server) forgetStart(id string) {
	time.AfterFunc(10*time.Minute, func() {
		s.mu.Lock()
		delete(s.startLogs, id)
		s.mu.Unlock()
	})
}

// Optional abilities of the sandbox client, which the start-up notes use
// when it has them.
type warmCounter interface {
	WarmReady(ctx context.Context, pool string) (int, error)
}

type addressNoter interface {
	AddressNoting(ctx context.Context, name string, timeout time.Duration, note func(reason string)) (string, error)
}

// claimNoting claims a pod as bringUp does, saying whether a warm one was
// there to take and, while the pod comes up, what it is waiting on.
func (s *Server) claimNoting(ctx context.Context, id, claim, pool, template string, labels map[string]string) error {
	warm := false
	switch {
	case pool == "" && template != "":
		s.startNote(id, "This template has no warm pool, so a new sandbox is starting; that takes longer…")
	default:
		name := pool
		if name == "" {
			name = "the default pool"
		} else {
			name = "“" + name + "”"
		}
		s.startNote(id, "Looking for a warm sandbox in "+name+"…")
		if wc, ok := s.sandbox.(warmCounter); ok {
			if n, err := wc.WarmReady(ctx, pool); err == nil {
				warm = n > 0
				if warm {
					s.startNote(id, fmt.Sprintf("Taking a warm sandbox from %s (%d ready)…", name, n))
				} else {
					s.startNote(id, "No warm sandbox is free in "+name+", so a new one is starting; that takes longer…")
				}
			}
		}
	}
	if err := s.sandbox.Claim(ctx, claim, pool, template, labels); err != nil {
		return err
	}
	if an, ok := s.sandbox.(addressNoter); ok {
		last := ""
		_, err := an.AddressNoting(ctx, claim, s.cfg.StartTimeout, func(reason string) {
			if reason != "" && reason != last {
				last = reason
				if strings.HasPrefix(reason, "waiting ") {
					s.startNote(id, "Sandbox: "+reason+"…")
				} else {
					s.startNote(id, "Sandbox not ready yet: "+reason)
				}
			}
		})
		if err != nil {
			return err
		}
	} else if _, err := s.sandbox.Address(ctx, claim, s.cfg.StartTimeout); err != nil {
		return err
	}
	if warm {
		s.startNote(id, "Took a warm sandbox.")
	} else {
		s.startNote(id, "The sandbox is up.")
	}
	return nil
}
