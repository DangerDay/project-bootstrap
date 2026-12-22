// Package web holds the agent-kanban page: one HTML file, its stylesheet, its ES modules, and
// the cats. The server serves index.html at "/" and every other file at "/assets/<name>"
// (contract section 5.1). index.html loads its files from "assets/" when served at "/" and
// from its own folder otherwise, so a dev server that serves this folder flat works too.
//
// Dev-only files (mock.js, mock-fixtures.js, cats-demo.html) live in this folder for working on
// the page without a server and are deliberately left out of the embed list below.
package web

import (
	"embed"
	"io/fs"
	"path"
)

//go:embed index.html app.css app.js api.js board.js drawer.js ui.js cats.js
var files embed.FS

// Index is the page served at "/".
const Index = "index.html"

// FS returns the shipped page files. Every name except Index is served under /assets/.
func FS() fs.FS { return files }

// ContentType returns the media type for a shipped file name, so the server does not depend
// on the platform's MIME table (Windows registries map .js inconsistently, and module scripts
// must be served as JavaScript).
func ContentType(name string) string {
	switch path.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}
