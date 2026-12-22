package tools

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCommonsPermission(t *testing.T) {
	for _, tc := range []struct {
		name, link, copyright, artist, restrictions string
		accepted                                    bool
	}{
		{"CC BY 4.0", "https://creativecommons.org/licenses/by/4.0/", "True", "<a>Creator</a>", "", true},
		{"CC BY-SA 3.0", "https://creativecommons.org/licenses/by-sa/3.0/", "True", "Creator", "", true},
		{"CC0", "https://creativecommons.org/publicdomain/zero/1.0/", "False", "", "", true},
		{"CC0", "http://creativecommons.org/publicdomain/zero/1.0/", "False", "", "", true},
		{"Public domain", "", "False", "Creator", "", true},
		{"CC BY-NC 4.0", "https://creativecommons.org/licenses/by-nc/4.0/", "True", "Creator", "", false},
		{"CC BY 4.0", "https://creativecommons.org/licenses/by-sa/4.0/", "True", "Creator", "", false},
		{"CC BY 4.0", "https://creativecommons.org/licenses/by/4.0/", "True", "", "", false},
		{"CC BY 4.0", "https://creativecommons.org/licenses/by/4.0/", "True", "Creator", "trademarked", false},
		{"Unknown", "", "True", "Creator", "", false},
	} {
		t.Run(tc.name+tc.link+tc.restrictions, func(t *testing.T) {
			metadata := map[string]map[string]string{}
			for key, value := range map[string]string{"LicenseShortName": tc.name, "LicenseUrl": tc.link, "Copyrighted": tc.copyright, "Artist": tc.artist, "Restrictions": tc.restrictions, "Credit": "Uploader"} {
				metadata[key] = map[string]string{"value": value}
			}
			data, _ := json.Marshal(metadata)
			info := commonsInfo{URL: "https://upload.wikimedia.org/example.png", DescriptionURL: "https://commons.wikimedia.org/wiki/File:Example.png"}
			if err := json.Unmarshal(data, &info.Metadata); err != nil {
				t.Fatal(err)
			}
			got, ok := licensedCommons(commonsPage{Title: "File:Example.png", Info: []commonsInfo{info}})
			if ok != tc.accepted {
				t.Fatalf("permission = %v, want %v", ok, tc.accepted)
			}
			if ok && tc.artist != "" && got.Artist != "Creator" {
				t.Fatalf("creator = %q", got.Artist)
			}
		})
	}
}

func TestRasterChecksRejectBlankCorruptAndTiny(t *testing.T) {
	for _, tc := range []struct {
		name string
		im   image.Image
		good bool
	}{
		{"blank", image.NewRGBA(image.Rect(0, 0, 200, 200)), false},
		{"tiny", image.NewRGBA(image.Rect(0, 0, 10, 10)), false},
		{"dark illustration", darkRaster(), true},
	} {
		var b bytes.Buffer
		if err := png.Encode(&b, tc.im); err != nil {
			t.Fatal(err)
		}
		got, err := checkedRaster(b.Bytes())
		if (err == nil) != tc.good {
			t.Errorf("%s: %v", tc.name, err)
		}
		if tc.good && (len(got.Data) == 0 || len(got.Hash) != 64 || len(got.Modifications) == 0) {
			t.Fatal("missing normalized pixels or modifications")
		}
	}
	if _, err := checkedRaster([]byte("<html>not an image</html>")); err == nil {
		t.Fatal("accepted HTML")
	}
}
func darkRaster() image.Image {
	im := image.NewRGBA(image.Rect(0, 0, 200, 200))
	for y := range 200 {
		for x := range 200 {
			im.Set(x, y, color.RGBA{R: byte(x % 10), B: byte(y % 20), A: 255})
		}
	}
	return im
}

