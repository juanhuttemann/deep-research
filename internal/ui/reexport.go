package ui

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/compute"
)

// ExportOptions are what ExportRun writes. With neither file named it is the
// run's own exports.
type ExportOptions struct {
	MD, PDF string
	// CSV is the table of a table-format run.
	CSV string
	// Warn is told what an export lost: an image, a chart, characters.
	Warn func(string)
}

// runDoc is one report of a saved run ready to export: the run's own, or a
// saved edit's.
type runDoc struct {
	md, sub string
	render  func(*Meta) string
	m       *Meta // with the images the report shows, their bytes loaded
	lost    int   // images the report shows whose saved file is missing or changed
	charts  map[string]compute.Chart
}

// ExportRun makes the exports of the run whose .json is at path again, from
// what was saved with it: no model, no network. It returns the files
// written, those before a failure included. The .json is never written.
func ExportRun(path string, o ExportOptions) (written []string, err error) {
	m, err := LoadMeta(path)
	if err != nil {
		return nil, err
	}
	if o.Warn == nil {
		o.Warn = func(string) {}
	}
	if o.MD == "" && o.PDF == "" && o.CSV == "" {
		return exportInPlace(path, m, o.Warn)
	}
	if err := checkExportFiles(path, o); err != nil {
		return nil, err
	}
	// Made before any file is written: a run with no table writes none.
	if o.CSV != "" {
		table, err := tableCSV(m)
		if err != nil {
			return nil, err
		}
		if err := writeNamed(o.CSV, table); err != nil {
			return nil, err
		}
		written = append(written, o.CSV)
		if o.MD == "" && o.PDF == "" {
			return written, nil
		}
	}
	e, err := LoadEdits(path, m)
	if err != nil {
		return written, err
	}
	docs, err := exportTo(path, activeDoc(path, m, e), o)
	return append(written, docs...), err
}

// activeDoc is the report in effect: the saved edit's, or the run's own.
func activeDoc(path string, m *Meta, e *Edits) runDoc {
	if r := e.Active(); r != nil {
		return revisionDoc(runFiles{path: path}, m, *r)
	}
	return originalDoc(path, m)
}

func originalDoc(path string, m *Meta) runDoc {
	return docOf(runFiles{path: path}, m, m.Report, MetaMarkdown)
}

func revisionDoc(f runFiles, m *Meta, r Revision) runDoc {
	return docOf(f, m, r.Report, func(m *Meta) string { return RevisedMarkdown(m, r) })
}

// docOf is report, one of the run m's, which render makes a document.
func docOf(f runFiles, m *Meta, report string, render func(*Meta) string) runDoc {
	shown := *m
	shown.Images = ActiveReportImages(report, LoadReportImages(f.root, f.path, m.Images))
	d := runDoc{md: render(&shown), render: render, m: &shown, charts: drawnCharts(m.Analysis)}
	_, d.sub = ReportTitle(m.Title, m.Question)
	if want := ActiveReportImages(report, m.Images); want != nil {
		d.lost = len(want.Approved) - len(shown.Images.Approved)
	}
	return d
}

// withImages is d's Markdown linking the images as sel names them.
func (d runDoc) withImages(sel *agent.ImageSelection) string {
	m := *d.m
	m.Images = sel
	return d.render(&m)
}

func (d runDoc) pdf() []byte {
	return buildReportPDF(d.md, d.sub, d.charts, imageRasters(d.m.Images))
}

// exportInPlace writes the run's own .md and .pdf again, and those of the
// saved edit in effect. It holds the edits lock: an undo meanwhile deletes
// the edit's exports, and they were put back after it.
func exportInPlace(path string, m *Meta, warn func(string)) (written []string, err error) {
	f := runFiles{path: path}
	err = withEditsLock(f, m, func(e *Edits) (bool, error) {
		if err := sameRun(f, m); err != nil {
			return false, err
		}
		docs := []runDoc{originalDoc(path, m)}
		suffixes := []string{""}
		r := e.Active()
		if r != nil {
			docs = append(docs, revisionDoc(f, m, *r))
			suffixes = append(suffixes, fmt.Sprintf(".r%d", r.N))
		}
		// Before anything is written: the PDF there may hold the only copy
		// left of an image.
		for _, d := range docs {
			if d.lost > 0 {
				return false, fmt.Errorf("%s missing or changed on disk, and the run's .pdf may hold the only copy: nothing was written. --pdf FILE and --md FILE write the report without them", imagesAre(d.lost))
			}
		}
		stem := strings.TrimSuffix(path, ".json")
		for i, d := range docs {
			for _, out := range []struct {
				ext  string
				data []byte
			}{{".md", []byte(d.md)}, {".pdf", d.pdf()}} {
				if err := f.write(suffixes[i]+out.ext, out.data); err != nil {
					return false, err
				}
				written = append(written, stem+suffixes[i]+out.ext)
			}
		}
		warnFonts(warn, docs...)
		return r != nil && nameExports(r, filepath.Base(stem)+suffixes[1]), nil
	})
	return written, err
}

