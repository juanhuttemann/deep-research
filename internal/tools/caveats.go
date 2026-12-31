package tools

import (
	"slices"
	"strings"
	"unicode"
)

// A page's corrections, limitations and methods seldom hold a query's words,
// so ranking by those alone dropped them from a long page's excerpt, and the
// finding they qualify was read without them. A small share of the excerpt is
// kept for them, on the pages that have them.

// caveatShare is that share, in percent of the excerpt.
const caveatShare = 15

// minCaveatBytes is the least room a caveat is worth: under it a clipped
// passage says that there is a caveat and not what it is.
const minCaveatBytes = 60

// maxCaveatHeading is the longest heading taken for a section's name rather
// than an article's title ("How a correction of the tide tables was made ...").
const maxCaveatHeading = 80

// caveatHeadings are the words, folded, that make a heading a caveat's
// wherever they stand in it ("Strengths and limitations").
var caveatHeadings = []string{
	// English
	"limitation", "limitations", "caveat", "caveats", "correction", "corrections", "erratum", "errata", "corrigendum",
	"retraction", "methodology", "threats to validity", "editor's note",
	// Spanish
	"limitacion", "limitaciones", "correccion", "correcciones", "fe de erratas", "metodologia", "salvedades",
	// Portuguese
	"limitacao", "limitacoes", "correcao", "correcoes", "ressalvas",
	// French
	"limites de l'etude", "rectificatif", "rectification", "methodologie", "mises en garde",
	// German
	"einschrankungen", "limitationen", "korrektur", "korrekturen", "berichtigung", "methodik", "vorbehalte",
	// Italian
	"limitazioni", "limiti dello studio", "correzione", "correzioni", "rettifica",
}

// caveatHeadingsWhole are caveats' only as the whole heading: inside another
// they are as often about something else ("How to update the firmware").
var caveatHeadingsWhole = []string{
	"update", "updates", "method", "methods", "materials and methods", "scope",
	"actualizacion", "actualizaciones", "metodo", "metodos", "alcance",
	"atualizacao", "atualizacoes",
	"mise a jour", "mises a jour", "methode", "methodes", "limites",
	"aktualisierung", "methode", "methoden",
	"aggiornamento", "aggiornamenti", "metodi", "limiti",
}

// caveatLabels open a caveat when punctuation follows ("Correction: ...",
// "Update (May 3): ...").
var caveatLabels = []string{
	"correction", "corrections", "clarification", "caveat", "caveats", "limitation", "limitations", "update", "erratum",
	"correccion", "aclaracion", "actualizacion", "limitaciones",
	"correcao", "esclarecimento", "atualizacao", "limitacoes",
	"rectificatif", "precision", "mise a jour", "limites",
	"korrektur", "klarstellung", "aktualisierung", "einschrankungen", "berichtigung",
	"correzione", "rettifica", "precisazione", "aggiornamento", "limitazioni",
}

// caveatOpenings are the words a correction, a limitation, a bound on whom or
// what a finding covers, or a second-hand source opens with.
var caveatOpenings = []string{
	"editor's note", "an earlier version of", "a previous version of", "this article has been corrected",
	"this article has been updated", "this story has been corrected", "this story has been updated",
	"this article was originally published", "originally published by", "originally reported by", "first reported by",
	"our study has several limitations", "our study has limitations", "this study has several limitations", "this study has some limitations", "this study has limitations",
	"the study has limitations", "this study was limited", "these results may not", "these findings may not",
	"the results may not", "the findings may not", "these results apply only", "these findings apply only",
	"nota del editor", "nota de la redaccion", "una version anterior de", "este articulo ha sido corregido",
	"este articulo ha sido actualizado", "publicado originalmente", "este estudio tiene limitaciones", "este estudio presenta limitaciones", "estos resultados no",
	"nota do editor", "nota da redacao", "uma versao anterior", "este artigo foi corrigido", "este artigo foi atualizado",
	"este estudo tem limitacoes", "este estudo apresenta limitacoes", "estes resultados nao",
	"note de la redaction", "une version precedente", "une version anterieure", "cet article a ete corrige",
	"cet article a ete mis a jour", "publie initialement", "cette etude presente des limites", "cette etude presente plusieurs limites", "ces resultats ne",
	"anmerkung der redaktion", "in einer fruheren version", "eine fruhere version", "dieser artikel wurde korrigiert",
	"dieser artikel wurde aktualisiert", "zuerst erschienen", "diese studie hat einschrankungen", "diese studie hat mehrere einschrankungen", "diese ergebnisse gelten nur",
	"nota della redazione", "una versione precedente", "questo articolo e stato corretto",
	"questo articolo e stato aggiornato", "pubblicato originariamente", "questo studio ha dei limiti", "questo studio presenta alcuni limiti", "questi risultati non",
}

