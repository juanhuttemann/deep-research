package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

var rasterName = regexp.MustCompile(`^image-([a-f0-9]{64})\.png$`)

// serveImage handles only the run-owned asset namespace. A viewer cannot
// turn a report's image markup into a request for another file.
func (s *Server) serveImage(w http.ResponseWriter, r *http.Request, name string) bool {
	dir, file := path.Split(name)
	dir = strings.TrimSuffix(dir, "/")
	if !strings.HasSuffix(dir, ".assets") {
		return false
	}
	data, err := s.approvedRaster(dir, file)
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, file, time.Time{}, bytes.NewReader(data))
	return true
}

func (s *Server) approvedRaster(dir, file string) ([]byte, error) {
	match := rasterName.FindStringSubmatch(file)
	if len(match) != 2 || !fs.ValidPath(dir) {
		return nil, fs.ErrNotExist
	}
	if fi, err := fs.Lstat(s.reports, dir); err != nil || !fi.IsDir() {
		return nil, fs.ErrNotExist
	}
	stem := strings.TrimSuffix(dir, ".assets")
	meta, err := fs.ReadFile(s.reports, stem+".json")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Images struct {
			Approved []struct {
				File    string
				Hash    string `json:"sha256"`
				Verdict string
			}
		}
	}
	if json.Unmarshal(meta, &doc) != nil {
		return nil, fs.ErrNotExist
	}
	for _, im := range doc.Images.Approved {
		if im.File == path.Base(dir)+"/"+file && im.Hash == match[1] && im.Verdict == "approved" {
			return rasterBytes(s.reports, path.Join(dir, file), im.Hash)
		}
	}
	return nil, fs.ErrNotExist
}

func rasterBytes(root fs.FS, name, hash string) ([]byte, error) {
	if fi, err := fs.Lstat(root, name); err != nil || !fi.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 12<<20 {
		return nil, fs.ErrNotExist
	}
	data, err := io.ReadAll(io.LimitReader(f, 12<<20+1))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != hash || http.DetectContentType(data) != "image/png" {
		return nil, fs.ErrNotExist
	}
	return data, nil
}
