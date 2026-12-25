package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// blankPNG is a w by h image, seed telling one's bytes from another's.
func blankPNG(t *testing.T, w, h, seed int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	im.Pix[0], im.Pix[3] = byte(seed), 255
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// poolImage is a downloaded picture of the tests' invented subject.
func poolImage(data []byte, n int) agent.ReportImage {
	hash := imageHash(data)
	return agent.ReportImage{
		CommonsImage: tools.CommonsImage{Title: fmt.Sprintf("File:Tide pool %d.jpg", n), Artist: "Example author",
			Asset:  fmt.Sprintf("https://upload.wikimedia.org/pool-%d.png", n),
			Source: fmt.Sprintf("https://commons.wikimedia.org/wiki/File:Tide_pool_%d.jpg", n), License: "CC BY-SA 4.0",
			LicenseURL: "https://creativecommons.org/licenses/by-sa/4.0/", Modifications: []string{"converted JPEG to PNG"}},
		Hash: hash, File: "image-" + hash + ".png", Alt: "A tide pool", Caption: "A tide pool after a storm",
		Verdict: "approved", Data: data,
	}
}

// explanation is words words shaped as pageSample is, each paragraph its own
// so that an image can be anchored to it.
func explanation(words int) string {
	var out []string
	for i, n := 0, 0; n < words; i++ {
		for _, b := range strings.Split(strings.TrimSpace(pageSample()), "\n\n") {
			if n >= words {
				break
			}
			if !strings.HasPrefix(b, "#") && !strings.HasPrefix(b, "-") {
				b = strings.Replace(b, "The evidence", fmt.Sprintf("Evidence %d", len(out)), 1)
			}
			out = append(out, b)
			n += len(strings.Fields(b))
		}
	}
	return strings.Join(out, "\n\n")
}

// obedient writes an explanation of the words it is asked for, and approves
// every image, spread over the report's paragraphs.
type obedient struct {
	fakeAssistant
	asked, verdicts int
	report          string
}

func (*obedient) VerifyVision(context.Context) error { return nil }

func (o *obedient) Summarize(_ context.Context, prompt string) (*agent.Summary, error) {
	m := regexp.MustCompile(`About (\d+) words for the explanation`).FindStringSubmatch(prompt)
	if m == nil {
		return nil, fmt.Errorf("no word budget in the prompt")
	}
	o.asked, _ = strconv.Atoi(m[1])
	o.report = explanation(o.asked)
	return &agent.Summary{Report: o.report}, nil
}

func (o *obedient) InspectImage(context.Context, string, []byte, string) (string, error) {
	o.verdicts++
	n := len(imageParagraphs(o.report))
	return fmt.Sprintf(`{"approved":true,"paragraph":%d,"caption":"A tide pool after a storm","alt":"A tide pool"}`,
		(o.verdicts*7)%n), nil
}

// near reports whether pages is as close to the target as a report without
// images comes, plain, or within a page of it.
func near(pages, target, plain int) bool {
	return max(pages-target, target-pages) <= max(1, plain-target, target-plain)
}

// The images were added to a report already written to fill the target: four
// of them put a PDF of about 5 pages at 8.
func TestPageTargetLeavesRoomForTheImages(t *testing.T) {
	// Room is kept for images as tall as the layout draws any, so four low
	// ones leave the PDF up to a page further below its target, never over.
	for size, slack := range map[[2]int]int{{80, 60}: 0, {60, 80}: 0, {80, 45}: 1} {
		for _, tc := range []struct{ pages, images int }{{3, 1}, {5, 3}, {10, 4}, {20, 4}} {
			plain, without := poolRun(t, ReportSpec{Pages: tc.pages}, 4, size)
			res, with := poolRun(t, ReportSpec{Pages: tc.pages, Images: true}, 4, size)
			if got := res.Images; len(got.Approved) != tc.images || got.Planned != tc.images {
				t.Errorf("%v, %d pages: %d images, %d planned; want %d", size, tc.pages, len(got.Approved), got.Planned, tc.images)
			}
			if with.asked >= without.asked {
				t.Errorf("%d pages with images asked %d words, %d without: no room kept", tc.pages, with.asked, without.asked)
			}
			if !near(res.PDFPages, tc.pages, plain.PDFPages) && !near(res.PDFPages+slack, tc.pages, plain.PDFPages) {
				t.Errorf("%v: %d pages, about %d asked; without images %d", size, res.PDFPages, tc.pages, plain.PDFPages)
			}
		}
	}
}

// One image is always allowed, whatever the target; without a target the
// images keep their own limit and nothing is planned.
func TestShortPageTargetStillAllowsAnImage(t *testing.T) {
	res, _ := poolRun(t, ReportSpec{Pages: 1, Images: true}, 4, [2]int{80, 60})
	if len(res.Images.Approved) != 1 || res.Images.Planned != 1 {
		t.Errorf("1 page: %d images, %d planned; want 1", len(res.Images.Approved), res.Images.Planned)
	}
	res, _ = poolRun(t, ReportSpec{Words: 1500, Images: true}, 6, [2]int{80, 60})
	if len(res.Images.Approved) != maxReportImages || res.Images.Planned != 0 {
		t.Errorf("no target: %d images, %d planned; want %d and 0", len(res.Images.Approved), res.Images.Planned, maxReportImages)
	}
}

// A run that got fewer images than it kept room for says so. One that could
// never have any, its sites leaving out Commons, keeps no room.
func TestPageTargetWithFewerImagesThanPlanned(t *testing.T) {
	res, _ := poolRun(t, ReportSpec{Pages: 10, Images: true}, 1, [2]int{80, 60})
	note := PDFPagesNote(res.PDFPages, 10, false, res.Images)
	if want := fmt.Sprintf("%d pages, about 10 asked · room was kept for 4 images, 1 used", res.PDFPages); res.PDFPages >= 10 || note != want {
		t.Errorf("note %q, want %q", note, want)
	}
	d := NewDriver(&obedient{}, &MultiSink{}, nil, 1)
	plan := &Plan{Report: ReportSpec{Pages: 10, Images: true}, Domains: []string{"pools.example"}}
	found := []agent.Finding{{URL: "https://pools.example/a", Content: "c", Status: "ok"}}
	if got := d.expectedImages(plan, found, nil); got != nil {
		t.Errorf("kept room for %d images a run without Commons cannot have", len(got))
	}
	plan.Domains = nil
	if got := d.expectedImages(plan, found, nil); len(got) != maxReportImages {
		t.Errorf("room for %d images, want %d", len(got), maxReportImages)
	}
	if got := d.expectedImages(plan, found, errors.New("check failed")); got != nil {
		t.Errorf("kept room for %d images a run with no check cannot have", len(got))
	}
}

// savedPools are n images as a run saved them, on the first paragraphs
// every explanation opens with.
func savedPools(t *testing.T, n int, size [2]int) *agent.ImageSelection {
	t.Helper()
	paragraphs := imageParagraphs(explanation(600))
	sel := &agent.ImageSelection{Planned: 4}
	for i := range n {
		im := poolImage(blankPNG(t, size[0], size[1], i+1), i)
		im.Anchor = paragraphs[i]
		sel.Approved = append(sel.Approved, im)
	}
	return sel
}

// A reshape puts the run's own images back, so it keeps room for those, at
// their sizes: none for a run that saved none.
func TestReshapeToPagesLeavesRoomForTheImages(t *testing.T) {
	path, m := reshapeRun(t, nil)
	reshape := func(sel *agent.ImageSelection, spec ReportSpec) (*Meta, int) {
		t.Helper()
		run := *m
		run.Images = Options{OutDir: filepath.Dir(path)}.saveImages(strings.TrimSuffix(filepath.Base(path), ".json"), sel)
		a := &obedient{}
		out, _ := reshapeTo(t, a, path, &run, spec)
		if err := os.RemoveAll(strings.TrimSuffix(path, ".json") + ".assets"); err != nil {
			t.Fatal(err)
		}
		return out, a.asked
	}
	plain, without := reshape(nil, ReportSpec{Pages: 10})
	if out, asked := reshape(nil, ReportSpec{Pages: 10, Images: true}); asked != without || out.Images.Planned != 0 {
		t.Errorf("no saved image: asked %d words, planned %d; want %d and 0", asked, out.Images.Planned, without)
	}
	four, asked := reshape(savedPools(t, 4, [2]int{80, 60}), ReportSpec{Pages: 10, Images: true})
	if len(four.Images.Approved) != 4 || four.Images.Planned != 4 || asked >= without {
		t.Errorf("%d images, %d planned, %d words of %d", len(four.Images.Approved), four.Images.Planned, asked, without)
	}
	if !near(four.PDFPages, 10, plain.PDFPages) {
		t.Errorf("%d pages, about 10 asked; without images %d", four.PDFPages, plain.PDFPages)
	}
	if _, wide := reshape(savedPools(t, 4, [2]int{80, 20}), ReportSpec{Pages: 10, Images: true}); wide <= asked {
		t.Errorf("four low images left %d words, four tall ones %d: not measured at their sizes", wide, asked)
	}
	short, _ := reshape(savedPools(t, 4, [2]int{80, 60}), ReportSpec{Pages: 2, Images: true})
	if len(short.Images.Approved) != 1 || short.Images.Planned != 1 || !strings.Contains(short.Images.Reason, "room for 1") {
		t.Errorf("2 pages: %d images, %d planned, %q; want the one the target has room for",
			len(short.Images.Approved), short.Images.Planned, short.Images.Reason)
	}
}

// A replay keeps room for the images its run captured, not for four.
func TestReplayKeepsRoomForTheCapturedImages(t *testing.T) {
	d := NewDriver(&obedient{}, &MultiSink{}, nil, 1)
	d.noCheckpoint, d.capturedImages = true, savedPools(t, 2, [2]int{80, 60})
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Pools", Query: "tide pools"}})
	plan.Report = ReportSpec{Pages: 10, Images: true}
	res, err := d.Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Images.Approved) != 2 || res.Images.Planned != 2 {
		t.Errorf("%d images, %d planned; want the 2 captured", len(res.Images.Approved), res.Images.Planned)
	}
}

