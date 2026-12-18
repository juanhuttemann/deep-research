package tools

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strings"
)

// The data a framework renders a page from holds its text among ids, class
// names, dates, the interface's labels and the site's furniture. Each of its
// strings is read with the keys that lead to it, so that the furniture can be
// left out and a title told from text, whatever the framework's format.

// dataProseWords is the fewest words a string in a framework's data must have
// to be read as the page's: a sentence has this many, a label or an id not.
const dataProseWords = 8

// chromeKeys start the keys under which a framework's data holds the site's
// furniture: menus, the footer, the cookie banner, the interface's strings.
var chromeKeys = []string{"nav", "menu", "footer", "header", "cookie", "consent", "translation", "locale"}

// chromeInfixes are furniture wherever they fall in a key. next-i18next
// keeps the interface's translations under _nextI18Next.initialI18nStore,
// and "i18n" names nothing else; a word like "nav" inside a key is "canvas".
var chromeInfixes = []string{"i18n"}

// addProse adds a string of a framework's data found under path, the keys
// down to it ("" for an array's element): nothing under the site's
// furniture or short of a sentence, and a title as a heading, which is no
// text of the page's on its own.
func (r *dataReading) addProse(path []string, s string) {
	if !outsideChrome(path) || wordCount(dataString(s)) < dataProseWords {
		return
	}
	r.add(s, headingKey(path))
}

func outsideChrome(path []string) bool {
	for _, key := range path {
		lower := strings.ToLower(key)
		if slices.ContainsFunc(chromeKeys, func(c string) bool { return strings.HasPrefix(lower, c) }) ||
			slices.ContainsFunc(chromeInfixes, func(c string) bool { return strings.Contains(lower, c) }) {
			return false
		}
	}
	return true
}

// headingKey reports a path whose last key names its value: a title, a
// headline, a name or a label.
func headingKey(path []string) bool {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == "" {
			continue
		}
		key := strings.ToLower(path[i])
		return strings.Contains(key, "title") || strings.Contains(key, "headline") || strings.Contains(key, "heading") || key == "name" || key == "label"
	}
	return false
}

// readNextData reads Next.js's __NEXT_DATA__: the page's data is under
// "props", beside the route, query and build details.
func readNextData(src string, r *dataReading) {
	dec := json.NewDecoder(strings.NewReader(src))
	var stack []jsonFrame
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
			stack = valueDone(stack[:len(stack)-1])
			continue
		}
		if n := len(stack); n > 0 && stack[n-1].wantKey {
			stack[n-1].key, stack[n-1].wantKey = tok.(string), false
			continue
		}
		switch t := tok.(type) {
		case json.Delim:
			stack = append(stack, jsonFrame{object: t == '{', wantKey: t == '{'})
			continue
		case string:
			if path := jsonPath(stack); len(path) > 0 && path[0] == "props" {
				r.addProse(path, t)
			}
		}
		stack = valueDone(stack)
	}
}

// jsonFrame is one object or array a walk is inside: an object's tokens
// alternate between a key and its value.
type jsonFrame struct {
	object, wantKey bool
	key             string
}

// valueDone has the innermost object, if that is what holds the value just
// read, wait for its next key.
func valueDone(stack []jsonFrame) []jsonFrame {
	if n := len(stack); n > 0 && stack[n-1].object {
		stack[n-1].wantKey = true
	}
	return stack
}

// jsonPath is the keys down to the value being read, "" for an array's.
func jsonPath(stack []jsonFrame) []string {
	path := make([]string, len(stack))
	for i, f := range stack {
		path[i] = f.key
	}
	return path
}

// readNuxtData reads Nuxt 3's __NUXT_DATA__, written by devalue: a flat
// array of values whose first is the root, where an object maps each key to
// the index of its value and an array lists indexes. Read in array order,
// a string has lost its key; walked from the root, it keeps it.
func readNuxtData(src string, r *dataReading) {
	var values []any
	if json.Unmarshal([]byte(src), &values) != nil || len(values) == 0 {
		return
	}
	d := &devalue{values: values, entered: map[int]bool{}, r: r}
	d.ref(float64(0), nil)
}

type devalue struct {
	values []any
	// entered holds the containers walked, since devalue shares and can
	// cycle them.
	entered map[int]bool
	r       *dataReading
}

// devalueWrappers are devalue's types that hold one value, which is read
// under the wrapper's own key.
var devalueWrappers = map[string]bool{"Reactive": true, "ShallowReactive": true, "Ref": true, "ShallowRef": true}

// ref reads the value at index v; a negative index is undefined, NaN or
// another constant.
func (d *devalue) ref(v any, path []string) {
	f, ok := v.(float64)
	if !ok || f < 0 || f != math.Trunc(f) || int(f) >= len(d.values) {
		return
	}
	switch value := d.values[int(f)].(type) {
	case string:
		d.r.addProse(path, value)
	case map[string]any, []any:
		if !d.entered[int(f)] {
			d.entered[int(f)] = true
			d.container(value, path)
		}
	}
}

func (d *devalue) container(v any, path []string) {
	if obj, ok := v.(map[string]any); ok {
		// In the order devalue wrote them, which is the page's.
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b string) int {
			fa, _ := obj[a].(float64)
			fb, _ := obj[b].(float64)
			return cmp.Or(cmp.Compare(fa, fb), strings.Compare(a, b))
		})
		for _, k := range keys {
			d.ref(obj[k], append(slices.Clip(path), k))
		}
		return
	}
	arr := v.([]any)
	tag, tagged := "", false
	if len(arr) > 0 {
		tag, tagged = arr[0].(string)
	}
	switch {
	case !tagged:
		d.each(arr, path)
	case devalueWrappers[tag] && len(arr) > 1:
		d.ref(arr[1], path)
	case tag == "Set" || tag == "Map":
		d.each(arr[1:], path)
	case tag == "null":
		// An object with no prototype: its keys and value indexes in turn.
		for i := 1; i+1 < len(arr); i += 2 {
			if key, ok := arr[i].(string); ok {
				d.ref(arr[i+1], append(slices.Clip(path), key))
			}
		}
	}
	// Dates, regular expressions, errors and the like hold no page text.
}

func (d *devalue) each(refs []any, path []string) {
	for _, e := range refs {
		d.ref(e, append(slices.Clip(path), ""))
	}
}
