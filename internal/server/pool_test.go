package server

import (
	"context"
	"sync"
	"testing"

	"github.com/burnspring/garth/internal/sandbox"
)

// fakePool is a sandbox with a warm pool to look after.
type fakePool struct {
	*fakeSandbox
	mu      sync.Mutex
	size    int
	image   string
	idle    []sandbox.Idle
	deleted []string
}

func (f *fakePool) Pool(context.Context) (int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.size, len(f.idle), nil
}
func (f *fakePool) SetPoolSize(_ context.Context, n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.size = n
	return nil
}
func (f *fakePool) IdleSandboxes(context.Context) ([]sandbox.Idle, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sandbox.Idle(nil), f.idle...), f.image, nil
}
func (f *fakePool) DeleteSandbox(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, name)
	for i, sb := range f.idle {
		if sb.Name == name {
			f.idle = append(f.idle[:i], f.idle[i+1:]...)
			break
		}
	}
	return nil
}

// The size an administrator sets goes to the cluster at once and is put
// back when the cluster's drifts; idle sandboxes on an old image are
// replaced one per turn; the page sees which are stale.
func TestWarmPool(t *testing.T) {
	h := newHarness(t)
	fp := &fakePool{fakeSandbox: h.sb, size: 1, image: "img:2", idle: []sandbox.Idle{{Name: "a", Image: "img:1", Ready: true}, {Name: "b", Image: "img:1"}, {Name: "c", Image: "img:2"}}}
	h.srv.sandbox = fp
	root, dana := h.as("root"), h.as("dana")

	var pool poolOut
	root.must(200, "GET", "/api/admin/sandbox/pool", nil, &pool)
	stale := 0
	for _, sb := range pool.Idle {
		if sb.Stale {
			stale++
		}
	}
	if pool.Image != "img:2" || stale != 2 || pool.Setting != nil {
		t.Fatalf("pool = %+v", pool)
	}
	dana.must(403, "GET", "/api/admin/sandbox/pool", nil, nil)

	root.must(400, "PATCH", "/api/admin/policies", map[string]any{"warm_sandboxes": maxWarm + 1}, nil)
	root.must(200, "PATCH", "/api/admin/policies", map[string]any{"warm_sandboxes": 3}, nil)
	if fp.size != 3 {
		t.Fatalf("size after saving = %d", fp.size)
	}
	fp.size = 1 // a manifest applied again
	h.srv.tendPool(t.Context())
	if fp.size != 3 || len(fp.deleted) != 1 || fp.deleted[0] != "a" {
		t.Fatalf("after one turn: size %d, deleted %v", fp.size, fp.deleted)
	}
	h.srv.tendPool(t.Context())
	h.srv.tendPool(t.Context())
	if len(fp.deleted) != 2 || fp.deleted[1] != "b" {
		t.Fatalf("deleted %v; want a, then b, and never c", fp.deleted)
	}
}