// poolRun is a run in the shape spec whose source offers offered images.
func poolRun(t *testing.T, spec ReportSpec, offered int, size [2]int) (*agent.ResearchResult, *obedient) {
	t.Helper()
	src := &poolCommons{}
	for i := range offered {
		src.images = append(src.images, poolImage(blankPNG(t, size[0], size[1], i+1), i))
	}
	a := &obedient{}
	d := NewDriver(a, &MultiSink{}, nil, 1)
	d.imageSource = src
	plan := newTestPlan("quick", []agent.SubTopic{{ID: "1", Name: "Pools", Query: "tide pools"}})
	plan.Report = spec
	res, err := d.Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	return res, a
}

type poolCommons struct{ images []agent.ReportImage }

func (p *poolCommons) Candidates(context.Context, string, []string) ([]tools.CommonsImage, int, error) {
	var out []tools.CommonsImage
	for _, im := range p.images {
		out = append(out, im.CommonsImage)
	}
	return out, 0, nil
}

func (p *poolCommons) Download(_ context.Context, c tools.CommonsImage) (tools.DownloadedImage, error) {
	for _, im := range p.images {
		if im.Asset == c.Asset {
			return tools.DownloadedImage{Data: im.Data, Hash: im.Hash}, nil
		}
	}
	return tools.DownloadedImage{}, fmt.Errorf("no image %s", c.Asset)
}
