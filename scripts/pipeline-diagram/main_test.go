package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestSVGIsCurrent fails when a checked-in picture is not what the code
// draws: someone edited the SVG by hand, or the drawing or a constant it
// reads from internal/ui changed without `make diagram`.
func TestSVGIsCurrent(t *testing.T) {
	for _, p := range pictures {
		want, err := p.draw()
		if err != nil {
			t.Fatalf("draw %s: %v", p.path, err)
		}
		if string(read(t, p.path)) != want {
			t.Errorf("%s is stale: run make diagram", p.path)
		}
	}
}

// TestPNGIsCurrent fails when a PNG is not a whole picture made from the
// checked-in SVG, whose digest png.mjs writes into it.
func TestPNGIsCurrent(t *testing.T) {
	for _, name := range []string{"docs/images/pi-cover", "docs/images/pi-gallery", "site/og"} {
		sum := sha256.Sum256(read(t, name+".svg"))
		b := read(t, name+".png")
		if _, err := png.Decode(bytes.NewReader(b)); err != nil {
			t.Errorf("%s.png: %v", name, err)
		}
		if !bytes.Contains(b, []byte("svg-sha256\x00"+hex.EncodeToString(sum[:]))) {
			t.Errorf("%s.png is stale: run make diagram", name)
		}
	}
}

// TestFaviconIsCurrent holds the favicon's PNG and .ico to the checked-in
// favicon.svg: the touch icon is a whole PNG, and both PNGs inside the .ico
// carry the SVG's digest.
func TestFaviconIsCurrent(t *testing.T) {
	sum := sha256.Sum256(read(t, "site/favicon.svg"))
	mark := []byte("svg-sha256\x00" + hex.EncodeToString(sum[:]))
	touch := read(t, "site/apple-touch-icon.png")
	if _, err := png.Decode(bytes.NewReader(touch)); err != nil {
		t.Errorf("apple-touch-icon.png: %v", err)
	}
	if !bytes.Contains(touch, mark) {
		t.Error("site/apple-touch-icon.png is stale: run make diagram")
	}
	if n := bytes.Count(read(t, "site/favicon.ico"), mark); n != 2 {
		t.Errorf("site/favicon.ico holds %d images of the current favicon, want 2: run make diagram", n)
	}
}

// TestPaletteIsTheServePages holds the pictures to the page's dark theme.
func TestPaletteIsTheServePages(t *testing.T) {
	_, dark, ok := strings.Cut(string(read(t, "internal/web/static/css/page.css")), ":root[data-theme=dark] {")
	dark, _, end := strings.Cut(dark, "}")
	if !ok || !end {
		t.Fatal("internal/web/static/css/page.css has no dark theme block")
	}
	for name, value := range palette {
		if !strings.Contains(dark, "--"+string(name)+": "+value+";") {
			t.Errorf("--%s is not %s in the serve page's dark theme", name, value)
		}
	}
}

// TestTextGuard pins the layout guard: text on other text or off the
// canvas must fail, not be drawn.
func TestTextGuard(t *testing.T) {
	st := style{size: 10, hue: fg}
	for name, place := range map[string]func(*canvas){
		"overlap": func(c *canvas) { c.text(10, 20, "one line", st); c.text(40, 22, "another", st) },
		"right":   func(c *canvas) { c.text(90, 20, "too long to fit", st) },
		"left":    func(c *canvas) { c.text(10, 20, "too long", st.at("end")) },
	} {
		c := &canvas{w: 100, h: 50}
		place(c)
		if c.check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c := &canvas{w: 100, h: 50}
	c.text(10, 20, "one line", st)
	c.text(10, 36, "another", st)
	if err := c.check(); err != nil {
		t.Errorf("two separate lines: %v", err)
	}
}
