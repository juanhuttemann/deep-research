package tools

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

// articleText is a PMC article's title, abstract and body as text, laid out
// as the readers lay out a page: headings marked, blocks a blank line apart,
// tables as Markdown rows. The references are left out: they are other
// papers' titles, which match a query and answer nothing.
func articleText(d *xml.Decoder) (title, abstract, body string, err error) {
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return title, abstract, body, nil
		}
		if err != nil {
			return "", "", "", err
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "article-title":
			var s string
			if s, err = elementText(d); title == "" {
				title = spaced(s)
			}
		case "abstract":
			var s string
			// A graphical or a lay abstract follows the paper's own.
			if s, err = articleBlocks(d); abstract == "" {
				abstract = "## Abstract\n\n" + s
			}
		case "body":
			body, err = articleBlocks(d)
		case "back", "sub-article", "response":
			err = d.Skip()
		}
		if err != nil {
			return "", "", "", err
		}
	}
}

// articleBlocks is the text of the element d is in.
func articleBlocks(d *xml.Decoder) (string, error) {
	w := &articleWriter{}
	for depth := 1; depth > 0; {
		tok, err := d.Token()
		if err != nil {
			return "", err
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			if skippedInArticle[tok.Name.Local] {
				if err := d.Skip(); err != nil {
					return "", err
				}
				continue
			}
			depth++
			w.start(tok.Name.Local)
		case xml.EndElement:
			depth--
			w.end(tok.Name.Local)
		case xml.CharData:
			w.text.Write(tok)
		}
	}
	w.flush("")
	return strings.TrimSpace(w.out.String()), nil
}

// skippedInArticle hold a formula's source beside its reading, or nothing of
// the text.
var skippedInArticle = map[string]bool{"tex-math": true, "object-id": true, "ref-list": true, "permissions": true, "alt-text": true}

type articleWriter struct {
	out, text strings.Builder
	cells     []string
	rows      int
}

func (w *articleWriter) start(name string) {
	switch name {
	case "p", "table", "sec", "list-item", "disp-formula", "caption":
		// A paragraph holds a list or a formula: what came before it is a
		// block of its own. Inside a table a paragraph is part of its cell.
		if w.cells == nil {
			w.flush("")
		}
	case "tr":
		w.cells = []string{}
		w.text.Reset()
	}
}

func (w *articleWriter) end(name string) {
	switch name {
	case "td", "th":
		w.cells = append(w.cells, strings.ReplaceAll(spaced(w.text.String()), "|", "/"))
		w.text.Reset()
	case "tr":
		w.row()
	case "table":
		w.rows = 0
		w.out.WriteString("\n")
	case "title":
		w.flush("## ")
	case "label": // a section's number, before its title
		w.text.WriteString(" ")
	case "p", "list-item", "disp-formula", "caption":
		if w.cells == nil {
			w.flush("")
		}
	}
}

func (w *articleWriter) row() {
	if len(w.cells) > 0 {
		w.out.WriteString("| " + strings.Join(w.cells, " | ") + " |\n")
		if w.rows == 0 {
			w.out.WriteString("|" + strings.Repeat(" --- |", len(w.cells)) + "\n")
		}
		w.rows++
	}
	w.cells = nil
}

// flush writes the text gathered as a block opened by mark.
func (w *articleWriter) flush(mark string) {
	if s := spaced(w.text.String()); s != "" {
		w.out.WriteString(mark + s + "\n\n")
	}
	w.text.Reset()
}
