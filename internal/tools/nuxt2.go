package tools

import (
	"encoding/json"
	"strings"
)

// Nuxt 2 writes its state as a script, not JSON: window.__NUXT__ is assigned
// an object literal, or more often a function call that returns one, with
// the values it repeats passed in as arguments:
//
//	window.__NUXT__=(function(a,b){return {data:[{body:a}],state:{c:b}}}("…","…"));
//
// It is never run. It is read as tokens, enough to follow the literal's keys
// down to each string and to put each argument where its parameter is used;
// anything else (numbers, calls, dates) is passed over.

// jsToken is one token of a script: a decoded string ('s'), a name ('i'), one
// of the punctuation marks below ('p'), or anything else ('n').
type jsToken struct {
	kind byte
	text string
}

const jsPunct = "{}[]():,="

func jsTokens(src string) []jsToken {
	var toks []jsToken
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '"' || c == '\'':
			end := jsStringEnd(src, i)
			tok := jsToken{kind: 'n'}
			var s string
			if c == '"' && json.Unmarshal([]byte(src[i:end]), &s) == nil {
				tok = jsToken{kind: 's', text: s}
			}
			toks, i = append(toks, tok), end
		case isJSNameByte(c):
			end := i
			for end < len(src) && isJSNameByte(src[end]) {
				end++
			}
			toks, i = append(toks, jsToken{kind: 'i', text: src[i:end]}), end
		case strings.IndexByte(jsPunct, c) >= 0:
			toks, i = append(toks, jsToken{kind: 'p', text: string(c)}), i+1
		default:
			toks, i = append(toks, jsToken{kind: 'n'}), i+1
		}
	}
	return toks
}

// jsStringEnd is the index just past the string literal opening at i, or the
// script's end when it is not closed.
func jsStringEnd(src string, i int) int {
	quote := src[i]
	for j := i + 1; j < len(src); j++ {
		switch src[j] {
		case '\\':
			j++
		case quote:
			return j + 1
		}
	}
	return len(src)
}

// isJSNameByte reports a byte of a name, or of a number, which the walk
// passes over like a name it does not know.
func isJSNameByte(c byte) bool {
	return c == '_' || c == '$' || c == '.' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func isPunct(t jsToken, marks string) bool {
	return t.kind == 'p' && strings.Contains(marks, t.text)
}

// readNuxt2State reads the state a Nuxt 2 page assigns to window.__NUXT__.
func readNuxt2State(src string, r *dataReading) {
	toks := jsTokens(src)
	for i, t := range toks {
		if isPunct(t, "=") {
			body, args := nuxt2Body(toks[i+1:])
			walkJSLiteral(body, args, r)
			return
		}
	}
}

// nuxt2Body is the object literal assigned and, when a function returns it,
// the strings its parameters stand for.
func nuxt2Body(toks []jsToken) ([]jsToken, map[string]string) {
	fn := 0
	for fn < len(toks) && isPunct(toks[fn], "(") {
		fn++
	}
	if fn >= len(toks) || toks[fn].text != "function" {
		return toks, nil
	}
	open := fn + 1
	if open < len(toks) && toks[open].kind == 'i' {
		open++ // a named function
	}
	closeParams := jsClose(toks, open)
	if closeParams < 0 || closeParams+1 >= len(toks) {
		return nil, nil
	}
	end := jsClose(toks, closeParams+1)
	if end < 0 {
		return nil, nil
	}
	body := toks[closeParams+2 : end]
	for i, t := range body {
		if t.kind == 'i' && t.text == "return" {
			body = body[i+1:]
			break
		}
	}
	return body, nuxt2Args(toks[open+1:closeParams], toks[end+1:])
}

// nuxt2Args maps each parameter to the string passed for it, from the call
// that follows the function, written "}(…)" or "})(…)".
func nuxt2Args(params, rest []jsToken) map[string]string {
	for len(rest) > 0 && isPunct(rest[0], ")") {
		rest = rest[1:]
	}
	if len(rest) == 0 || !isPunct(rest[0], "(") {
		return nil
	}
	callEnd := jsClose(rest, 0)
	if callEnd < 0 {
		return nil
	}
	args := map[string]string{}
	names := 0
	values := splitJSArgs(rest[1:callEnd])
	for _, p := range params {
		if p.kind != 'i' {
			continue
		}
		if names < len(values) && len(values[names]) == 1 && values[names][0].kind == 's' {
			args[p.text] = values[names][0].text
		}
		names++
	}
	return args
}

// splitJSArgs splits a call's arguments at the commas between them.
func splitJSArgs(toks []jsToken) [][]jsToken {
	var args [][]jsToken
	var arg []jsToken
	depth := 0
	for _, t := range toks {
		switch {
		case depth == 0 && isPunct(t, ","):
			args, arg = append(args, arg), nil
			continue
		case isPunct(t, "([{"):
			depth++
		case isPunct(t, ")]}"):
			depth--
		}
		arg = append(arg, t)
	}
	return append(args, arg)
}

// jsClose is the index of the mark that closes the one opening at i, or -1.
func jsClose(toks []jsToken, i int) int {
	depth := 0
	for j := i; j < len(toks); j++ {
		switch {
		case isPunct(toks[j], "([{"):
			depth++
		case isPunct(toks[j], ")]}"):
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}

// walkJSLiteral reads the strings of an object literal with the keys down to
// each, a parameter's name standing for the string passed for it. A call's
// parentheses are read as an array, so new Map([["k","v"]]) is walked too.
func walkJSLiteral(toks []jsToken, args map[string]string, r *dataReading) {
	var stack []jsonFrame
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch {
		case isPunct(t, "{[("):
			stack = append(stack, jsonFrame{object: t.text == "{", wantKey: t.text == "{"})
		case isPunct(t, "}])"):
			if len(stack) == 0 {
				return
			}
			stack = valueDone(stack[:len(stack)-1])
		case len(stack) > 0 && stack[len(stack)-1].wantKey:
			// A key is a name or a string followed by a colon; whatever
			// else comes between members (commas, a call's name) is not.
			if (t.kind == 'i' || t.kind == 's') && i+1 < len(toks) && isPunct(toks[i+1], ":") {
				stack[len(stack)-1].key, stack[len(stack)-1].wantKey = t.text, false
				i++
			}
		case t.kind == 's' || t.kind == 'i':
			if s, ok := jsValue(t, args); ok && len(stack) > 0 {
				r.addProse(jsonPath(stack), s)
			}
			stack = valueDone(stack)
		}
	}
}

func jsValue(t jsToken, args map[string]string) (string, bool) {
	if t.kind == 's' {
		return t.text, true
	}
	s, ok := args[t.text]
	return s, ok
}