func TestRasterChecksEXIFAnimatedAndScope(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, darkRaster(), nil); err != nil {
		t.Fatal(err)
	}
	raw := jpg.Bytes()
	if _, err := checkedRaster(withEXIFOrientation(raw, 1)); err != nil {
		t.Fatalf("upright EXIF rejected: %v", err)
	}
	if _, err := checkedRaster(withEXIFOrientation(raw, 6)); err == nil {
		t.Fatal("non-upright EXIF accepted")
	}

	var p bytes.Buffer
	if err := png.Encode(&p, darkRaster()); err != nil {
		t.Fatal(err)
	}
	if _, err := checkedRaster(insertPNGChunkBeforeIDAT(p.Bytes(), "acTL", make([]byte, 8))); err == nil {
		t.Fatal("animated PNG accepted")
	}
	if _, err := checkedRaster(insertPNGChunkBeforeIDAT(p.Bytes(), "tEXt", []byte("Comment\x00acTL"))); err != nil {
		t.Fatalf("static PNG with acTL text rejected: %v", err)
	}

	c := NewCommonsClient()
	if _, err := c.get(context.Background(), "http://127.0.0.1/secret.png", true, 1024); err == nil {
		t.Fatal("loopback asset URL accepted")
	}
	if _, err := c.get(context.Background(), "https://example.com/file.png", true, 1024); err == nil {
		t.Fatal("off-Commons asset URL accepted")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCommonsCandidatesRequestBoundedThumbnailsAndRejectNonRaster(t *testing.T) {
	var seenQuery string
	c := &CommonsClient{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seenQuery = r.URL.RawQuery
		body := `{"query":{"pages":[
			{"title":"File:Photo.jpg","imageinfo":[{"url":"https://upload.wikimedia.org/full.jpg","thumburl":"https://upload.wikimedia.org/thumb/1024px-full.jpg","descriptionurl":"https://commons.wikimedia.org/wiki/File:Photo.jpg","mime":"image/jpeg","width":4000,"height":3000,"thumbwidth":1024,"thumbheight":768,"extmetadata":{"LicenseShortName":{"value":"CC BY 4.0"},"LicenseUrl":{"value":"https://creativecommons.org/licenses/by/4.0/"},"Copyrighted":{"value":"True"},"Artist":{"value":"Creator"}}}]},
			{"title":"File:Vector.svg","imageinfo":[{"url":"https://upload.wikimedia.org/vector.svg","thumburl":"https://upload.wikimedia.org/thumb/1024px-vector.svg.png","descriptionurl":"https://commons.wikimedia.org/wiki/File:Vector.svg","mime":"image/svg+xml","width":1200,"height":800,"thumbwidth":1024,"thumbheight":683,"extmetadata":{"LicenseShortName":{"value":"CC0"},"LicenseUrl":{"value":"https://creativecommons.org/publicdomain/zero/1.0/"},"Copyrighted":{"value":"False"}}}]}
		]}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Request:    r,
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}}
	got, rejected, err := c.Candidates(context.Background(), "suspension bridge", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"iiurlwidth=800", "iiurlheight=800", "mime", "filetype%3Abitmap"} {
		if !strings.Contains(seenQuery, want) {
			t.Errorf("query %q missing %q", seenQuery, want)
		}
	}
	if len(got) != 1 || rejected != 1 {
		t.Fatalf("got=%d rejected=%d, want 1 and 1", len(got), rejected)
	}
	if got[0].Asset != "https://upload.wikimedia.org/full.jpg" {
		t.Errorf("asset = %q, want original asset url", got[0].Asset)
	}
	if got[0].FetchedURL != "https://upload.wikimedia.org/thumb/1024px-full.jpg" || got[0].FetchURL() != got[0].FetchedURL {
		t.Errorf("fetched = %q (%q), want bounded thumburl", got[0].FetchedURL, got[0].FetchURL())
	}
	if !strings.Contains(strings.Join(got[0].Modifications, "; "), "1024x768 Commons thumbnail of 4000x3000 original") {
		t.Errorf("modifications = %v", got[0].Modifications)
	}
	if !strings.Contains(got[0].LicenseNotice, "indicate modifications") {
		t.Errorf("license_notice = %q", got[0].LicenseNotice)
	}
}

func TestCommonsAcceptsThumbWikimediaAndRetriesBusySearch(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 120, 120))
	for y := range 120 {
		for x := range 120 {
			im.Set(x, y, color.RGBA{R: byte(x * 2), G: byte(y * 2), B: 140, A: 255})
		}
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, im, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	var searchCalls int
	var downloadedHost string
	c := &CommonsClient{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "thumb.wikimedia.org" {
			downloadedHost = r.URL.Hostname()
			return &http.Response{
				StatusCode: http.StatusOK,
				Request:    r,
				Body:       io.NopCloser(bytes.NewReader(jpg.Bytes())),
			}, nil
		}
		searchCalls++
		if searchCalls == 1 {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Request:    r,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}
		if searchCalls == 2 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Request:    r,
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"cirrussearch-too-busy-error","info":"Search is currently too busy."}}`)),
			}, nil
		}
		body := `{"query":{"pages":[
			{"title":"File:Bridge.jpg","imageinfo":[{"url":"https://upload.wikimedia.org/wikipedia/commons/0/05/Bridge.jpg","thumburl":"https://thumb.wikimedia.org/wikipedia/commons/thumb/0/05/Bridge.jpg/800px-Bridge.jpg","descriptionurl":"https://commons.wikimedia.org/wiki/File:Bridge.jpg","mime":"image/jpeg","width":2400,"height":1600,"thumbwidth":800,"thumbheight":533,"extmetadata":{"CommonsMetadataExtension":{"value":1.2},"LicenseShortName":{"value":"CC BY 4.0"},"LicenseUrl":{"value":"https://creativecommons.org/licenses/by/4.0/"},"Copyrighted":{"value":"True"},"Artist":{"value":"Creator"}}}]}
		]}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Request:    r,
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}}

	got, rejected, err := c.Candidates(context.Background(), "suspension bridge", nil)
	if err != nil {
		t.Fatalf("Candidates failed after transient busy errors: %v", err)
	}
	if searchCalls != 3 || len(got) != 1 || rejected != 0 {
		t.Fatalf("calls=%d len=%d rejected=%d, want 3, 1, 0", searchCalls, len(got), rejected)
	}
	if got[0].FetchURL() != "https://thumb.wikimedia.org/wikipedia/commons/thumb/0/05/Bridge.jpg/800px-Bridge.jpg" {
		t.Fatalf("FetchURL = %q", got[0].FetchURL())
	}
	dl, err := c.Download(context.Background(), got[0])
	if err != nil {
		t.Fatalf("Download from thumb.wikimedia.org failed: %v", err)
	}
	if downloadedHost != "thumb.wikimedia.org" || len(dl.Data) == 0 {
		t.Fatalf("unexpected download host=%q len=%d", downloadedHost, len(dl.Data))
	}
}

func TestCommonsStopsImmediatelyOnPermanentAPIError(t *testing.T) {
	var calls int
	c := &CommonsClient{client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusOK,
			Request:    r,
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"badquery","info":"Invalid query"}}`)),
		}, nil
	})}}
	if _, _, err := c.Candidates(context.Background(), "suspension bridge", nil); err == nil {
		t.Fatal("expected error for permanent Commons API error")
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (no retry on non-transient API error)", calls)
	}
}

