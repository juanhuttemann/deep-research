package ui

import (
	"unicode"
)

// mainScript is the writing system most of s's words are in, "" when it has
// no letters. Japanese writes one sentence in kanji and both kana, so those
// count as one script; otherwise a script is Unicode's. A run of letters is a
// word, but a CJK character counts as one: it is about a word's worth, and
// counting letters let "widgetdb" outweigh the four Chinese words after it.
func mainScript(s string) string {
	count := map[string]int{}
	prev := ""
	for _, r := range s {
		name := letterScript(r)
		if name != "" && (name != prev || name == "CJK") {
			count[name]++
		}
		prev = name
	}
	best := ""
	for name, n := range count {
		if n > count[best] || n == count[best] && name < best {
			best = name
		}
	}
	return best
}

func letterScript(r rune) string {
	if !unicode.IsLetter(r) {
		return ""
	}
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Bopomofo) {
		return "CJK"
	}
	for name, table := range unicode.Scripts {
		if name != "Common" && name != "Inherited" && unicode.Is(table, r) {
			return name
		}
	}
	return ""
}

// otherScript reports whether s is written mostly in a script other than
// want. An empty want (a question of digits and symbols) judges nothing.
func otherScript(s, want string) bool {
	got := mainScript(s)
	return want != "" && got != "" && got != want
}
