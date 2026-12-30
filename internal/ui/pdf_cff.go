package ui

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
)

// A CFF reader and subsetter for the PDF export's fallback fonts: the
// OpenType fonts whose outlines are CFF (an "OTTO" .otf, or a CFF face in a
// .ttc), such as Noto Sans CJK, the usual CJK font on Linux. Such a font is
// 16-20 MB, so it is embedded as a subset, never whole.
//
// The subset is always a CID-keyed CFF (FontFile3 /CIDFontType0C) holding
// only the glyphs drawn and .notdef. Its charset gives each the CID that is
// the font's own glyph number, so the content streams, the /W widths and
// /ToUnicode use the font's glyph numbers, as they do for a TrueType face.
// The subroutines the kept glyphs call are kept and every other one is
// emptied: their numbering, and the charstrings that call them, stay as
// they are. An empty subroutine costs no bytes and an offset that repeats
// the last, which compresses to nearly nothing, where a one-byte return
// in each of a CJK font's tens of thousands made the subset ten times the
// size. A name-keyed font is made CID-keyed with one Font DICT holding its
// Private DICT.
//
// Not handled: CFF2 (variable fonts), refused like any unusable font, and
// the deprecated seac form of endchar, whose accent glyphs a name-keyed
// font names by standard code; a CID-keyed font, as CJK ones are, may not
// use it.

var (
	errCFF      = errors.New("malformed CFF table")
	errCFFDepth = errors.New("CFF charstring nests or runs too deep")
)

// cffFont is a parsed CFF table. The slices point into the table.
type cffFont struct {
	name     []byte
	top      []cffEntry
	strings  [][]byte
	gsubrs   [][]byte
	glyphs   [][]byte // charstrings by glyph number
	fdSelect []byte   // Font DICT per glyph; nil for a name-keyed font
	fds      []cffFD
}

// cffFD is a Font DICT and what it points to: a name-keyed font has one,
// with no entries of its own.
type cffFD struct {
	font    []cffEntry
	private []cffEntry
	subrs   [][]byte
}

// cffEntry is a DICT operator and its operands, as written and as
// integers (a real reads as 0: no offset is one).
type cffEntry struct {
	op   int // an escaped operator is 1200 + its second byte
	raw  []byte
	args []int
}

const (
	cffCharset     = 15
	cffEncoding    = 16
	cffCharStrings = 17
	cffPrivate     = 18
	cffSubrs       = 19
	cffROS         = 1230
	cffCIDCount    = 1234
	cffFDArray     = 1236
	cffFDSelect    = 1237
	cffStdStrings  = 391 // SIDs below are the standard strings
)

// cffIndex reads the INDEX at off and returns its items and where it ends.
func cffIndex(b []byte, off int) ([][]byte, int, error) {
	if off < 0 || off+2 > len(b) {
		return nil, 0, errCFF
	}
	n := be16(b, off)
	if n == 0 {
		return nil, off + 2, nil
	}
	if off+3 > len(b) {
		return nil, 0, errCFF
	}
	size := int(b[off+2])
	offs, data := off+3, off+3+(n+1)*size
	if size < 1 || size > 4 || data > len(b) {
		return nil, 0, errCFF
	}
	at := func(i int) int {
		v := 0
		for _, c := range b[offs+i*size : offs+(i+1)*size] {
			v = v<<8 | int(c)
		}
		return data - 1 + v
	}
	items := make([][]byte, n)
	prev := at(0)
	for i := range items {
		next := at(i + 1)
		if prev < data || next < prev || next > len(b) {
			return nil, 0, errCFF
		}
		items[i] = b[prev:next]
		prev = next
	}
	return items, prev, nil
}

// cffDict reads a DICT's entries.
func cffDict(b []byte) ([]cffEntry, error) {
	var out []cffEntry
	start := 0
	var args []int
	for i := 0; i < len(b); {
		c := b[i]
		if c > 21 {
			v, n, err := cffDictNumber(b[i:])
			if err != nil {
				return nil, err
			}
			args = append(args, v)
			i += n
			continue
		}
		op := int(c)
		i++
		if c == 12 {
			if i >= len(b) {
				return nil, errCFF
			}
			op = 1200 + int(b[i])
			i++
		}
		out = append(out, cffEntry{op: op, raw: b[start:i], args: args})
		start, args = i, nil
	}
	return out, nil
}

