package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/burnspring/garth/internal/store"
)

func (c *client) postZip(fields map[string]any, files map[string]string) (int, string) {
	c.h.t.Helper()
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	for n, b := range files {
		w, _ := zw.Create(n)
		w.Write([]byte(b))
	}
	zw.Close()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	pw, _ := mw.CreateFormField("project")
	json.NewEncoder(pw).Encode(fields)
	fw, _ := mw.CreateFormFile("zip", "p.zip")
	fw.Write(zbuf.Bytes())
	mw.Close()
	req, _ := http.NewRequest("POST", c.h.http.URL+"/api/projects", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := c.c.Do(req)
	if err != nil {
		c.h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestCreateProjectFromZip(t *testing.T) {
	h := newHarness(t)
	root := h.as("root")
	ann := h.as("ann")
	code, body := ann.postZip(map[string]any{"name": "EPA policy"}, map[string]string{"epa/policy/base/SYSTEM.md": "be EPA"})
	if code != 201 {
		t.Fatalf("create: %d %s", code, body)
	}
	var p store.Project
	json.Unmarshal([]byte(body), &p)
	var blob struct{ Content string }
	ann.must(200, "GET", "/api/projects/"+p.ID+"/blob?path=policy/base/SYSTEM.md", nil, &blob)
	if p.UpstreamURL != "" || p.DefaultBranch != "main" {
		t.Errorf("project = %+v", p)
	}

	if code, body := ann.postZip(map[string]any{"name": "x", "starter": "go"}, map[string]string{"a": "b"}); code != 400 {
		t.Errorf("zip and starter: %d %s", code, body)
	}
	if code, body := ann.postZip(map[string]any{"name": "x"}, map[string]string{"../a": "b"}); code != 400 || !strings.Contains(body, "leaves its folder") {
		t.Errorf("escape: %d %s", code, body)
	}
	root.must(200, "PUT", "/api/admin/sources", SourcePolicy{Mode: "off", Patterns: []string{}}, nil)
	if code, body := ann.postZip(map[string]any{"name": "x"}, map[string]string{"a": "b"}); code != 403 || !strings.Contains(body, "turned off") {
		t.Errorf("imports off: %d %s", code, body)
	}
}