func TestCheckedRasterScalesLargePhotosProportionally(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 2400, 1600))
	for y := 0; y < 1600; y += 8 {
		for x := 0; x < 2400; x += 8 {
			im.Set(x, y, color.RGBA{R: byte(x), G: byte(y), B: byte(x ^ y), A: 255})
		}
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, im, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	out, err := checkedRaster(jpg.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Hash) != 64 || len(out.Data) > maxExportBytes {
		t.Fatalf("unexpected hash=%q size=%d", out.Hash, len(out.Data))
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(out.Data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != maxExportDim || cfg.Height != 533 {
		t.Fatalf("scaled size = %dx%d, want %dx533", cfg.Width, cfg.Height, maxExportDim)
	}
	joined := strings.Join(out.Modifications, "; ")
	for _, want := range []string{"converted JPEG to PNG", "downscaled proportionally from 2400x1600 to 800x533", "re-encoded inert PNG (stripped metadata)"} {
		if !strings.Contains(joined, want) {
			t.Errorf("modifications %q missing %q", joined, want)
		}
	}
}

func TestCheckedRasterRecordsAlphaFlattening(t *testing.T) {
	alphaIm := image.NewNRGBA(image.Rect(0, 0, 120, 120))
	for y := range 120 {
		for x := range 120 {
			a := uint8(128)
			if x%2 == 0 {
				a = 255
			}
			alphaIm.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 90, A: a})
		}
	}
	var alphaBuf bytes.Buffer
	if err := png.Encode(&alphaBuf, alphaIm); err != nil {
		t.Fatal(err)
	}
	alphaOut, err := checkedRaster(alphaBuf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(alphaOut.Modifications, "; "), "flattened transparency onto white") {
		t.Errorf("alpha modifications = %v", alphaOut.Modifications)
	}
}

func withEXIFOrientation(raw []byte, orientation uint16) []byte {
	var tiff bytes.Buffer
	tiff.WriteString("MM")
	_ = binary.Write(&tiff, binary.BigEndian, uint16(42))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(8))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(1))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(0x112))
	_ = binary.Write(&tiff, binary.BigEndian, uint16(3))
	_ = binary.Write(&tiff, binary.BigEndian, uint32(1))
	_ = binary.Write(&tiff, binary.BigEndian, orientation)
	_ = binary.Write(&tiff, binary.BigEndian, uint16(0))
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	var out bytes.Buffer
	out.Write(raw[:2])
	out.Write([]byte{0xff, 0xe1})
	_ = binary.Write(&out, binary.BigEndian, uint16(len(payload)+2))
	out.Write(payload)
	out.Write(raw[2:])
	return out.Bytes()
}

func insertPNGChunkBeforeIDAT(raw []byte, kind string, data []byte) []byte {
	pos := bytes.Index(raw, []byte("IDAT")) - 4
	var chunk bytes.Buffer
	_ = binary.Write(&chunk, binary.BigEndian, uint32(len(data)))
	chunk.WriteString(kind)
	chunk.Write(data)
	_ = binary.Write(&chunk, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(kind), data...)))
	var out bytes.Buffer
	out.Write(raw[:pos])
	out.Write(chunk.Bytes())
	out.Write(raw[pos:])
	return out.Bytes()
}