// caveatText is s as the lists above write it: folded, with plain apostrophes
// and without the Markdown around it.
func caveatText(s string) string {
	s = strings.ReplaceAll(fold(s), "’", "'")
	return strings.Join(strings.Fields(strings.TrimLeft(s, "#*_>[ \t\n")), " ")
}

func isCaveatHeading(block string) bool {
	line, _, _ := strings.Cut(strings.TrimSpace(block), "\n")
	if len(line) > maxCaveatHeading {
		return false
	}
	// Without a section's number ("5.2 Limitations") or closing marks.
	text := strings.TrimFunc(caveatText(line), func(r rune) bool { return !unicode.IsLetter(r) })
	return slices.Contains(caveatHeadingsWhole, text) ||
		slices.ContainsFunc(caveatHeadings, func(t string) bool { return holdsWords(text, t) })
}

// holdsWords reports whether text has t as whole words.
func holdsWords(text, t string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], t)
		if i < 0 {
			return false
		}
		i += from
		if !letterAt(text, i-1) && !letterAt(text, i+len(t)) {
			return true
		}
		from = i + len(t)
	}
}

// letterAt reports whether text's byte i is part of a word. A byte of a longer
// character is: the lists are plain ASCII.
func letterAt(text string, i int) bool {
	return i >= 0 && i < len(text) && (text[i] >= 0x80 || isWordRune(rune(text[i])))
}

func isCaveatLead(block string) bool {
	// Longer than any opening, and all that is folded of a long block.
	text := caveatText(truncateUTF8Bare(strings.TrimSpace(block), 160))
	for _, o := range caveatOpenings {
		if strings.HasPrefix(text, o) && !letterAt(text, len(o)) {
			return true
		}
	}
	for _, l := range caveatLabels {
		if rest, ok := strings.CutPrefix(text, l); ok {
			if rest = strings.TrimLeft(rest, " *_"); rest != "" && strings.ContainsRune(":,(–—", []rune(rest)[0]) {
				return true
			}
		}
	}
	return false
}

// caveat is a page's caveat passage and the heading it stands under, -1 for
// one that opens as a caveat itself or goes on from the last.
type caveat struct{ body, heading int }

// caveatsOf are the caveats among blocks, in page order: each passage that
// opens as one, and the first passage under each caveat's heading. A section's
// opening sentence is a block of its own (splitLeads) and may only announce the
// limitations the next one states, so what follows it is a caveat too.
func caveatsOf(blocks []string, kinds []int) []caveat {
	var out []caveat
	for i := range blocks {
		c, ok := caveatAt(blocks, kinds, i)
		if !ok || slices.ContainsFunc(out, func(o caveat) bool { return o.body == c.body }) {
			continue
		}
		out = append(out, c)
		if next := c.body + 1; opensSection(blocks, kinds, c.body) && isText(kinds, next) {
			out = append(out, caveat{next, -1})
		}
	}
	return out
}

