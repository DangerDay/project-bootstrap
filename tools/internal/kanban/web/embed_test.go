package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// The page must be self-contained: every asset index.html names and every module a shipped
// module imports must be embedded, and no dev-only file may ship.
func TestEmbeddedPageIsComplete(t *testing.T) {
	fsys := FS()
	index, err := fs.ReadFile(fsys, Index)
	if err != nil {
		t.Fatalf("read %s: %v", Index, err)
	}
	// index.html writes its two tags from an inline script, prefixing "assets/" when served at
	// "/", so every file name it mentions must be embedded.
	refs := regexp.MustCompile(`([A-Za-z0-9_-]+\.(?:css|js))\b`).FindAllStringSubmatch(string(index), -1)
	if len(refs) < 2 {
		t.Fatalf("index.html references %d assets; want the stylesheet and app.js", len(refs))
	}
	for _, m := range refs {
		if _, err := fs.Stat(fsys, m[1]); err != nil {
			t.Errorf("index.html references %s, which is not embedded", m[1])
		}
	}
	if !strings.Contains(string(index), `'assets/'`) {
		t.Error(`index.html no longer loads its files from assets/; the server serves them under /assets/`)
	}

	imports := regexp.MustCompile(`(?m)(?:^import\s[^'"]*|import\()\s*'\./([^']+)'`)
	names, err := fs.Glob(fsys, "*.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		src, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range imports.FindAllStringSubmatch(string(src), -1) {
			dep := m[1]
			if strings.HasPrefix(dep, "mock") {
				continue // dev-only, loaded behind ?mock and guarded
			}
			if _, err := fs.Stat(fsys, dep); err != nil {
				t.Errorf("%s imports ./%s, which is not embedded", name, dep)
			}
		}
	}

	for _, dev := range []string{"mock.js", "mock-fixtures.js", "cats-demo.html", "embed.go", "embed_test.go"} {
		if _, err := fs.Stat(fsys, dev); err == nil {
			t.Errorf("%s is embedded; it is dev-only", dev)
		}
	}
}

// External assets break the offline promise and the page's Content-Security-Policy.
func TestNoExternalAssets(t *testing.T) {
	external := regexp.MustCompile(`(?i)(?:src|href)\s*=\s*["']?(?:https?:)?//|@import\s+url\(\s*["']?https?:|fonts\.googleapis|cdn\.`)
	err := fs.WalkDir(FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		src, err := fs.ReadFile(FS(), p)
		if err != nil {
			return err
		}
		if loc := external.FindIndex(src); loc != nil {
			t.Errorf("%s loads an external asset near %q", p, string(src[loc[0]:min(loc[1]+40, len(src))]))
		}
		if strings.ContainsRune(string(src), rune(0x2014)) { // em dash
			t.Errorf("%s contains an em dash", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestContentType(t *testing.T) {
	for name, want := range map[string]string{
		"index.html": "text/html; charset=utf-8",
		"app.css":    "text/css; charset=utf-8",
		"cats.js":    "text/javascript; charset=utf-8",
		"x.bin":      "application/octet-stream",
	} {
		if got := ContentType(name); got != want {
			t.Errorf("ContentType(%q) = %q, want %q", name, got, want)
		}
	}
}
