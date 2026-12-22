package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestRasterServingRequiresOwningManifestAndDigest(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(b.Bytes()))
	file := "run.assets/image-" + hash + ".png"
	meta, _ := json.Marshal(map[string]any{"images": map[string]any{"approved": []any{map[string]string{"file": file, "sha256": hash, "verdict": "approved"}}}})
	files := fstest.MapFS{
		"run.json":            {Data: meta},
		file:                  {Data: b.Bytes()},
		"run.assets/note.txt": {Data: []byte("unapproved")},
		"folder/folder.json":  {Data: mustMeta(t, "folder.assets/image-"+hash+".png", hash)},
		"folder/folder.assets/image-" + hash + ".png": {Data: b.Bytes()},
		"other.assets/image-" + hash + ".png":         {Data: b.Bytes()},
	}
	srv := &Server{reports: files}
	for _, tc := range []struct {
		name string
		code int
	}{
		{file, http.StatusOK},
		{"folder/folder.assets/image-" + hash + ".png", http.StatusOK},
		{"other.assets/image-" + hash + ".png", http.StatusNotFound},
		{"run.assets/unknown.png", http.StatusNotFound},
		{"run.assets/note.txt", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		srv.reportFiles().ServeHTTP(rec, httptest.NewRequest("GET", "/reports/"+tc.name, nil))
		if rec.Code != tc.code {
			t.Errorf("%s status %d want %d", tc.name, rec.Code, tc.code)
		}
		if tc.code == http.StatusOK && rec.Header().Get("Content-Type") != "image/png" {
			t.Error("image has wrong MIME")
		}
	}
	files[file].Data = []byte("modified")
	rec := httptest.NewRecorder()
	srv.reportFiles().ServeHTTP(rec, httptest.NewRequest("GET", "/reports/"+file, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatal("modified asset served")
	}
}

func mustMeta(t *testing.T, file, hash string) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"images": map[string]any{"approved": []any{map[string]string{"file": file, "sha256": hash, "verdict": "approved"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}
