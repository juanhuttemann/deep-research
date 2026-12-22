// Command pipeline-diagram draws the pictures that present drsh:
// docs/images/pipeline.svg, the run in the README, and
// docs/images/pi-cover.svg, the Pi extension's cover, and
// docs/images/pi-gallery.svg, its image in pi.dev's package list (png.mjs
// makes the PNGs npm and pi.dev show from these two), and the landing page's
// run figures, which steps.go splices into site/index.html. Edit run.go, pi.go,
// gallery.go or steps.go, then run `make diagram`. The tests fail while the checked-in files differ from what
// this draws, so a hand edit cannot drift from its source.
//
// The counts that the pipeline's code fixes (follow-up searches, fact-check
// calls, sub-topics per depth) are read from internal/ui, so they cannot go
// stale while the code changes under them. Text that runs into other text
// or off the canvas is an error here rather than a smear in the README.
package main

import (
	"fmt"
	"os"
)

// pictures is every file this draws, from the repo root.
var pictures = []struct {
	path string
	draw func() (string, error)
}{
	{"docs/images/pipeline.svg", drawRun},
	{"docs/images/pi-cover.svg", drawPi},
	{"docs/images/pi-gallery.svg", drawGallery},
	{sitePage, drawSite},
	{"site/favicon.svg", drawFavicon},
	{"site/og.svg", drawOG},
}

func main() {
	for _, p := range pictures {
		svg, err := p.draw()
		if err == nil {
			err = os.WriteFile(p.path, []byte(svg), 0o644)
		}
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "pipeline-diagram: %s: %v\n", p.path, err)
			os.Exit(1)
		}
	}
}
