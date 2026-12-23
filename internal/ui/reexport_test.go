package ui

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/juanhuttemann/deep-research/internal/agent"
)

// savedImageRun is a run with an image, saved as a run saves it, whose .md
// and .pdf then hold only "old".
func savedImageRun(t *testing.T) (path string, m *Meta) {
	t.Helper()
	result := imageFixture(t)
	o := Options{OutDir: t.TempDir(), Stderr: io.Discard}
	md, pdf, path, _ := o.writeArtifacts(result, BuildMeta(result, nil, "quick", 0, 0))
	for _, f := range []string{md, pdf} {
		put(t, f, "old")
	}
	m, err := LoadMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, m
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// dirFiles is every file under dir with its content.
func dirFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out[p] = read(t, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// wantOnlyChanged fails for a file of before and after that differs and is
// not among changed.
func wantOnlyChanged(t *testing.T, before, after map[string]string, changed ...string) {
	t.Helper()
	for p, text := range after {
		if old, there := before[p]; (!there || old != text) && !slices.Contains(changed, p) {
			t.Errorf("%s was written", p)
		}
	}
	for p := range before {
		if _, there := after[p]; !there {
			t.Errorf("%s was removed", p)
		}
	}
}

func export(t *testing.T, path string, o ExportOptions) (written []string, warnings string) {
	t.Helper()
	var warned []string
	o.Warn = func(s string) { warned = append(warned, s) }
	written, err := ExportRun(path, o)
	if err != nil {
		t.Fatal(err)
	}
	return written, strings.Join(warned, "\n")
}

const embeddedImage = "/Subtype /Image /Width 240 /Height 120"

// With no file named, the run's .md and .pdf are made again with the saved
// image, and no other file of the run changes.
func TestExportRewritesTheRunsOwnFiles(t *testing.T) {
	path, m := savedImageRun(t)
	stem := strings.TrimSuffix(path, ".json")
	put(t, stem+".chat.jsonl", "{}\n")
	before := dirFiles(t, filepath.Dir(path))
	written, warned := export(t, path, ExportOptions{})
	if want := []string{stem + ".md", stem + ".pdf"}; !slices.Equal(written, want) || warned != "" {
		t.Fatalf("written = %v, warned %q; want %v", written, warned, want)
	}
	wantOnlyChanged(t, before, dirFiles(t, filepath.Dir(path)), written...)
	if !strings.Contains(read(t, stem+".md"), "]("+m.Images.Approved[0].File+")") {
		t.Error("the Markdown lost its image")
	}
	if !strings.Contains(read(t, stem+".pdf"), embeddedImage) {
		t.Error("the PDF lost its image")
	}
}

// The edit in effect is exported with the original; one replaced by it is not.
func TestExportRewritesTheEditInEffect(t *testing.T) {
	path, m := savedImageRun(t)
	stem := strings.TrimSuffix(path, ".json")
	for i, text := range []string{"First edit.", "Second edit."} {
		if _, _, err := SaveRevision(path, m, i, text, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{".r1.md", ".r1.pdf", ".r2.md", ".r2.pdf"} {
		put(t, stem+f, "old")
	}
	before := dirFiles(t, filepath.Dir(path))
	written, _ := export(t, path, ExportOptions{})
	if want := []string{stem + ".md", stem + ".pdf", stem + ".r2.md", stem + ".r2.pdf"}; !slices.Equal(written, want) {
		t.Fatalf("written = %v, want %v", written, want)
	}
	wantOnlyChanged(t, before, dirFiles(t, filepath.Dir(path)), written...)
	if md := read(t, stem+".r2.md"); !strings.Contains(md, "Second edit.") || !strings.Contains(md, "_Revision 2, edited") {
		t.Errorf("the edit's Markdown:\n%s", md)
	}
	if strings.Contains(read(t, stem+".md"), "Second edit.") {
		t.Error("the original's Markdown has the edit's text")
	}
	// A file named gets the report in effect.
	out := filepath.Join(t.TempDir(), "r.md")
	export(t, path, ExportOptions{MD: out})
	if !strings.Contains(read(t, out), "Second edit.") {
		t.Error("--md did not write the edit in effect")
	}
}

// An edit whose exports could not be written when it was saved names them
// once they are, so undoing it deletes them.
func TestExportNamesAnEditsMissingFiles(t *testing.T) {
	path, m := savedImageRun(t)
	stem := strings.TrimSuffix(path, ".json")
	for _, ext := range []string{".r1.md", ".r1.pdf"} {
		if err := os.Mkdir(stem+ext, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	saved, _, err := SaveRevision(path, m, 0, "Edited.", "")
	if err != nil || saved.MD != "" || saved.PDF != "" {
		t.Fatalf("saved = %+v, %v; want no exports", saved, err)
	}
	for _, ext := range []string{".r1.md", ".r1.pdf"} {
		if err := os.Remove(stem + ext); err != nil {
			t.Fatal(err)
		}
	}
	export(t, path, ExportOptions{})
	if _, _, err := UndoRevision(path, m, 1); err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{".r1.md", ".r1.pdf"} {
		if _, err := os.Stat(stem + ext); !os.IsNotExist(err) {
			t.Errorf("%s outlived its undo: %v", ext, err)
		}
	}
}

// A file named is the only one written, with its images beside a Markdown
// one under its own name.
func TestExportToNamedFiles(t *testing.T) {
	path, m := savedImageRun(t)
	before := dirFiles(t, filepath.Dir(path))
	dir := filepath.Join(t.TempDir(), "new")
	md, pdf := filepath.Join(dir, "copy.md"), filepath.Join(dir, "copy.pdf")
	image := filepath.Join(dir, "copy.assets", "image-"+m.Images.Approved[0].Hash+".png")

	if written, _ := export(t, path, ExportOptions{PDF: pdf}); !slices.Equal(written, []string{pdf}) {
		t.Fatalf("written = %v", written)
	}
	if got := dirFiles(t, dir); len(got) != 1 || !strings.Contains(got[pdf], embeddedImage) {
		t.Errorf("--pdf wrote %d files, or no image", len(got))
	}
	put(t, md, "in the way")
	if written, _ := export(t, path, ExportOptions{MD: md, PDF: pdf}); !slices.Equal(written, []string{md, image, pdf}) {
		t.Fatalf("written = %v", written)
	}
	if !strings.Contains(read(t, md), "](copy.assets/image-") {
		t.Errorf("the Markdown does not link its own copy of the image:\n%s", read(t, md))
	}
	if imageHash([]byte(read(t, image))) != m.Images.Approved[0].Hash {
		t.Error("the image copied is not the run's")
	}
	wantOnlyChanged(t, before, dirFiles(t, filepath.Dir(path)))
}

// The PDF already there may hold the only copy of an image whose file is
// gone or changed: it is not written over.
func TestExportKeepsAPDFWhoseImageIsLost(t *testing.T) {
	for name, lose := range map[string]func(string) error{
		"missing": os.Remove,
		"changed": func(p string) error { return os.WriteFile(p, []byte("changed"), 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			path, m := savedImageRun(t)
			if err := lose(filepath.Join(filepath.Dir(path), m.Images.Approved[0].File)); err != nil {
				t.Fatal(err)
			}
			before := dirFiles(t, filepath.Dir(path))
			written, err := ExportRun(path, ExportOptions{})
			if err == nil || !strings.Contains(err.Error(), "--pdf FILE") || len(written) != 0 {
				t.Fatalf("written = %v, err = %v; want a refusal naming --pdf", written, err)
			}
			wantOnlyChanged(t, before, dirFiles(t, filepath.Dir(path)))

			dir := t.TempDir()
			o := ExportOptions{MD: filepath.Join(dir, "c.md"), PDF: filepath.Join(dir, "c.pdf")}
			_, warned := export(t, path, o)
			if !strings.Contains(warned, "1 of the report's images is missing") {
				t.Errorf("warned %q, want the lost image", warned)
			}
			if strings.Contains(read(t, o.MD), "![") || strings.Contains(read(t, o.PDF), embeddedImage) {
				t.Error("the export shows an image it does not have")
			}
		})
	}
}

// The PDF is made with the pdf_font set now, and says so when none has a
// character or a file cannot be used.
func TestExportUsesTheFontsSetNow(t *testing.T) {
	path, _ := reshapeRun(t, func(m *Meta) { m.Report = "The sign reads 中." })
	pdf := strings.TrimSuffix(path, ".json") + ".pdf"
	missing := filepath.Join(t.TempDir(), "missing.ttf")
	withFallbackFonts(t, nil, []string{missing})
	_, warned := export(t, path, ExportOptions{})
	if !strings.Contains(warned, "no font has") || !strings.Contains(warned, missing) {
		t.Errorf("warned %q, want the lost character and the unusable font", warned)
	}
	if strings.Contains(pdfCopiedText(t, []byte(read(t, pdf))), "中") {
		t.Fatal("the PDF has a character no font has")
	}
	SetPDFFonts([]string{fontWith(t, t.TempDir(), "Mine.ttf", '中')})
	if _, warned := export(t, path, ExportOptions{}); warned != "" {
		t.Errorf("warned %q with a font for every character", warned)
	}
	if !strings.Contains(pdfCopiedText(t, []byte(read(t, pdf))), "中") {
		t.Error("the PDF was not drawn with the new pdf_font")
	}
}

// chartRun is a saved run whose report shows its chart, with the chart's
// file written.
func chartRun(t *testing.T, change func(*agent.Chart)) (path, chart string) {
	t.Helper()
	a, findings := velmarAnalysis(), velmarFindings()
	checkAnalysis(a, findings)
	governAll(a, quarterVerdicts(quarterQuotes), nil, findings)
	if change != nil {
		change(&a.Charts[0])
	}
	name := a.Charts[0].File
	path, _ = reshapeRun(t, func(m *Meta) {
		m.Analysis, m.Report = a, "Body.\n\n![Containers]("+name+")"
	})
	return path, name
}

// A Markdown file saved elsewhere has its charts beside it, and the PDF
// draws them.
func TestExportCopiesCharts(t *testing.T) {
	path, chart := chartRun(t, nil)
	dir := t.TempDir()
	o := ExportOptions{MD: filepath.Join(dir, "c.md"), PDF: filepath.Join(dir, "c.pdf")}
	written, warned := export(t, path, o)
	if want := []string{o.MD, filepath.Join(dir, chart), o.PDF}; !slices.Equal(written, want) || warned != "" {
		t.Fatalf("written = %v, warned %q; want %v", written, warned, want)
	}
	if chartFileName([]byte(read(t, filepath.Join(dir, chart)))) != chart {
		t.Error("the chart copied is not the one its name digests")
	}
	if !strings.Contains(read(t, o.PDF), pdfChartSeries+" rg") {
		t.Error("the PDF did not draw the chart")
	}
}

// A chart an older version drew another way cannot be made again under its
// name: its saved file is copied, and with that gone the reader is told.
func TestExportCopiesAnOlderRunsChart(t *testing.T) {
	svg := "<svg>drawn by an older version</svg>"
	path, chart := chartRun(t, func(ch *agent.Chart) { ch.File = chartFileName([]byte(svg)) })
	saved := filepath.Join(filepath.Dir(path), chart)
	put(t, saved, svg)
	dir := t.TempDir()
	if _, warned := export(t, path, ExportOptions{MD: filepath.Join(dir, "c.md")}); warned != "" || read(t, filepath.Join(dir, chart)) != svg {
		t.Errorf("the saved chart was not copied (warned %q)", warned)
	}
	if err := os.Remove(saved); err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	written, warned := export(t, path, ExportOptions{MD: filepath.Join(dir, "c.md")})
	if len(written) != 1 || !strings.Contains(warned, chart) {
		t.Errorf("written = %v, warned %q; want the lost chart named", written, warned)
	}
}

// The .json is never an export's target, by its name or a link to it.
func TestExportRefusesTheRunItself(t *testing.T) {
	path, _ := savedImageRun(t)
	before := dirFiles(t, filepath.Dir(path))
	link := filepath.Join(t.TempDir(), "link.md")
	if err := os.Symlink(path, link); err != nil {
		t.Skip(err)
	}
	both := filepath.Join(t.TempDir(), "both")
	for _, o := range []ExportOptions{{MD: path}, {PDF: path}, {MD: link}, {MD: both, PDF: both}} {
		if written, err := ExportRun(path, o); err == nil || len(written) != 0 {
			t.Errorf("%+v: written = %v, err = %v; want a refusal", o, written, err)
		}
	}
	wantOnlyChanged(t, before, dirFiles(t, filepath.Dir(path)))
}
