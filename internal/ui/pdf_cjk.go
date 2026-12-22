package ui

import (
	"strings"
	"unicode"
)

// cjkRegion is the region a CJK face draws for (Japanese, Korean,
// Simplified or Traditional Chinese, Hong Kong), or a report's text reads
// as. The regions share most Han characters but draw many of them
// differently, so a Chinese report drawn in a collection's first face, the
// Japanese one in Noto Sans CJK, shows Japanese forms.
type cjkRegion string

const (
	regionNone cjkRegion = ""
	regionJP   cjkRegion = "JP"
	regionKR   cjkRegion = "KR"
	regionSC   cjkRegion = "SC"
	regionTC   cjkRegion = "TC"
	regionHK   cjkRegion = "HK"
)

// simplifiedOnly and traditionalOnly are common characters written only in
// one of the two Chinese scripts, each pair the same word. They tell the
// two apart; characters both write the same (中, 文) say nothing. Pairs
// whose simplified form is also a traditional character (后, 并, 万) are
// left out.
var simplifiedOnly, traditionalOnly = func() (map[rune]bool, map[rune]bool) {
	const simp = "这们个为说国会时来对发学经过还见进动长开关问现实点东车书门电话语体头业产从两种应样让员机该报场无与务区华网号数认设计"
	const trad = "這們個為說國會時來對發學經過還見進動長開關問現實點東車書門電話語體頭業產從兩種應樣讓員機該報場無與務區華網號數認設計"
	s, t := map[rune]bool{}, map[rune]bool{}
	for _, r := range simp {
		s[r] = true
	}
	for _, r := range trad {
		t[r] = true
	}
	return s, t
}()

// cjkCounts tallies what a text's CJK characters say about its region.
type cjkCounts struct{ kana, hangul, han, simplified, traditional int }

func (c *cjkCounts) add(r rune) {
	switch {
	case unicode.In(r, unicode.Hiragana, unicode.Katakana):
		c.kana++
	case unicode.Is(unicode.Hangul, r):
		c.hangul++
	case unicode.Is(unicode.Bopomofo, r):
		c.han++
		c.traditional++ // Bopomofo is Taiwan's
	case unicode.Is(unicode.Han, r):
		c.han++
		switch {
		case simplifiedOnly[r] && !traditionalOnly[r]:
			c.simplified++
		case traditionalOnly[r] && !simplifiedOnly[r]:
			c.traditional++
		}
	}
}

// textRegion is the region s reads as: kana is Japanese and Hangul Korean
// (whichever there is more of), Han characters alone Chinese, Traditional
// when more of its characters are only written so, Simplified otherwise.
// Hong Kong text cannot be told from Taiwan's and reads as Traditional.
// Text with no CJK has none.
func textRegion(s string) cjkRegion {
	var c cjkCounts
	for _, r := range s {
		c.add(r)
	}
	switch {
	case c.kana+c.hangul > 0 && c.hangul > c.kana:
		return regionKR
	case c.kana+c.hangul > 0:
		return regionJP
	case c.han == 0:
		return regionNone
	case c.traditional > c.simplified:
		return regionTC
	}
	return regionSC
}

// knownCJKFaces are CJK families whose PostScript name carries no region
// suffix, by the start of the lower-cased name. Earlier entries win
// (Hiragino Sans GB before Hiragino; MingLiU_HKSCS before MingLiU).
var knownCJKFaces = []struct {
	prefix string
	region cjkRegion
}{
	{"hiraginosansgb", regionSC}, {"hiragino", regionJP}, {"hirakaku", regionJP},
	{"hiramin", regionJP}, {"hiramaru", regionJP},
	{"msgothic", regionJP}, {"ms-gothic", regionJP}, {"mspgothic", regionJP}, {"ms-pgothic", regionJP},
	{"msuigothic", regionJP}, {"ms-uigothic", regionJP}, {"msmincho", regionJP}, {"ms-mincho", regionJP}, {"mspmincho", regionJP},
	{"yugothic", regionJP}, {"yumincho", regionJP}, {"meiryo", regionJP},
	{"malgungothic", regionKR}, {"applesdgothicneo", regionKR}, {"batang", regionKR},
	{"gulim", regionKR}, {"dotum", regionKR},
	{"microsoftyahei", regionSC}, {"simsun", regionSC}, {"nsimsun", regionSC}, {"simhei", regionSC},
	{"microsoftjhenghei", regionTC}, {"mingliu_hkscs", regionHK}, {"ming-lt-hkscs", regionHK}, {"mingliu", regionTC}, {"pmingliu", regionTC},
}

// faceRegion is the region a face draws for, read from its PostScript
// name: the family's region suffix (NotoSansCJKsc, SourceHanSansKR,
// PingFangTC, NotoSansJP) or a known family. Other faces have none.
func faceRegion(ps string) cjkRegion {
	name := strings.ToLower(ps)
	for _, k := range knownCJKFaces {
		if strings.HasPrefix(name, k.prefix) {
			return k.region
		}
	}
	family, _, _ := strings.Cut(name, "-")
	for _, r := range []cjkRegion{regionJP, regionKR, regionSC, regionTC, regionHK} {
		if strings.HasSuffix(family, strings.ToLower(string(r))) {
			return r
		}
	}
	return regionNone
}

// isCJKRune reports whether r is drawn differently by a CJK font's regional
// faces, or should come from the same face as the text around it: Han,
// kana, Hangul, Bopomofo, and CJK punctuation, symbols and full-width forms.
func isCJKRune(r rune) bool {
	switch {
	case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo):
		return true
	case r >= 0x3000 && r <= 0x303f, r >= 0x3200 && r <= 0x33ff,
		r >= 0xfe30 && r <= 0xfe4f, r >= 0xff00 && r <= 0xffef:
		return true
	}
	return false
}
