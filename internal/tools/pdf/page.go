// Copyright 2014 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.
//
// Forked and hardened from github.com/dslipak/pdf (derived from rsc.io/pdf).

package pdf

import (
	"context"
	"errors"
	"strings"
)

// Page represents a single page dictionary in a PDF document.
type Page struct {
	V Value
}

// Text represents a single decoded glyph positioned on a page.
type Text struct {
	Font     string
	FontSize float64
	X        float64
	Y        float64
	W        float64
	S        string
}

// CollectPages walks /Root -> /Pages -> /Kids with explicit depth, node, and
// ctx bounds, returning at most maxPages leaf Page objects.
func (r *Reader) CollectPages(maxPages int) (pages []Page, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			pages = nil
			err = recoverErr(rec)
		}
	}()
	root := r.Trailer().Key("Root").Key("Pages")
	if root.IsNull() {
		return nil, nil
	}
	visited := 0
	var walk func(node Value, depth int) error
	walk = func(node Value, depth int) error {
		checkCtx(r.ctx)
		if len(pages) >= maxPages {
			return nil
		}
		if depth > maxTreeDepth {
			return errors.New("malformed PDF: page tree exceeds safe depth")
		}
		visited++
		if visited > maxTreeNodes {
			return errors.New("malformed PDF: page tree exceeds safe node limit")
		}
		switch node.Key("Type").Name() {
		case "Page":
			pages = append(pages, Page{V: node})
		case "Pages":
			kids := node.Key("Kids")
			for i := 0; i < kids.Len() && len(pages) < maxPages; i++ {
				if err := walk(kids.Index(i), depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(root, 0); err != nil {
		return nil, err
	}
	return pages, nil
}

func (p Page) findInherited(key string) Value {
	v := p.V
	for steps := 0; !v.IsNull(); steps++ {
		if steps >= maxTreeDepth {
			abortf("malformed PDF: cyclic or overly deep /Parent chain")
		}
		if r := v.Key(key); !r.IsNull() {
			return r
		}
		v = v.Key("Parent")
	}
	return Value{}
}

func (p Page) resources() Value {
	return p.findInherited("Resources")
}

func (p Page) font(name string) font {
	return font{v: p.resources().Key("Font").Key(name)}
}

type font struct {
	v   Value
	enc textEncoding
}

func (f font) baseFont() string { return f.v.Key("BaseFont").Name() }
func (f font) firstChar() int   { return int(f.v.Key("FirstChar").Int64()) }
func (f font) lastChar() int    { return int(f.v.Key("LastChar").Int64()) }

func (f font) width(code int) float64 {
	first := f.firstChar()
	last := f.lastChar()
	if code < first || last < code {
		return 0
	}
	return f.v.Key("Widths").Index(code - first).Float64()
}

func (f font) encoder(ctx context.Context) textEncoding {
	if f.enc == nil {
		f.enc = f.getEncoder(ctx)
	}
	return f.enc
}

func (f font) getEncoder(ctx context.Context) textEncoding {
	enc := f.v.Key("Encoding")
	switch enc.Kind() {
	case Name:
		switch enc.Name() {
		case "WinAnsiEncoding":
			return &byteEncoder{&winAnsiEncoding}
		case "MacRomanEncoding":
			return &byteEncoder{&macRomanEncoding}
		case "Identity-H":
			return f.charmapEncoding(ctx)
		default:
			return &nopEncoder{}
		}
	case Dict:
		return &dictEncoder{enc.Key("Differences")}
	case Null:
		return f.charmapEncoding(ctx)
	default:
		return &nopEncoder{}
	}
}

func (f *font) charmapEncoding(ctx context.Context) textEncoding {
	toUnicode := f.v.Key("ToUnicode")
	if toUnicode.Kind() == Stream {
		if m := readCmap(ctx, toUnicode); m != nil {
			return m
		}
		return &nopEncoder{}
	}
	return &byteEncoder{&pdfDocEncoding}
}

type textEncoding interface {
	Decode(raw string) string
}

type nopEncoder struct{}

func (*nopEncoder) Decode(raw string) string { return raw }

type byteEncoder struct{ table *[256]rune }

func (e *byteEncoder) Decode(raw string) string {
	r := make([]rune, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		r = append(r, e.table[raw[i]])
	}
	return string(r)
}

type dictEncoder struct{ v Value }

func (e *dictEncoder) Decode(raw string) string {
	r := make([]rune, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		r = append(r, e.decodeByte(raw[i]))
	}
	return string(r)
}

func (e *dictEncoder) decodeByte(b byte) rune {
	n := -1
	for j := 0; j < e.v.Len(); j++ {
		x := e.v.Index(j)
		if x.Kind() == Integer {
			n = int(x.Int64())
			continue
		}
		if x.Kind() == Name {
			if int(b) == n {
				if mapped := nameToRune[x.Name()]; mapped != 0 {
					return mapped
				}
				return rune(b)
			}
			n++
		}
	}
	return rune(b)
}

type byteRange struct {
	low, high string
}

type bfchar struct {
	orig, repl string
}

type bfrange struct {
	lo, hi string
	dst    Value
}

type cmap struct {
	space   [4][]byteRange
	bfrange []bfrange
	bfchar  []bfchar
}

func (m *cmap) Decode(raw string) string {
	var r []rune
	for len(raw) > 0 {
		runes, consumed := m.decodeNext(raw)
		r = append(r, runes...)
		raw = raw[consumed:]
	}
	return string(r)
}

func (m *cmap) decodeNext(raw string) ([]rune, int) {
	for n := 1; n <= 4 && n <= len(raw); n++ {
		if m.inCodeSpace(n, raw[:n]) {
			return m.lookupCode(n, raw[:n]), n
		}
	}
	return []rune{noRune}, 1
}

func (m *cmap) inCodeSpace(n int, code string) bool {
	for _, sp := range m.space[n-1] {
		if sp.low <= code && code <= sp.high {
			return true
		}
	}
	return false
}

func (m *cmap) lookupCode(n int, code string) []rune {
	for _, bc := range m.bfchar {
		if len(bc.orig) == n && bc.orig == code {
			return []rune(utf16Decode(bc.repl))
		}
	}
	for _, br := range m.bfrange {
		if len(br.lo) == n && br.lo <= code && code <= br.hi {
			return decodeBFRange(br, code)
		}
	}
	return []rune{noRune}
}

func decodeBFRange(br bfrange, code string) []rune {
	if br.dst.Kind() == String {
		s := br.dst.RawString()
		if len(s) > 0 && br.lo != code {
			b := []byte(s)
			b[len(b)-1] += code[len(code)-1] - br.lo[len(br.lo)-1]
			s = string(b)
		}
		return []rune(utf16Decode(s))
	}
	if br.dst.Kind() == Array {
		idx := int(code[len(code)-1] - br.lo[len(br.lo)-1])
		if v := br.dst.Index(idx); v.Kind() == String {
			return []rune(utf16Decode(v.RawString()))
		}
	}
	return []rune{noRune}
}

func readCmap(ctx context.Context, toUnicode Value) *cmap {
	var m cmap
	st := cmapState{m: &m, n: -1, ok: true}
	interpret(ctx, toUnicode, func(stk *stack, op string) {
		if st.ok {
			st.step(stk, op)
		}
	})
	if !st.ok {
		return nil
	}
	return &m
}

type cmapState struct {
	m  *cmap
	n  int
	ok bool
}

func (st *cmapState) step(stk *stack, op string) {
	switch op {
	case "dup":
		// "/CIDSystemInfo 3 dict dup begin … end def" needs the copy: without
		// it the def finds no dictionary to store.
		v := stk.pop()
		stk.push(v)
		stk.push(v)
	case "findresource":
		stk.pop()
		stk.pop()
		stk.push(newDictValue())
	case "begincmap":
		stk.push(newDictValue())
	case "endcmap":
		stk.pop()
	case "begincodespacerange", "beginbfchar", "beginbfrange":
		count := stk.pop().Int64()
		if count < 0 || count > maxCMapEntries {
			abortf("malformed PDF: CMap entry count exceeds limit")
		}
		st.n = int(count)
	case "endcodespacerange":
		st.endCodeSpaceRange(stk)
	case "endbfchar":
		st.endBFChar(stk)
	case "endbfrange":
		st.endBFRange(stk)
	case "defineresource":
		stk.pop()
		v := stk.pop()
		stk.pop()
		stk.push(v)
	default:
		// Ignore unrecognized CMap operators silently rather than writing to
		// stderr (upstream dslipak/pdf called println here).
	}
}

func (st *cmapState) endCodeSpaceRange(stk *stack) {
	if st.n < 0 {
		st.ok = false
		return
	}
	for range st.n {
		hi, lo := stk.pop().RawString(), stk.pop().RawString()
		if len(lo) == 0 || len(lo) > 4 || len(lo) != len(hi) {
			st.ok = false
			return
		}
		st.m.space[len(lo)-1] = append(st.m.space[len(lo)-1], byteRange{lo, hi})
	}
	st.n = -1
}

func (st *cmapState) endBFChar(stk *stack) {
	if st.n < 0 {
		st.ok = false
		return
	}
	for range st.n {
		repl, orig := stk.pop().RawString(), stk.pop().RawString()
		st.m.bfchar = append(st.m.bfchar, bfchar{orig, repl})
	}
	st.n = -1
}

func (st *cmapState) endBFRange(stk *stack) {
	if st.n < 0 {
		st.ok = false
		return
	}
	for range st.n {
		dst, hi, lo := stk.pop(), stk.pop().RawString(), stk.pop().RawString()
		st.m.bfrange = append(st.m.bfrange, bfrange{lo, hi, dst})
	}
	st.n = -1
}

type matrix [3][3]float64

var ident = matrix{{1, 0, 0}, {0, 1, 0}, {0, 0, 1}}

func (x matrix) mul(y matrix) matrix {
	var z matrix
	for i := range 3 {
		for j := range 3 {
			for k := range 3 {
				z[i][j] += x[i][k] * y[k][j]
			}
		}
	}
	return z
}

type gstate struct {
	tc    float64
	tw    float64
	th    float64
	tl    float64
	tf    font
	tfs   float64
	tmode int
	trise float64
	tm    matrix
	tlm   matrix
	ctm   matrix
}

// Content extracts positioned glyphs from p's content stream(s), respecting
// ctx cancellation and all safety bounds.
func (p Page) Content() (texts []Text, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			texts = nil
			err = recoverErr(rec)
		}
	}()
	ctx := context.Background()
	if p.V.r != nil && p.V.r.ctx != nil {
		ctx = p.V.r.ctx
	}
	checkCtx(ctx)
	// Validate /Parent chain before touching /Resources inside readContent.
	_ = p.resources()
	strm := p.V.Key("Contents")
	switch strm.Kind() {
	case Null:
		return nil, nil
	case Stream:
		return p.readContent(ctx, strm, nil), nil
	case Array:
		if strm.Len() > maxPageStreams {
			return nil, errors.New("malformed PDF: page has too many content streams")
		}
		var out []Text
		for i := 0; i < strm.Len(); i++ {
			checkCtx(ctx)
			out = p.readContent(ctx, strm.Index(i), out)
		}
		return out, nil
	default:
		return nil, nil
	}
}

type contentRunner struct {
	ctx    context.Context
	page   Page
	enc    textEncoding
	g      gstate
	gstack []gstate
	fonts  map[string]font
	text   []Text
}

func (p Page) readContent(ctx context.Context, strm Value, out []Text) []Text {
	if strm.Kind() != Stream {
		return out
	}
	cr := &contentRunner{
		ctx:   ctx,
		page:  p,
		enc:   &nopEncoder{},
		g:     gstate{th: 1, ctm: ident},
		fonts: make(map[string]font),
		text:  out,
	}
	interpret(ctx, strm, func(stk *stack, op string) {
		n := stk.len()
		args := make([]Value, n)
		for i := n - 1; i >= 0; i-- {
			args[i] = stk.pop()
		}
		cr.exec(op, args)
	})
	return cr.text
}

func (cr *contentRunner) showText(s string) {
	decoded := cr.enc.Decode(s)
	n := 0
	for _, ch := range decoded {
		if len(cr.text) >= maxPageGlyphs {
			abortf("malformed PDF: page glyph count exceeds limit")
		}
		var w0 float64
		if n < len(s) {
			w0 = cr.g.tf.width(int(s[n]))
		}
		n++
		fname := cr.g.tf.baseFont()
		if i := strings.Index(fname, "+"); i >= 0 {
			fname = fname[i+1:]
		}
		trm := matrix{{cr.g.tfs * cr.g.th, 0, 0}, {0, cr.g.tfs, 0}, {0, cr.g.trise, 1}}.mul(cr.g.tm).mul(cr.g.ctm)
		cr.text = append(cr.text, Text{
			Font:     fname,
			FontSize: trm[0][0],
			X:        trm[2][0],
			Y:        trm[2][1],
			W:        w0 / 1000 * trm[0][0],
			S:        string(ch),
		})
		tx := (w0/1000*cr.g.tfs + cr.g.tc) * cr.g.th
		cr.g.tm = matrix{{1, 0, 0}, {0, 1, 0}, {tx, 0, 1}}.mul(cr.g.tm)
	}
}

func (cr *contentRunner) exec(op string, args []Value) {
	switch op {
	case "cm", "q", "Q":
		cr.execGraphics(op, args)
	case "BT", "ET", "T*", "TD", "Td", "Tm":
		cr.execPosition(op, args)
	case "Tf", "Tc", "TL", "Tr", "Ts", "Tw", "Tz":
		cr.execTextState(op, args)
	case "\"", "'", "Tj", "TJ":
		cr.execShow(op, args)
	}
}

func (cr *contentRunner) execGraphics(op string, args []Value) {
	switch op {
	case "cm":
		if len(args) != 6 {
			abortf("bad cm")
		}
		cr.g.ctm = argsMatrix(args).mul(cr.g.ctm)
	case "q":
		if len(cr.gstack) >= maxGStackDepth {
			abortf("graphics stack overflow")
		}
		cr.gstack = append(cr.gstack, cr.g)
	case "Q":
		if n := len(cr.gstack) - 1; n >= 0 {
			cr.g = cr.gstack[n]
			cr.gstack = cr.gstack[:n]
		}
	}
}

func (cr *contentRunner) execPosition(op string, args []Value) {
	switch op {
	case "BT":
		cr.g.tm = ident
		cr.g.tlm = ident
	case "T*":
		cr.nextLine()
	case "TD":
		if len(args) != 2 {
			abortf("bad TD")
		}
		cr.g.tl = -args[1].Float64()
		cr.moveText(args[0].Float64(), args[1].Float64())
	case "Td":
		if len(args) != 2 {
			abortf("bad Td")
		}
		cr.moveText(args[0].Float64(), args[1].Float64())
	case "Tm":
		if len(args) != 6 {
			abortf("bad Tm")
		}
		m := argsMatrix(args)
		cr.g.tm = m
		cr.g.tlm = m
	}
}

func (cr *contentRunner) execTextState(op string, args []Value) {
	if op == "Tf" {
		if len(args) != 2 {
			abortf("bad Tf")
		}
		fname := args[0].Name()
		f, cached := cr.fonts[fname]
		if !cached {
			f = cr.page.font(fname)
			f.enc = f.encoder(cr.ctx)
			cr.fonts[fname] = f
		}
		cr.g.tf = f
		cr.enc = f.enc
		if cr.enc == nil {
			cr.enc = &nopEncoder{}
		}
		cr.g.tfs = args[1].Float64()
		return
	}
	if len(args) != 1 {
		abortf("bad %s", op)
	}
	switch op {
	case "Tc":
		cr.g.tc = args[0].Float64()
	case "TL":
		cr.g.tl = args[0].Float64()
	case "Tr":
		cr.g.tmode = int(args[0].Int64())
	case "Ts":
		cr.g.trise = args[0].Float64()
	case "Tw":
		cr.g.tw = args[0].Float64()
	case "Tz":
		cr.g.th = args[0].Float64() / 100
	}
}

func (cr *contentRunner) execShow(op string, args []Value) {
	switch op {
	case "\"":
		if len(args) != 3 {
			abortf("bad \"")
		}
		cr.g.tw = args[0].Float64()
		cr.g.tc = args[1].Float64()
		cr.nextLine()
		cr.showText(args[2].RawString())
	case "'":
		if len(args) != 1 {
			abortf("bad '")
		}
		cr.nextLine()
		cr.showText(args[0].RawString())
	case "Tj":
		if len(args) != 1 {
			abortf("bad Tj")
		}
		cr.showText(args[0].RawString())
	case "TJ":
		if len(args) == 0 {
			return
		}
		v := args[0]
		for i := 0; i < v.Len(); i++ {
			x := v.Index(i)
			if x.Kind() == String {
				cr.showText(x.RawString())
			} else {
				tx := -x.Float64() / 1000 * cr.g.tfs * cr.g.th
				cr.g.tm = matrix{{1, 0, 0}, {0, 1, 0}, {tx, 0, 1}}.mul(cr.g.tm)
			}
		}
	}
}

func (cr *contentRunner) nextLine() {
	cr.moveText(0, -cr.g.tl)
}

func (cr *contentRunner) moveText(tx, ty float64) {
	cr.g.tlm = matrix{{1, 0, 0}, {0, 1, 0}, {tx, ty, 1}}.mul(cr.g.tlm)
	cr.g.tm = cr.g.tlm
}

func argsMatrix(args []Value) matrix {
	var m matrix
	for i := range 6 {
		m[i/2][i%2] = args[i].Float64()
	}
	m[2][2] = 1
	return m
}