// cffDictNumber reads one DICT operand and its length in bytes.
func cffDictNumber(b []byte) (int, int, error) {
	switch c := b[0]; {
	case c == 29 && len(b) >= 5:
		return int(int32(be32(b, 1))), 5, nil
	case c == 30:
		for i := 1; i < len(b); i++ { // a real: nibbles up to an 0xf one
			if b[i]&0x0f == 0x0f || b[i]>>4 == 0x0f {
				return 0, i + 1, nil
			}
		}
		return 0, 0, errCFF
	}
	return cffShortNumber(b)
}

// cffShortNumber reads the operand forms DICTs and charstrings share.
func cffShortNumber(b []byte) (int, int, error) {
	c := int(b[0])
	switch {
	case c >= 32 && c <= 246:
		return c - 139, 1, nil
	case c >= 247 && c <= 250 && len(b) >= 2:
		return (c-247)*256 + int(b[1]) + 108, 2, nil
	case c >= 251 && c <= 254 && len(b) >= 2:
		return -(c-251)*256 - int(b[1]) - 108, 2, nil
	case c == 28 && len(b) >= 3:
		return bes16(b, 1), 3, nil
	}
	return 0, 0, errCFF
}

func cffLookup(d []cffEntry, op int) []int {
	for _, e := range d {
		if e.op == op {
			return e.args
		}
	}
	return nil
}

// parseCFF reads a CFF table whose font has numGlyphs glyphs.
func parseCFF(b []byte, numGlyphs int) (*cffFont, error) {
	if len(b) < 4 || b[0] != 1 {
		return nil, errCFF
	}
	var idx [4][][]byte // Name, Top DICT, String and Global Subr INDEXes
	end := int(b[2])
	for i := range idx {
		var err error
		if idx[i], end, err = cffIndex(b, end); err != nil {
			return nil, err
		}
	}
	if len(idx[0]) == 0 || len(idx[1]) == 0 {
		return nil, errCFF
	}
	c := &cffFont{name: idx[0][0], strings: idx[2], gsubrs: idx[3]}
	var err error
	if c.top, err = cffDict(idx[1][0]); err != nil {
		return nil, err
	}
	cs := cffLookup(c.top, cffCharStrings)
	if len(cs) != 1 {
		return nil, errCFF
	}
	if c.glyphs, _, err = cffIndex(b, cs[0]); err != nil {
		return nil, err
	}
	if len(c.glyphs) == 0 || len(c.glyphs) < numGlyphs {
		return nil, errCFF
	}
	if cffLookup(c.top, cffROS) != nil {
		return c, c.parseCID(b)
	}
	fd, err := cffReadPrivate(b, c.top)
	c.fds = []cffFD{fd}
	return c, err
}

// parseCID reads a CID-keyed font's Font DICTs and which glyph uses which.
func (c *cffFont) parseCID(b []byte) error {
	arr, sel := cffLookup(c.top, cffFDArray), cffLookup(c.top, cffFDSelect)
	if len(arr) != 1 || len(sel) != 1 {
		return errCFF
	}
	dicts, _, err := cffIndex(b, arr[0])
	if err != nil || len(dicts) == 0 || len(dicts) > 256 {
		return errCFF
	}
	for _, d := range dicts {
		font, err := cffDict(d)
		if err != nil {
			return err
		}
		fd, err := cffReadPrivate(b, font)
		if err != nil {
			return err
		}
		fd.font = font
		c.fds = append(c.fds, fd)
	}
	c.fdSelect, err = cffFDSelectTable(b, sel[0], len(c.glyphs))
	if err != nil {
		return err
	}
	for _, fd := range c.fdSelect {
		if int(fd) >= len(c.fds) {
			return errCFF
		}
	}
	return nil
}

