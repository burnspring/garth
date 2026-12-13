package gitsvc

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
)

// Starters are new projects that deploy to Toft as they are: one per runtime
// Toft builds (Python, Node, Go, R), each a working app that reads its port
// from the environment, answers a health check, and has a toft.toml naming
// the app it deploys to. The agent's instructions say how to deploy.

// Starter is one of the choices on New project.
type Starter struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	About string `json:"about"`
}

var Starters = []Starter{
	{"python", "Python (Flask)", "A web app with a page and a health check."},
	{"node", "Node (Express)", "An API and the page that calls it."},
	{"go", "Go", "A single-binary web service, standard library only."},
	{"r", "R (plumber)", "An HTTP API over R’s statistics."},
}

func validStarter(id string) bool {
	for _, s := range Starters {
		if s.ID == id {
			return true
		}
	}
	return false
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug is a project name as a Toft app name: lowercase letters, digits and
// hyphens.
func Slug(name string) string {
	s := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(s) > 50 {
		s = strings.Trim(s[:50], "-")
	}
	if s == "" {
		s = "app"
	}
	return s
}

// pyString is s as a Python string literal (a JSON string is one).
func pyString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// htmlInCode is s as HTML text safe inside a JS template literal or a Go raw
// string: escaped for HTML, with the backtick, $ and \ as entities too.
var htmlInCode = strings.NewReplacer("`", "&#96;", "$", "&#36;", `\`, "&#92;")

func starterFiles(starter, name string) map[string]string {
	slug := Slug(name)
	page := htmlInCode.Replace(html.EscapeString(name))
	toml := fmt.Sprintf(`# What Toft needs to know about this app. Toft detects the runtime from
# the files; this names the app it deploys to.
[app]
slug = %q
`, slug)
	deploy := fmt.Sprintf(`
## Deploying

This project is a %s app for Toft. The first deploy claims the app name in
`+"`toft.toml`"+` (`+"`%s`"+`): run `+"`toft create --yes --link`"+`. After that,
`+"`toft deploy`"+` pushes what is on disk and waits for the build; read what it
prints and fix what it names. `+"`toft logs`"+` shows the running app's output.
Keep the app reading its port from `+"`PORT`"+` and its settings from the
environment.
`, labelOf(starter), slug)
	files := map[string]string{"toft.toml": toml, "AGENTS.toft.md": deploy}
	switch starter {
	case "python":
		files["requirements.txt"] = "flask>=3.0\nwerkzeug>=3.0\n"
		files["app.py"] = `"""A small Flask app for Toft: a page and a health check.

Toft starts it with ` + "`flask --app app run`" + ` behind its proxy, under
/apps/<name>; ProxyFix makes url_for() include that prefix.
"""

import os

from flask import Flask, jsonify, render_template_string
from werkzeug.middleware.proxy_fix import ProxyFix

app = Flask(__name__)
app.wsgi_app = ProxyFix(app.wsgi_app, x_for=1, x_proto=1, x_host=1, x_prefix=1)

PAGE = """<!doctype html><meta charset="utf-8"><title>{{ title }}</title>
<body style="font-family: system-ui; margin: 3rem auto; max-width: 40rem">
<h1>{{ title }}</h1><p>It works. Edit <code>app.py</code> and deploy again.</p>
<p><a href="{{ url_for('health') }}">Health</a></p></body>"""


@app.get("/")
def index():
    return render_template_string(PAGE, title=os.environ.get("APP_TITLE", ` + pyString(name) + `))


@app.get("/healthz")
def health():
    return jsonify(ok=True)


if __name__ == "__main__":
    app.run(host="0.0.0.0", port=int(os.environ.get("PORT", "8000")))
`
	case "node":
		files["package.json"] = fmt.Sprintf(`{
  "name": %q,
  "private": true,
  "type": "module",
  "scripts": { "start": "node server.js" },
  "dependencies": { "express": "^4.21.2" }
}
`, slug)
		files["server.js"] = `// A small Express API and the page that calls it, for Toft.
// Toft runs ` + "`npm start`" + ` with PORT set and serves it under BASE_PATH
// (/apps/<name>), stripping that prefix before a request arrives: routes are
// written without it, and links and fetches in the page carry it.
import express from "express";

const base = process.env.BASE_PATH ?? "";
const app = express();
app.use(express.json());

app.get("/", (_req, res) => {
  res.type("html").send(` + "`" + `<!doctype html><meta charset="utf-8"><title>` + page + `</title>
<body style="font-family: system-ui; margin: 3rem auto; max-width: 40rem">
<h1>` + page + `</h1><p id="out">Loading…</p>
<script>fetch(${JSON.stringify(base + "/api/hello")}).then(r => r.json()).then(j => out.textContent = j.message)</script></body>` + "`" + `);
});

app.get("/api/hello", (_req, res) => res.json({ message: "It works. Edit server.js and deploy again." }));
app.get("/healthz", (_req, res) => res.json({ ok: true }));

const port = Number(process.env.PORT ?? 3000);
app.listen(port, () => console.log("listening on " + port));
`
	case "go":
		files["go.mod"] = fmt.Sprintf("module %s\n\ngo 1.24\n", slug)
		files["main.go"] = `// A small Go web service for Toft, standard library only. Toft builds it
// with go build and runs the binary with PORT set, under BASE_PATH
// (/apps/<name>), stripping that prefix before a request arrives: routes are
// written without it, and links in the page carry it.
package main

import (
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
)

func main() {
	base := html.EscapeString(os.Getenv("BASE_PATH"))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, ` + "`" + `<!doctype html><meta charset="utf-8"><title>` + page + `</title>
<body style="font-family: system-ui; margin: 3rem auto; max-width: 40rem">
<h1>` + page + `</h1><p>It works. Edit main.go and deploy again.</p><p><a href="` + "`" + `+base+` + "`" + `/healthz">Health</a></p></body>` + "`" + `)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Printf("listening on %s", port)
	log.Fatal(http.ListenAndServe(":"+port, mux))
}
`
	case "r":
		files["plumber.R"] = `# A small plumber API for Toft. Toft finds plumber.R and runs it; nothing
# here reads PORT or binds an address.

library(plumber)

#* A greeting
#* @get /
function() {
  list(message = "It works. Edit plumber.R and deploy again.")
}

#* Summary statistics of numbers given as ?x=1,2,3
#* @param x comma-separated numbers
#* @get /summary
function(x = "1,2,3,4,5") {
  v <- as.numeric(strsplit(x, ",")[[1]])
  as.list(summary(v))
}

#* @get /healthz
function() list(ok = TRUE)
`
	}
	return files
}

func labelOf(id string) string {
	for _, s := range Starters {
		if s.ID == id {
			return s.Label
		}
	}
	return id
}
