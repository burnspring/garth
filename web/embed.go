// Package web holds the browser UI: the React app in app/, built into static/
// by `npm run build` there (the build output is committed, so `go build` alone
// works).
package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var static embed.FS

// FS is the UI rooted at its index.html.
var FS, _ = fs.Sub(static, "static")