// cffReadPrivate reads the Private DICT dict points to and its subroutines.
func cffReadPrivate(b []byte, dict []cffEntry) (cffFD, error) {
	p := cffLookup(dict, cffPrivate)
	if len(p) != 2 {
		return cffFD{}, errCFF
	}
	size, off := p[0], p[1]
	if size < 0 || off < 0 || off+size > len(b) {
		return cffFD{}, errCFF
	}
	priv, err := cffDict(b[off : off+size])
	if err != nil {
		return cffFD{}, err
	}
	fd := cffFD{private: priv}
	if s := cffLookup(priv, cffSubrs); len(s) == 1 {
		if fd.subrs, _, err = cffIndex(b, off+s[0]); err != nil {
			return cffFD{}, err
		}
	}
	return fd, nil
}

// cffFDSelectTable reads an FDSelect (format 0 or 3) for n glyphs.
func cffFDSelectTable(b []byte, off, n int) ([]byte, error) {
	if off < 0 || off >= len(b) {
		return nil, errCFF
	}
	switch b[off] {
	case 0:
		if off+1+n > len(b) {
			return nil, errCFF
		}
		return b[off+1 : off+1+n], nil
	case 3:
		if off+3 > len(b) {
			return nil, errCFF
		}
		ranges := be16(b, off+1)
		if off+3+3*ranges+2 > len(b) {
			return nil, errCFF
		}
		out := make([]byte, n)
		for r := 0; r < ranges; r++ {
			rec := off + 3 + 3*r
			first, fd, next := be16(b, rec), b[rec+2], be16(b, rec+3)
			for g := first; g < next && g < n; g++ {
				out[g] = fd
			}
		}
		return out, nil
	}
	return nil, errCFF
}

func (c *cffFont) fd(g int) int {
	if c.fdSelect == nil {
		return 0
	}
	return int(c.fdSelect[g])
}

func cffBias(n int) int {
	switch {
	case n < 1240:
		return 107
	case n < 33900:
		return 1131
	}
	return 32768
}

// csWalker follows one glyph's charstring through the subroutines it
// calls, to learn which those are. It counts stems only to know how many
// bytes a hintmask takes.
type csWalker struct {
	gsubrs, subrs [][]byte
	usedG, usedL  map[int]bool
	stack         []int
	stems         int
	steps         int
}

// walk runs cs and reports whether it ended the glyph.
func (w *csWalker) walk(cs []byte, depth int) (bool, error) {
	if depth > 10 {
		return false, errCFFDepth
	}
	for i := 0; i < len(cs); {
		if w.steps++; w.steps > 1<<16 || len(w.stack) > 513 {
			return false, errCFFDepth
		}
		c := cs[i]
		if c == 28 || c >= 32 {
			v, n, err := csNumber(cs[i:])
			if err != nil {
				return false, err
			}
			w.stack = append(w.stack, v)
			i += n
			continue
		}
		i++
		end, skip, err := w.operator(c, cs[i:], depth)
		if end || err != nil {
			return end, err
		}
		i += skip
	}
	return false, nil
}

// operator runs one charstring operator, rest being the bytes after it,
// and reports whether it ended the glyph and how many of rest it took.
func (w *csWalker) operator(c byte, rest []byte, depth int) (end bool, skip int, err error) {
	switch c {
	case 1, 3, 18, 23: // hstem, vstem, hstemhm, vstemhm
		w.stems += len(w.stack) / 2
	case 19, 20: // hintmask, cntrmask: an implied vstem first
		w.stems += len(w.stack) / 2
		skip = (w.stems + 7) / 8
	case 10, 29: // callsubr, callgsubr
		return w.call(c == 29, depth)
	case 11: // return
		return false, 0, errCFFReturn
	case 14: // endchar
		return true, 0, nil
	case 12:
		skip = 1
	}
	w.stack = w.stack[:0]
	if skip > len(rest) {
		return false, 0, errCFF
	}
	return false, skip, nil
}

// errCFFReturn ends a subroutine's walk; its caller goes on.
var errCFFReturn = errors.New("return")

func (w *csWalker) call(global bool, depth int) (bool, int, error) {
	if len(w.stack) == 0 {
		return false, 0, errCFF
	}
	subrs, used := w.subrs, w.usedL
	if global {
		subrs, used = w.gsubrs, w.usedG
	}
	n := w.stack[len(w.stack)-1] + cffBias(len(subrs))
	w.stack = w.stack[:len(w.stack)-1]
	if n < 0 || n >= len(subrs) {
		return false, 0, errCFF
	}
	used[n] = true
	end, err := w.walk(subrs[n], depth+1)
	if errors.Is(err, errCFFReturn) {
		err = nil
	}
	return end, 0, err
}