// caveatAt is the caveat that block i opens or, as a heading, announces.
func caveatAt(blocks []string, kinds []int, i int) (caveat, bool) {
	b := strings.TrimSpace(blocks[i])
	if b == "" {
		return caveat{}, false
	}
	if isText(kinds, i) {
		return caveat{i, -1}, isCaveatLead(b)
	}
	if !isCaveatHeading(b) {
		return caveat{}, false
	}
	if lines := strings.Split(b, "\n"); len(lines) > 1 && !setextRule.MatchString(strings.TrimSpace(lines[1])) {
		return caveat{i, -1}, true // its text runs on from the heading's line
	}
	return caveat{i + 1, i}, isText(kinds, i+1)
}

// opensSection reports whether block i is a section's short opening sentence.
func opensSection(blocks []string, kinds []int, i int) bool {
	return i > 0 && kinds[i-1] != notHeading && len(blocks[i]) <= maxLeadBytes
}

// isText reports whether there is a block i and it is no heading.
func isText(kinds []int, i int) bool {
	return i < len(kinds) && kinds[i] == notHeading
}

// pickWithCaveats is pickBlocks with caveatShare of limit kept for the page's
// caveats, when it has any the ranking leaves out. The best match is picked
// first and gives up no room: where it needs the whole excerpt, no caveat is
// shown. A caveat longer than its room is clipped in visible.
func pickWithCaveats(blocks []string, kinds []int, scores []float64, limit int, visible []string) []bool {
	ranked := pickBlocks(blocks, kinds, scores, limit, visible)
	caveats := caveatsOf(blocks, kinds)
	if ranked == nil || len(caveats) == 0 {
		return ranked
	}
	reserve := limit * caveatShare / 100
	missing := false
	for _, c := range caveats {
		if ranked[c.body] {
			reserve -= len(visible[c.body])
		} else {
			missing = true
		}
	}
	if !missing || reserve < minCaveatBytes {
		return ranked
	}
	keep := pickBlocks(blocks, kinds, scores, limit-reserve, visible)
	room := min(reserve, limit-shownBytes(visible, keep))
	added := false
	for _, c := range caveats {
		if keep[c.body] {
			continue
		}
		need := len(elision)
		if c.heading >= 0 && !keep[c.heading] {
			need += len(visible[c.heading]) + len(elision)
		}
		text := clipCaveat(visible[c.body], room-need)
		if text == "" {
			continue
		}
		visible[c.body], keep[c.body], added = text, true, true
		if c.heading >= 0 {
			keep[c.heading] = true
		}
		room -= need + len(text)
	}
	if !added {
		return ranked
	}
	return keep
}

// shownBytes is what the kept blocks take in the excerpt, as pickBlocks
// charges them.
func shownBytes(visible []string, keep []bool) int {
	n := 0
	for i, k := range keep {
		if k {
			n += len(visible[i]) + len(elision)
		}
	}
	return n
}

// caveatCut marks a caveat cut short.
const caveatCut = " […]"

// clipCaveat is as much of text as room holds: all of it, its first whole
// sentences, or its first words. "" is too little to say anything.
func clipCaveat(text string, room int) string {
	if len(text) <= room {
		return text
	}
	room -= len(caveatCut)
	if room < minCaveatBytes {
		return ""
	}
	head := truncateUTF8Bare(text, room)
	end := 0
	// Within the whole text, so that a sentence ending where head does counts.
	for _, m := range sentenceEnd.FindAllStringIndex(text, -1) {
		if stop := len(strings.TrimRightFunc(text[:m[1]], unicode.IsSpace)); stop <= len(head) {
			end = stop
		}
	}
	if end < minCaveatBytes {
		if end = strings.LastIndexAny(head, " \n"); end < minCaveatBytes {
			end = len(head) // no spaces to part the words at
		}
	}
	return strings.TrimSpace(text[:end]) + caveatCut
}
