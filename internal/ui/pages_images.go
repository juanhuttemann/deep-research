package ui

import (
	"bytes"
	"image/png"
	"slices"
	"strings"
	"sync"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// imageSpace is what an image takes of a report's PDF, in pages.
type imageSpace struct {
	own float64 // the image and its caption
	// laid adds the blank an image leaves behind when it does not fit the
	// rest of its page: at up to two thirds of a page, it often does not.
	laid float64
}

// imagesWithin is how many of images take at most room pages, the first at
// least, and the pages they take once laid out.
func imagesWithin(images []imageSpace, room float64) (n int, taken float64) {
	var own float64
	for _, im := range images[:min(len(images), maxReportImages)] {
		if own += im.own; n > 0 && own > room {
			break
		}
		n++
		taken += im.laid
	}
	return n, taken
}

// expectedImages is the space of the images the report of plan may get: a
// replay's are those its run captured, any other run's are not chosen yet.
func (d *Driver) expectedImages(plan *Plan, findings []agent.Finding, checkErr error) []imageSpace {
	if d.noImages(plan, findings, checkErr) != "" {
		return nil
	}
	if d.noCheckpoint {
		return savedImageSpaces(plan.Report, d.capturedImages)
	}
	if plan.Report.Pages <= 0 || !plan.Report.Images {
		return nil
	}
	return slices.Repeat([]imageSpace{unchosenImage()}, maxReportImages)
}

// savedImageSpaces is imageSpaces for a report in the shape spec, nil when
// it has no page target or no images.
func savedImageSpaces(spec ReportSpec, sel *agent.ImageSelection) []imageSpace {
	if spec.Pages <= 0 || !spec.Images {
		return nil
	}
	return imageSpaces(sel)
}

// imageSpaces measures the approved images of sel, as many as a report may
// have. Only their sizes are read, not their pixels.
func imageSpaces(sel *agent.ImageSelection) []imageSpace {
	if sel == nil {
		return nil
	}
	var out []imageSpace
	for _, im := range sel.Approved[:min(len(sel.Approved), maxReportImages)] {
		cfg, err := png.DecodeConfig(bytes.NewReader(im.Data))
		if err != nil || cfg.Width < 1 || cfg.Height < 1 {
			continue
		}
		out = append(out, measureImage(im, pdfRaster{width: cfg.Width, height: cfg.Height}))
	}
	return out
}

// unchosenImage is the space kept for an image before it is chosen: a
// square one, which the layout draws at the most height it gives any, with a
// caption, credit and license of the usual length.
var unchosenImage = sync.OnceValue(func() imageSpace {
	return measureImage(agent.ReportImage{
		CommonsImage: tools.CommonsImage{
			Title: "File:An illustration of the subject.jpg", Artist: "A contributor's name",
			Source:  "https://commons.wikimedia.org/wiki/File:An_illustration_of_the_subject.jpg",
			License: "CC BY-SA 4.0", LicenseURL: "https://creativecommons.org/licenses/by-sa/4.0/",
			Modifications: []string{"fetched 800x800 Commons thumbnail of 3000x3000 original", "converted JPEG to PNG"},
		},
		File: "image-" + strings.Repeat("0", 64) + ".png", Alt: "An illustration of the subject",
		Caption: "An illustration of the subject the paragraph above describes",
	}, pdfRaster{width: 1, height: 1})
})

// measureImage lays im out alone, for its own space, then below each
// paragraph of the sample explanation in turn: the blank it leaves depends
// on where on a page it falls, so it is the mean over them.
func measureImage(im agent.ReportImage, r pdfRaster) imageSpace {
	rasters := map[string]pdfRaster{im.File: r}
	placement := imagePlacement(im)
	sample := pageSample()
	blocks := strings.Split(strings.TrimSpace(sample), "\n\n")
	without := reportExtent(sample, "", nil)
	var added float64
	n := 0
	for i, b := range blocks {
		if strings.HasPrefix(b, "#") || strings.HasPrefix(b, "-") {
			continue
		}
		with := strings.Join(slices.Insert(slices.Clone(blocks), i+1, placement), "\n\n")
		added += reportExtent(with, "", nil, rasters) - without
		n++
	}
	return imageSpace{own: reportExtent(placement, "", nil, rasters), laid: added / float64(n)}
}
