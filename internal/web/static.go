package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// staticDir holds the page's stylesheet and scripts. They are plain files
// the browser loads in the order index.html lists them, with no build step,
// so the binary still carries the whole page and works offline.
// They share their top-level names, so a statement that runs on load may use
// only what its own file or an earlier one declares. util.js comes first and
// main.js, which opens the event stream, last.
//
//go:embed static
var staticDir embed.FS

// staticTypes are the only files served from it, typed here rather than by
// the mime package, which reads the system's tables: a Windows registry
// that maps .js to text/plain would make the browser, under nosniff,
// refuse every script.
var staticTypes = map[string]string{
	".css": "text/css; charset=utf-8",
	".js":  "text/javascript; charset=utf-8",
}

type staticFile struct {
	data []byte
	tag  string
	kind string
}

// staticFiles serves the page's files under /static/. Embedded files have
// no modification time, so each carries an ETag of its content and
// no-cache: the browser asks again on every load and gets a 304 while the
// file is unchanged. A versioned URL would need a build step, and a tab
// left open across `drsh update` must not run old scripts against the new
// server.
func staticFiles() http.Handler {
	files := map[string]staticFile{}
	err := fs.WalkDir(staticDir, "static", func(name string, d fs.DirEntry, err error) error {
		kind := staticTypes[path.Ext(name)]
		if err != nil || d.IsDir() || kind == "" {
			return err
		}
		data, err := staticDir.ReadFile(name)
		sum := sha256.Sum256(data)
		files["/"+name] = staticFile{data, `"` + hex.EncodeToString(sum[:8]) + `"`, kind}
		return err
	})
	if err != nil {
		// The files are compiled in: failing to read them is a broken build.
		panic(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", f.kind)
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", f.tag)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, strings.TrimPrefix(r.URL.Path, "/"), time.Time{}, bytes.NewReader(f.data))
	})
}
