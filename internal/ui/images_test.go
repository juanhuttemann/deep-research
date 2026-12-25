package ui

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

func TestImageAssetsAndPDFUseApprovedPixels(t *testing.T) {
	result := imageFixture(t)
	para, hash := result.Images.Approved[0].Anchor, result.Images.Approved[0].Hash
	dir := t.TempDir()
	o := Options{OutDir: dir, Stderr: io.Discard}
	md, pdf, meta, _ := o.writeArtifacts(result, BuildMeta(result, nil, "quick", 0, 0))
	for _, f := range []string{md, pdf, meta} {
		if f == "" {
			t.Fatal("missing report artifact")
		}
	}
	m, err := LoadMeta(meta)
	if err != nil {
		t.Fatal(err)
	}
	ref := checkImageExports(t, md, pdf, para, m)
	checkImageLifecycle(t, dir, md, meta, ref, hash, m)
}

func checkImageLifecycle(t *testing.T, dir, md, meta, ref, hash string, m *Meta) {
	loaded := LoadReportImages(nil, meta, m.Images)
	if len(loaded.Approved) != 1 || imageHash(loaded.Approved[0].Data) != hash {
		t.Fatal("failed to load captured asset")
	}
	if len(matchingImages("Different paragraph", loaded, maxReportImages).Approved) != 0 {
		t.Fatal("stale anchor retained")
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(md), ref), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(LoadReportImages(nil, meta, m.Images).Approved) != 0 {
		t.Fatal("changed asset accepted")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	rel, err := filepath.Rel(dir, meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := DeleteRun(root, rel, Expected{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(md), ref)); !os.IsNotExist(err) {
		t.Fatalf("image not deleted: %v", err)
	}
}

func imageFixture(t *testing.T) *agent.ResearchResult {
	t.Helper()
	para := "A suspension bridge carries the deck from vertical hangers connected to the main cables, which pass over towers."
	im := image.NewRGBA(image.Rect(0, 0, 240, 120))
	for y := range 120 {
		for x := range 240 {
			im.Set(x, y, color.RGBA{R: byte(x), G: byte(y), A: 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	hash := imageHash(b.Bytes())
	result := &agent.ResearchResult{Question: "Bridge mechanics", Summary: &agent.Summary{Report: para}, Images: &agent.ImageSelection{Rejected: map[string]int{}, Approved: []agent.ReportImage{{
		CommonsImage: tools.CommonsImage{Artist: "Example author", License: "CC BY 4.0", LicenseURL: "https://creativecommons.org/licenses/by/4.0/", Source: "https://commons.wikimedia.org/wiki/File:Example.png"},
		File:         "image-" + hash + ".png", Hash: hash, Anchor: para, Caption: "An illustration of the bridge", Alt: "A bridge drawing", Verdict: "approved", Data: b.Bytes(),
	}}}}

	return result
}
func checkImageExports(t *testing.T, md, pdf, para string, m *Meta) string {
	t.Helper()
	data, err := os.ReadFile(md)
	if err != nil {
		t.Fatal(err)
	}
	ref := m.Images.Approved[0].File
	if !strings.Contains(string(data), para+"\n\n![A bridge drawing]("+ref+")") || !strings.Contains(string(data), "Example author") {
		t.Fatalf("missing placement or credit: %s", data)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(md), ref)); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(pdf)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("/Subtype /Image /Width 240 /Height 120")) {
		t.Fatal("PDF did not embed raster")
	}
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(body, []byte(`"Data"`)) || len(m.Images.Approved[0].Data) != 0 {
		t.Fatal("serialized image bytes")
	}

	return ref
}

type visionFixture struct {
	fakeAssistant
	probes, verdicts int
	fail             bool
}

func (f *visionFixture) VerifyVision(context.Context) error {
	f.probes++
	if f.fail {
		return errors.New("text-only model")
	}
	return nil
}
func (f *visionFixture) InspectImage(context.Context, string, []byte, string) (string, error) {
	f.verdicts++
	return `{"approved":true,"paragraph":0,"caption":"Fixture illustration","alt":"Colored illustration","reason":"matches passage"}`, nil
}

type commonsFixture struct {
	im                 agent.ReportImage
	queries, downloads int
}

func (c *commonsFixture) Candidates(context.Context, string, []string) ([]tools.CommonsImage, int, error) {
	c.queries++
	return []tools.CommonsImage{c.im.CommonsImage}, 0, nil
}
func (c *commonsFixture) Download(context.Context, tools.CommonsImage) (tools.DownloadedImage, error) {
	c.downloads++
	return tools.DownloadedImage{Data: c.im.Data, Hash: c.im.Hash, Modifications: c.im.Modifications}, nil
}

func TestDriverImageSettingGatesResearchAndSelection(t *testing.T) {
	for _, tc := range []struct {
		name          string
		enabled, fail bool
		want          int
	}{
		{"off", false, false, 0}, {"failed probe", true, true, 0}, {"enabled", true, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := imageFixture(t)
			a := &visionFixture{fakeAssistant: fakeAssistant{summary: fixture.Summary.Report, tokensPerCall: 1}, fail: tc.fail}
			src := &commonsFixture{im: fixture.Images.Approved[0]}
			d := NewDriver(a, &MultiSink{}, nil, 1)
			d.imageSource = src
			plan := PlanFor("Bridge mechanics", DepthModes[1], []SubTopic{{ID: "1", Name: "Mechanics", Query: "Bridge mechanics"}}, 1)
			plan.Report.Images = tc.enabled
			plan.NoFollowUps = true
			result, err := d.Run(context.Background(), plan)
			if (err != nil) != tc.fail {
				t.Fatalf("run failed: %v", err)
			}
			if tc.fail && a.tokens.Load() != 0 {
				t.Fatal("research spent before preflight")
			}
			if a.verdicts != tc.want || src.downloads != tc.want {
				t.Fatalf("verdicts=%d downloads=%d", a.verdicts, src.downloads)
			}
			if !tc.enabled && (a.probes != 0 || src.queries != 0) {
				t.Fatal("off touched image provider")
			}
			if tc.want > 0 && (result.Images == nil || len(result.Images.Approved) != tc.want) {
				t.Fatalf("result images = %+v", result.Images)
			}
		})
	}
}

type fencedBudgetVision struct {
	fakeAssistant
	verdicts int
}

func (*fencedBudgetVision) VerifyVision(context.Context) error { return nil }
func (v *fencedBudgetVision) InspectImage(context.Context, string, []byte, string) (string, error) {
	v.verdicts++
	return fmt.Sprintf("```json\n{\"approved\":true,\"paragraph\":%d,\"caption\":\"Caption %d\",\"alt\":\"Alt %d\",\"reason\":\"relevant\"}\n```", v.verdicts-1, v.verdicts, v.verdicts), nil
}

type manyCommonsFixture struct {
	candidates []tools.CommonsImage
	data       []byte
	hashes     []string
}

func (m *manyCommonsFixture) Candidates(context.Context, string, []string) ([]tools.CommonsImage, int, error) {
	return m.candidates, 0, nil
}
func (m *manyCommonsFixture) Download(_ context.Context, im tools.CommonsImage) (tools.DownloadedImage, error) {
	for i, c := range m.candidates {
		if c.Asset == im.Asset {
			return tools.DownloadedImage{Data: m.data, Hash: m.hashes[i], Modifications: im.Modifications}, nil
		}
	}
	return tools.DownloadedImage{}, errors.New("not found")
}

func TestImageSelectionCapsAndFencedVerdictAndAnchorSafety(t *testing.T) {
	para := func(n int) string {
		return fmt.Sprintf("Paragraph %d explains an independent verified aspect of suspension bridge cables, towers, anchorages and deck stiffness in detail.", n)
	}
	report := strings.Join([]string{para(1), para(2), para(3), para(4), para(5), para(6), "![untrusted](https://example.com/beacon.png)"}, "\n\n")
	base := imageFixture(t).Images.Approved[0]
	var candidates []tools.CommonsImage
	var hashes []string
	for i := range 15 {
		c := base.CommonsImage
		c.Asset = fmt.Sprintf("https://upload.wikimedia.org/%d.png", i)
		candidates = append(candidates, c)
		hashes = append(hashes, fmt.Sprintf("%064x", i+1))
	}
	a := &fencedBudgetVision{fakeAssistant: fakeAssistant{summary: report}}
	d := NewDriver(a, &MultiSink{}, nil, 1)
	d.imageSource = &manyCommonsFixture{candidates: candidates, data: base.Data, hashes: hashes}
	plan := PlanFor("Bridge mechanics", DepthModes[1], []SubTopic{{ID: "1", Name: "Mechanics", Query: "Bridge mechanics"}}, 1)
	plan.Report.Images = true
	plan.NoFollowUps = true

	result, err := d.Run(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if a.verdicts != maxReportImages || len(result.Images.Approved) != maxReportImages {
		t.Fatalf("verdicts=%d approved=%d, want %d", a.verdicts, len(result.Images.Approved), maxReportImages)
	}
	placed := WithReportImages(report, result.Images)
	if strings.Count(placed, "image-") != maxReportImages {
		t.Fatalf("placed images = %d, want %d", strings.Count(placed, "image-"), maxReportImages)
	}
	if !strings.Contains(placed, "![untrusted](https://example.com/beacon.png)") {
		t.Fatal("unrelated report text altered")
	}

	// Verify maxVisionVerdicts cap (12) when every candidate is rejected.
	d2 := NewDriver(&visionRejectAll{fakeAssistant: fakeAssistant{summary: report}}, &MultiSink{}, nil, 1)
	d2.imageSource = &manyCommonsFixture{candidates: candidates, data: base.Data, hashes: hashes}
	if _, err := d2.Run(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if d2.Agent.(*visionRejectAll).verdicts != maxVisionVerdicts {
		t.Fatalf("verdict calls = %d, want cap %d", d2.Agent.(*visionRejectAll).verdicts, maxVisionVerdicts)
	}
}

type visionRejectAll struct {
	fakeAssistant
	verdicts int
}

func (*visionRejectAll) VerifyVision(context.Context) error { return nil }
func (v *visionRejectAll) InspectImage(context.Context, string, []byte, string) (string, error) {
	v.verdicts++
	return `{"approved":false,"reason":"off-topic"}`, nil
}

func TestPDFEmbedsVerifiedDiagramPixelsLosslessly(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 800, 600))
	wantRGB := make([]byte, 800*600*3)
	var s uint32 = 1
	for y := range 600 {
		for x := range 800 {
			s = s*1664525 + 1013904223
			r, g, b := byte(s>>24), byte(s>>16), byte(s>>8)
			im.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
			off := (y*800 + x) * 3
			wantRGB[off], wantRGB[off+1], wantRGB[off+2] = r, g, b
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	hash := imageHash(b.Bytes())
	file := "bridge.assets/image-" + hash + ".png"
	sel := &agent.ImageSelection{Approved: []agent.ReportImage{{
		File: file, Hash: hash, Verdict: "approved", Data: b.Bytes(),
	}}}
	pdf := buildReportPDF("![Diagram]("+file+")", "", nil, imageRasters(sel))
	if bytes.Contains(pdf, []byte("/DCTDecode")) {
		t.Fatal("PDF converted verified pixels with lossy DCTDecode")
	}
	marker := []byte("/Subtype /Image /Width 800 /Height 600 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode")
	idx := bytes.Index(pdf, marker)
	if idx < 0 {
		t.Fatal("missing lossless FlateDecode image object")
	}
	start := bytes.Index(pdf[idx:], []byte("stream\n"))
	end := bytes.Index(pdf[idx:], []byte("\nendstream"))
	if start < 0 || end <= start {
		t.Fatal("malformed image stream")
	}
	zr, err := zlib.NewReader(bytes.NewReader(pdf[idx+start+len("stream\n") : idx+end]))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zr.Close() }()
	gotRGB, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotRGB, wantRGB) {
		t.Fatalf("embedded PDF pixels differ from verified PNG (%d vs %d bytes)", len(gotRGB), len(wantRGB))
	}
}

func TestMarkdownAndPDFEscapeFilenamesWithSpaces(t *testing.T) {
	result := imageFixture(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "Bridge report (v1).md")
	copyRes := *result
	copyRes.Images = ImagesForOutput(out, result.Images)
	md := MarkdownReport(&copyRes)
	wantDest := "Bridge%20report%20%28v1%29.assets/image-" + result.Images.Approved[0].Hash + ".png"
	if !strings.Contains(md, "!["+result.Images.Approved[0].Alt+"]("+wantDest+")") {
		t.Fatalf("escaped destination %q missing from markdown:\n%s", wantDest, md)
	}
	if _, err := os.Stat(filepath.Join(dir, copyRes.Images.Approved[0].File)); err != nil {
		t.Fatalf("saved spaced asset missing: %v", err)
	}

	doc := goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser().Parse(text.NewReader([]byte(md)))
	var imgDest string
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if im, ok := n.(*ast.Image); ok && entering {
			imgDest = string(im.Destination)
		}
		return ast.WalkContinue, nil
	})
	if imgDest != wantDest {
		t.Fatalf("goldmark parsed image destination = %q, want %q", imgDest, wantDest)
	}
	pdf := buildReportPDF(md, "", nil, imageRasters(copyRes.Images))
	if !bytes.Contains(pdf, []byte("/Subtype /Image /Width 240 /Height 120")) {
		t.Fatal("PDF failed to embed raster referenced by escaped spaced path")
	}
}

func TestCommonsTitlesReadsImageLinksSeparately(t *testing.T) {
	got := commonsTitles([]agent.Finding{{
		URL:        "https://en.example/article",
		Content:    "text",
		Status:     "ok",
		ImageLinks: []string{"https://commons.wikimedia.org/wiki/File:Bridge.jpg"},
	}})
	if !slices.Equal(got, []string{"File:Bridge.jpg"}) {
		t.Fatalf("commonsTitles = %q, want [File:Bridge.jpg]", got)
	}
}

func TestMergeFindingsPreservesImageLinksWhenReplacingDegraded(t *testing.T) {
	u := "https://en.example/article"
	merged := mergeFindings([]agent.Finding{
		{URL: u, Status: "degraded", Content: "snippet"},
		{URL: u + "/", Status: "ok", Content: "full page", Reader: "direct/1", ImageLinks: []string{"https://commons.wikimedia.org/wiki/File:Bridge.jpg"}},
	})
	if len(merged) != 1 || len(merged[0].ImageLinks) != 1 || merged[0].ImageLinks[0] != "https://commons.wikimedia.org/wiki/File:Bridge.jpg" {
		t.Fatalf("merged = %+v", merged)
	}
	if titles := commonsTitles(merged); !slices.Equal(titles, []string{"File:Bridge.jpg"}) {
		t.Fatalf("commonsTitles = %q, want [File:Bridge.jpg]", titles)
	}
}

func TestConfirmBriefRejectsUnverifiedImagesBeforeRefining(t *testing.T) {
	a := &visionFixture{fail: true}
	r := NewRenderer(discardWriter{}, Theme{})
	plan := PlanFor("Bridge mechanics", DepthModes[1], []SubTopic{{ID: "1", Name: "Mechanics", Query: "Bridge mechanics"}}, 1)
	o := Options{Question: "Bridge mechanics", Assistant: a, KeyScript: "i\r"}

	got, cancelled := o.confirmBrief(context.Background(), NewByteReader([]byte("i\r")), r, plan, false)
	if cancelled {
		t.Fatal("unexpected cancel")
	}
	if a.probes != 1 || len(a.readings) != 0 {
		t.Fatalf("probes=%d plans=%d, want 1 and 0", a.probes, len(a.readings))
	}
	if got.Report.Images {
		t.Fatal("unverified images toggle was accepted")
	}
	if !strings.Contains(r.briefNote, "text-only model") {
		t.Fatalf("briefNote = %q, want vision error", r.briefNote)
	}

	preEnabled := PlanFor("Bridge mechanics", DepthModes[1], []SubTopic{{ID: "1", Name: "Mechanics", Query: "Bridge mechanics"}}, 1)
	preEnabled.Report.Images = true
	a2 := &visionFixture{fail: true}
	r2 := NewRenderer(discardWriter{}, Theme{})
	o2 := Options{Question: "Bridge mechanics", Assistant: a2, KeyScript: "padd more\n\r"}
	_, cancelled = o2.confirmBrief(context.Background(), NewByteReader([]byte("padd more\n\r")), r2, preEnabled, false)
	if cancelled {
		t.Fatal("unexpected cancel")
	}
	if a2.probes != 1 || len(a2.readings) != 0 {
		t.Fatalf("pre-enabled probes=%d plans=%d, want 1 and 0", a2.probes, len(a2.readings))
	}
	if !strings.Contains(r2.briefNote, "text-only model") {
		t.Fatalf("pre-enabled briefNote = %q, want vision error", r2.briefNote)
	}
}

func TestWithReportImagesDisplaysModificationsAndShareAlikeNotice(t *testing.T) {
	para := "A suspension bridge carries the deck from vertical hangers connected to the main cables, which pass over towers."
	hash := strings.Repeat("a", 64)
	sel := &agent.ImageSelection{Approved: []agent.ReportImage{{
		CommonsImage: tools.CommonsImage{
			Title:         "Bridge.jpg",
			Artist:        "Example author",
			Source:        "https://commons.wikimedia.org/wiki/File:Bridge.jpg",
			Asset:         "https://upload.wikimedia.org/full.jpg",
			FetchedURL:    "https://upload.wikimedia.org/thumb/800px-full.jpg",
			License:       "CC BY-SA 4.0",
			LicenseURL:    "https://creativecommons.org/licenses/by-sa/4.0/",
			Modifications: []string{"fetched 800x600 Commons thumbnail of 4000x3000 original", "converted JPEG to PNG"},
		},
		File:    "image-" + hash + ".png",
		Hash:    hash,
		Anchor:  para,
		Caption: "Suspension bridge towers",
		Alt:     "Bridge towers diagram",
		Verdict: "approved",
	}}}
	got := WithReportImages(para, sel)
	for _, want := range []string{"Modified: fetched 800x600 Commons thumbnail", "converted JPEG to PNG", "ShareAlike required"} {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q:\n%s", want, got)
		}
	}
}