// nameExports has the edit r name its exports at stem, and reports whether it
// did not: a save that could not write one left it unnamed, and an undo
// deletes only the ones named.
func nameExports(r *Revision, stem string) bool {
	if r.MD == stem+".md" && r.PDF == stem+".pdf" {
		return false
	}
	r.MD, r.PDF = stem+".md", stem+".pdf"
	return true
}

// imagesAre is n of the report's images as a sentence's subject.
func imagesAre(n int) string {
	if n == 1 {
		return "1 of the report's images is"
	}
	return fmt.Sprintf("%d of the report's images are", n)
}

// checkExportFiles refuses a file named that would be written over the run's
// .json, or both exports in one file.
func checkExportFiles(path string, o ExportOptions) error {
	for _, out := range []string{o.MD, o.PDF, o.CSV} {
		if out != "" && sameFile(out, path) {
			return fmt.Errorf("%s is the run itself, which an export never changes; name another file", out)
		}
	}
	named := []struct{ flag, file string }{{"--md", o.MD}, {"--pdf", o.PDF}, {"--csv", o.CSV}}
	for i, a := range named {
		for _, b := range named[i+1:] {
			if a.file != "" && b.file != "" && sameFile(a.file, b.file) {
				return fmt.Errorf("%s and %s name the same file", a.flag, b.flag)
			}
		}
	}
	return nil
}

// sameFile reports whether a and b name one file, there already or not.
func sameFile(a, b string) bool {
	if x, err := filepath.Abs(a); err == nil {
		if y, err := filepath.Abs(b); err == nil && x == y {
			return true
		}
	}
	x, xerr := os.Stat(a)
	y, yerr := os.Stat(b)
	return xerr == nil && yerr == nil && os.SameFile(x, y)
}

// exportTo writes d to the files o names, and beside a Markdown one the
// charts and images it links.
func exportTo(path string, d runDoc, o ExportOptions) (written []string, err error) {
	if d.lost > 0 {
		o.Warn(fmt.Sprintf("%s missing or changed on disk, and left out", imagesAre(d.lost)))
	}
	if o.MD != "" {
		if written, err = exportMarkdown(path, d, o); err != nil {
			return written, err
		}
	}
	if o.PDF != "" {
		if err := writeNamed(o.PDF, d.pdf()); err != nil {
			return written, err
		}
		written = append(written, o.PDF)
		warnFonts(o.Warn, d)
	}
	return written, nil
}

// writeNamed writes a file the reader named, as -o does: in place, so a link
// or a device is written to and not replaced.
func writeNamed(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func exportMarkdown(path string, d runDoc, o ExportOptions) (written []string, err error) {
	dir := filepath.Dir(o.MD)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	md := d.md
	var beside []string
	if from := d.m.Images; from != nil && len(from.Approved) > 0 {
		to := ImagesForOutput(o.MD, from)
		if n := len(from.Approved) - len(to.Approved); n > 0 {
			o.Warn(fmt.Sprintf("%d of the report's images could not be copied beside %s, and the Markdown leaves them out", n, o.MD))
		}
		md = d.withImages(to)
		for _, im := range to.Approved {
			beside = append(beside, filepath.Join(dir, filepath.FromSlash(im.File)))
		}
	}
	if err := writeNamed(o.MD, []byte(md)); err != nil {
		return nil, err
	}
	charts, err := copyCharts(filepath.Dir(path), dir, d, o.Warn)
	return append(append([]string{o.MD}, beside...), charts...), err
}

// copyCharts puts the charts d links in dir. The saved file comes first: its
// name digests its drawing, and a run saved by a version that drew charts
// another way cannot have it drawn again.
func copyCharts(from, dir string, d runDoc, warn func(string)) (written []string, err error) {
	for name, c := range d.charts {
		if !chartFile.MatchString(name) || !strings.Contains(d.md, "("+name+")") {
			continue
		}
		svg, err := os.ReadFile(filepath.Join(from, name))
		if err != nil || chartFileName(svg) != name {
			svg = compute.SVG(c)
		}
		if chartFileName(svg) != name {
			warn(fmt.Sprintf("the chart %s is missing or changed on disk, and was not copied", name))
			continue
		}
		path := filepath.Join(dir, name)
		if have, err := os.ReadFile(path); err != nil || !bytes.Equal(have, svg) {
			if err := writeAtomic(path, svg); err != nil {
				return written, err
			}
		}
		written = append(written, path)
	}
	slices.Sort(written)
	return written, nil
}

// warnFonts says when the PDFs of docs have characters they could not set,
// and which pdf_font files could not be used.
func warnFonts(warn func(string), docs ...runDoc) {
	if slices.ContainsFunc(docs, func(d runDoc) bool { return pdfDropsText(d.md, d.charts) }) {
		warn(pdfDroppedText)
	}
	for _, e := range PDFFontErrors() {
		warn(e)
	}
}