// csNumber reads a charstring operand; a 16.16 fixed reads as its
// integer part.
func csNumber(b []byte) (int, int, error) {
	if b[0] == 255 {
		if len(b) < 5 {
			return 0, 0, errCFF
		}
		return int(int32(be32(b, 1)) >> 16), 5, nil
	}
	return cffShortNumber(b)
}

// usedSubrs are the global and, per Font DICT, local subroutines the
// glyphs keep call. A glyph that cannot be followed keeps them all.
func (c *cffFont) usedSubrs(keep []int) (map[int]bool, []map[int]bool) {
	usedG := map[int]bool{}
	usedL := make([]map[int]bool, len(c.fds))
	for i := range usedL {
		usedL[i] = map[int]bool{}
	}
	for _, g := range keep {
		fd := c.fd(g)
		w := &csWalker{gsubrs: c.gsubrs, subrs: c.fds[fd].subrs, usedG: usedG, usedL: usedL[fd]}
		if _, err := w.walk(c.glyphs[g], 0); err != nil && !errors.Is(err, errCFFReturn) {
			for i := range c.gsubrs {
				usedG[i] = true
			}
			for i := range c.fds[fd].subrs {
				usedL[fd][i] = true
			}
		}
	}
	return usedG, usedL
}

// subset is the CID-keyed CFF of glyph 0 and used, each keeping its
// glyph number as its CID.
func (c *cffFont) subset(used map[uint16]string) []byte {
	keep := []int{0}
	for g := range used {
		if int(g) > 0 && int(g) < len(c.glyphs) {
			keep = append(keep, int(g))
		}
	}
	slices.Sort(keep)
	usedG, usedL := c.usedSubrs(keep)
	strs := slices.Clone(c.strings)
	sid := func(s string) int {
		for i, x := range strs {
			if string(x) == s {
				return cffStdStrings + i
			}
		}
		strs = append(strs, []byte(s))
		return cffStdStrings + len(strs) - 1
	}
	ros := [2]int{sid("Adobe"), sid("Identity")}
	charset, fdSelect := []byte{0}, []byte{0}
	glyphs := make([][]byte, len(keep))
	fdUsed := make([]bool, len(c.fds))
	for i, g := range keep {
		glyphs[i] = c.glyphs[g]
		if i > 0 {
			charset = binary.BigEndian.AppendUint16(charset, uint16(g))
		}
		fdSelect = append(fdSelect, byte(c.fd(g)))
		fdUsed[c.fd(g)] = true
	}
	l := cffLayout{
		head:     [][]byte{{1, 0, 4, 4}, cffWriteIndex([][]byte{c.name})},
		strings:  cffWriteIndex(strs),
		gsubrs:   cffWriteIndex(cffBlank(c.gsubrs, usedG)),
		charset:  charset,
		fdSelect: fdSelect,
		glyphs:   cffWriteIndex(glyphs),
	}
	for i, fd := range c.fds {
		var subrs [][]byte
		if fdUsed[i] {
			subrs = cffBlank(fd.subrs, usedL[i])
		}
		l.fds = append(l.fds, cffOutFD{font: fd.font, private: fd.private, subrs: subrs})
	}
	return l.write(c.top, ros, len(c.glyphs))
}

// cffBlank is subrs with every one not in used emptied. Nothing calls
// those, so nothing runs them. With none used there are no subroutines at
// all: FreeType refuses the font for an index of only empty entries.
func cffBlank(subrs [][]byte, used map[int]bool) [][]byte {
	if len(used) == 0 {
		return nil
	}
	out := make([][]byte, len(subrs))
	for i, s := range subrs {
		out[i] = nil
		if used[i] {
			out[i] = s
		}
	}
	return out
}

func cffWriteIndex(items [][]byte) []byte {
	if len(items) == 0 {
		return []byte{0, 0}
	}
	total := 1
	for _, it := range items {
		total += len(it)
	}
	size := 1
	for total >= 1<<(8*size) {
		size++
	}
	out := binary.BigEndian.AppendUint16(nil, uint16(len(items)))
	out = append(out, byte(size))
	off := 1
	put := func(v int) {
		for s := size - 1; s >= 0; s-- {
			out = append(out, byte(v>>(8*s)))
		}
	}
	put(off)
	for _, it := range items {
		off += len(it)
		put(off)
	}
	for _, it := range items {
		out = append(out, it...)
	}
	return out
}