type queryCommonsFixture struct {
	im    tools.CommonsImage
	seen  []string
	match string
}

func (q *queryCommonsFixture) Candidates(_ context.Context, query string, _ []string) ([]tools.CommonsImage, int, error) {
	q.seen = append(q.seen, query)
	if query == q.match {
		return []tools.CommonsImage{q.im}, 0, nil
	}
	return nil, 0, nil
}

func (q *queryCommonsFixture) Download(context.Context, tools.CommonsImage) (tools.DownloadedImage, error) {
	return tools.DownloadedImage{}, nil
}

func TestDiscoverImagesFallsBackToShortQuestionKeywords(t *testing.T) {
	fixture := imageFixture(t)
	src := &queryCommonsFixture{im: fixture.Images.Approved[0].CommonsImage, match: "suspension bridges"}
	plan := PlanFor("How do suspension bridges carry loads?", DepthModes[1], []SubTopic{
		{ID: "1", Name: "Load path", Query: "suspension bridge main cable tension tower compression anchorage horizontal thrust"},
	}, 1)
	sel := &agent.ImageSelection{Rejected: map[string]int{}}
	got := discoverImages(context.Background(), src, plan, nil, sel)
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1; queries tried: %v", len(got), src.seen)
	}
	wantOrder := []string{
		"suspension bridge main cable tension tower compression anchorage horizontal thrust",
		"suspension bridges carry",
		"suspension bridges",
	}
	if !slices.Equal(src.seen, wantOrder) {
		t.Fatalf("queries tried = %v, want %v", src.seen, wantOrder)
	}
}
