package ui

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/png"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

type pdfRaster struct {
	width, height int
	rgb           []byte
}

func imageRasters(sel *agent.ImageSelection) map[string]pdfRaster {
	if sel == nil {
		return nil
	}
	out := map[string]pdfRaster{}
	for _, im := range sel.Approved {
		if !ValidImageFile(im.File, im.Hash) || imageHash(im.Data) != im.Hash || im.Verdict != "approved" {
			continue
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(im.Data))
		if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 12_000_000/cfg.Height {
			continue
		}
		decoded, err := png.Decode(bytes.NewReader(im.Data))
		if err != nil {
			continue
		}
		out[im.File] = pdfRaster{cfg.Width, cfg.Height, encodePDFRaster(decoded, cfg.Width, cfg.Height)}
	}
	return out
}

func encodePDFRaster(decoded image.Image, w, h int) []byte {
	var buf bytes.Buffer
	z, _ := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	row := make([]byte, w*3)
	for y := range h {
		for x := range w {
			r, g, b, _ := decoded.At(x, y).RGBA()
			row[x*3], row[x*3+1], row[x*3+2] = byte(r>>8), byte(g>>8), byte(b>>8)
		}
		_, _ = z.Write(row)
	}
	_ = z.Close()
	return buf.Bytes()
}

func (r pdfRaster) dimensions(width float64) (w, h float64) {
	w = width
	h = w * float64(r.height) / float64(r.width)
	if capHeight := float64(pdfTop-pdfMargin) * 0.65; h > capHeight {
		w *= capHeight / h
		h = capHeight
	}
	return
}

func (l *pdfLayout) reserveRasterCaption(blocks []pdfBlock, i int) {
	b := blocks[i]
	left := pdfMargin + float64(min(b.indent, pdfMaxIndent))*pdfIndentStep
	width := pdfPageWidth - pdfMargin - left
	_, h := b.raster.dimensions(width)
	for _, next := range blocks[i+1:] {
		if next.kind != blockPara {
			break
		}
		if len(next.runs) == 0 {
			continue
		}
		h += float64(len(wrapAtoms(pdfAtoms(next.runs), width, pdfBodySize)))*pdfBodyLeading + 20
		break
	}
	l.room(h + 16)
}

func (l *pdfLayout) raster(b pdfBlock, left float64) {
	width := pdfPageWidth - pdfMargin - left
	w, h := b.raster.dimensions(width)
	l.space(6)
	l.room(h)
	l.page.rasters = append(l.page.rasters, *b.raster)
	fmt.Fprintf(&l.page.ops, "q %s 0 0 %s %s %s cm /Im%d Do Q\n", pdfNum(w), pdfNum(h), pdfNum(left+(width-w)/2), pdfNum(l.y-h), len(l.page.rasters))
	l.y -= h
	l.space(6)
}

func rasterResources(p *pdfPage, add func(string) int) string {
	if len(p.rasters) == 0 {
		return ""
	}
	var refs []string
	for i, r := range p.rasters {
		n := add(fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n%s\nendstream", r.width, r.height, len(r.rgb), r.rgb))
		refs = append(refs, fmt.Sprintf("/Im%d %d 0 R", i+1, n))
	}
	return " /XObject << " + strings.Join(refs, " ") + " >>"
}
