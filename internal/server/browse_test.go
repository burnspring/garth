package server

import (
	"testing"

	"github.com/burnspring/garth/internal/gitsvc"
)

func TestBrowseEndpoints(t *testing.T) {
	h := newHarness(t)
	dana := h.as("dana")
	pid := dana.project("Notes")
	var es []gitsvc.Entry
	dana.must(200, "GET", "/api/projects/"+pid+"/tree?ref=main&path=", nil, &es)
	if len(es) != 3 {
		t.Fatalf("tree = %+v", es)
	}
	var b gitsvc.Blob
	dana.must(200, "GET", "/api/projects/"+pid+"/blob?path=AGENTS.md", nil, &b)
	if b.Text == "" {
		t.Error("AGENTS.md is empty")
	}
	dana.must(404, "GET", "/api/projects/"+pid+"/blob?path=nope.md", nil, nil)
	dana.must(400, "GET", "/api/projects/"+pid+"/tree?path=../..", nil, nil)
	var bs []gitsvc.Branch
	dana.must(200, "GET", "/api/projects/"+pid+"/branches", nil, &bs)
	if len(bs) != 1 || !bs[0].Default {
		t.Errorf("branches = %+v", bs)
	}
	// Someone without access sees nothing.
	h.as("eve").must(404, "GET", "/api/projects/"+pid+"/tree", nil, nil)
}