// cffInt is a DICT integer in its five-byte form, so a DICT's size does
// not depend on the offsets in it and the layout is known before them.
func cffInt(v int) []byte {
	return binary.BigEndian.AppendUint32([]byte{29}, uint32(int32(v)))
}

func cffOp(op int, args ...int) []byte {
	var out []byte
	for _, a := range args {
		out = append(out, cffInt(a)...)
	}
	if op >= 1200 {
		return append(out, 12, byte(op-1200))
	}
	return append(out, byte(op))
}

type cffOutFD struct {
	font, private []cffEntry
	subrs         [][]byte
}

// cffLayout is a subset's parts, in the order they are written.
type cffLayout struct {
	head              [][]byte // header and Name INDEX
	strings, gsubrs   []byte
	charset, fdSelect []byte
	glyphs            []byte
	fds               []cffOutFD
}

// cffTopDropped are the Top DICT entries the subset writes anew, or that
// a CID-keyed font has no use for.
var cffTopDropped = []int{cffCharset, cffEncoding, cffCharStrings, cffPrivate, cffROS, cffCIDCount,
	cffFDArray, cffFDSelect, 13, 14} // UniqueID and XUID name the whole font

func (l *cffLayout) topDict(top []cffEntry, ros [2]int, cids, charset, fdSelect, glyphs, fdArray int) []byte {
	out := cffOp(cffROS, ros[0], ros[1], 0)
	for _, e := range top {
		if !slices.Contains(cffTopDropped, e.op) {
			out = append(out, e.raw...)
		}
	}
	out = append(out, cffOp(cffCIDCount, cids)...)
	out = append(out, cffOp(cffCharset, charset)...)
	out = append(out, cffOp(cffFDSelect, fdSelect)...)
	out = append(out, cffOp(cffFDArray, fdArray)...)
	return append(out, cffOp(cffCharStrings, glyphs)...)
}

// privates are each Font DICT's Private DICT followed by its subroutines,
// and the Font DICTs pointing at them from base on.
func (l *cffLayout) privates(base int) (fonts [][]byte, data []byte) {
	for _, fd := range l.fds {
		var priv []byte
		for _, e := range fd.private {
			if e.op != cffSubrs {
				priv = append(priv, e.raw...)
			}
		}
		if len(fd.subrs) > 0 {
			priv = append(priv, cffOp(cffSubrs, len(priv)+6)...) // past itself
		}
		font := []byte{}
		for _, e := range fd.font {
			if e.op != cffPrivate {
				font = append(font, e.raw...)
			}
		}
		fonts = append(fonts, append(font, cffOp(cffPrivate, len(priv), base+len(data))...))
		data = append(data, priv...)
		if len(fd.subrs) > 0 {
			data = append(data, cffWriteIndex(fd.subrs)...)
		}
	}
	return fonts, data
}

func (l *cffLayout) write(top []cffEntry, ros [2]int, cids int) []byte {
	var pre bytes.Buffer
	for _, h := range l.head {
		pre.Write(h)
	}
	topLen := len(cffWriteIndex([][]byte{l.topDict(top, ros, 0, 0, 0, 0, 0)}))
	charset := pre.Len() + topLen + len(l.strings) + len(l.gsubrs)
	fdSelect := charset + len(l.charset)
	glyphs := fdSelect + len(l.fdSelect)
	fdArray := glyphs + len(l.glyphs)
	fonts, _ := l.privates(0)
	fonts, data := l.privates(fdArray + len(cffWriteIndex(fonts)))
	out := pre.Bytes()
	out = append(out, cffWriteIndex([][]byte{l.topDict(top, ros, cids, charset, fdSelect, glyphs, fdArray)})...)
	for _, part := range [][]byte{l.strings, l.gsubrs, l.charset, l.fdSelect, l.glyphs, cffWriteIndex(fonts), data} {
		out = append(out, part...)
	}
	return out
}
