// Copyright 2014 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.
//
// Forked and hardened from github.com/dslipak/pdf (derived from rsc.io/pdf).

package pdf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// Hard limits enforced inside the lexer and object reader so hostile PDFs
// cannot trigger unbounded memory growth, stack overflow, or infinite loops.
const (
	maxTokenBytes     = 1 << 20
	maxContainerElems = 65536
	maxNestingDepth   = 64
	maxStreamBytes    = 4 << 20
	maxXRefSize       = 1 << 20
	maxXRefHops       = 32
	maxXRefWidth      = 8
	maxPNGColumns     = 1 << 16
	maxResolveDepth   = 16
	maxExtendsHops    = 32
	maxObjStmCount    = 65536
	maxTreeDepth      = 32
	maxTreeNodes      = 2000
	maxPageStreams    = 64
	maxCMapEntries    = 65536
	maxInterpretOps   = 500_000
	maxStackSize      = 65536
	maxDictDepth      = 64
	maxGStackDepth    = 64
	maxPageGlyphs     = 500_000
)

// pdfAbort is panicked internally when ctx is cancelled or a hard safety limit
// is hit, and converted back to a normal error at package entry points.
type pdfAbort struct{ err error }

func abortf(format string, args ...any) {
	panic(pdfAbort{err: fmt.Errorf(format, args...)})
}

func checkCtx(ctx context.Context) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			panic(pdfAbort{err: err})
		}
	}
}

type token any
type name string
type keyword string

type buffer struct {
	ctx         context.Context
	r           io.Reader
	buf         []byte
	pos         int
	offset      int64
	tmp         []byte
	unread      []token
	allowEOF    bool
	allowObjptr bool
	allowStream bool
	eof         bool
	depth       int
	key         []byte
	useAES      bool
	objptr      objptr
}

func newBuffer(ctx context.Context, r io.Reader, offset int64) *buffer {
	return &buffer{
		ctx:         ctx,
		r:           r,
		offset:      offset,
		buf:         make([]byte, 0, 4096),
		allowObjptr: true,
		allowStream: true,
	}
}

func (b *buffer) readByte() byte {
	if b.pos >= len(b.buf) {
		_, _ = b.reload()
		if b.pos >= len(b.buf) {
			return '\n'
		}
	}
	c := b.buf[b.pos]
	b.pos++
	return c
}

func (b *buffer) reload() (bool, error) {
	checkCtx(b.ctx)
	n := cap(b.buf) - int(b.offset%int64(cap(b.buf)))
	if n <= 0 || n > cap(b.buf) {
		n = cap(b.buf)
	}
	n, err := b.r.Read(b.buf[:n])
	if n == 0 && err != nil {
		b.buf = b.buf[:0]
		b.pos = 0
		if errors.Is(err, io.EOF) {
			b.eof = true
			return false, err
		}
		if errors.Is(err, errStreamLimit) {
			panic(pdfAbort{err: err})
		}
		b.eof = true
		return false, err
	}
	b.offset += int64(n)
	b.buf = b.buf[:n]
	b.pos = 0
	return true, err
}

func (b *buffer) seekForward(offset int64) error {
	if offset < 0 || offset > maxStreamBytes {
		return errors.New("malformed PDF: object stream offset out of bounds")
	}
	for b.offset < offset {
		rel, err := b.reload()
		if err != nil {
			return err
		}
		if !rel {
			return io.EOF
		}
	}
	pos := len(b.buf) - int(b.offset-offset)
	if pos < 0 || pos > len(b.buf) {
		return errors.New("malformed PDF: object stream offset out of bounds")
	}
	b.pos = pos
	return nil
}

func (b *buffer) readOffset() int64 {
	return b.offset - int64(len(b.buf)) + int64(b.pos)
}

func (b *buffer) unreadByte() {
	if b.pos > 0 {
		b.pos--
	}
}

func (b *buffer) unreadToken(t token) {
	b.unread = append(b.unread, t)
}

func (b *buffer) skipWhitespaceAndComments() (byte, bool) {
	c := b.readByte()
	for {
		if b.eof {
			return 0, false
		}
		if isSpace(c) {
			c = b.readByte()
			continue
		}
		if c == '%' {
			for !b.eof && c != '\r' && c != '\n' {
				c = b.readByte()
			}
			continue
		}
		return c, true
	}
}

func (b *buffer) readToken() token {
	if n := len(b.unread); n > 0 {
		t := b.unread[n-1]
		b.unread = b.unread[:n-1]
		return t
	}
	checkCtx(b.ctx)

	c, ok := b.skipWhitespaceAndComments()
	if !ok {
		return io.EOF
	}

	switch c {
	case '<':
		if b.readByte() == '<' {
			return keyword("<<")
		}
		if !b.eof {
			b.unreadByte()
		}
		return b.readHexString()
	case '(':
		return b.readLiteralString()
	case '[', ']', '{', '}':
		return keyword(c)
	case '/':
		return b.readName()
	case '>':
		if b.readByte() == '>' {
			return keyword(">>")
		}
		if !b.eof {
			b.unreadByte()
		}
		return fmt.Sprintf("unexpected delimiter %#q", rune(c))
	default:
		if isDelim(c) {
			return fmt.Sprintf("unexpected delimiter %#q", rune(c))
		}
		b.unreadByte()
		return b.readKeyword()
	}
}

func (b *buffer) nextNonSpaceByte() (byte, bool) {
	for {
		c := b.readByte()
		if b.eof {
			return 0, false
		}
		if !isSpace(c) {
			return c, true
		}
	}
}

func (b *buffer) readHexString() token {
	tmp := b.tmp[:0]
	for len(tmp) < maxTokenBytes {
		c, ok := b.nextNonSpaceByte()
		if !ok || c == '>' {
			break
		}
		c2, ok := b.nextNonSpaceByte()
		if !ok {
			break
		}
		if c2 == '>' {
			x := unhex(c) << 4
			if x >= 0 {
				tmp = append(tmp, byte(x))
			}
			break
		}
		x := unhex(c)<<4 | unhex(c2)
		if x < 0 {
			break
		}
		tmp = append(tmp, byte(x))
	}
	if len(tmp) >= maxTokenBytes {
		abortf("malformed PDF: hex string exceeds limit")
	}
	b.tmp = tmp
	return string(tmp)
}

func unhex(b byte) int {
	switch {
	case '0' <= b && b <= '9':
		return int(b) - '0'
	case 'a' <= b && b <= 'f':
		return int(b) - 'a' + 10
	case 'A' <= b && b <= 'F':
		return int(b) - 'A' + 10
	}
	return -1
}

func (b *buffer) readLiteralString() token {
	tmp := b.tmp[:0]
	depth := 1
	for len(tmp) < maxTokenBytes {
		c := b.readByte()
		if b.eof {
			break
		}
		switch c {
		case '(':
			depth++
			tmp = append(tmp, c)
		case ')':
			depth--
			if depth == 0 {
				b.tmp = tmp
				return string(tmp)
			}
			tmp = append(tmp, c)
		case '\\':
			tmp = b.appendLiteralEscape(tmp)
		default:
			tmp = append(tmp, c)
		}
	}
	if len(tmp) >= maxTokenBytes {
		abortf("malformed PDF: string literal exceeds limit")
	}
	b.tmp = tmp
	return string(tmp)
}

func (b *buffer) appendLiteralEscape(tmp []byte) []byte {
	c := b.readByte()
	if b.eof {
		return tmp
	}
	switch c {
	case 'n':
		return append(tmp, '\n')
	case 'r':
		return append(tmp, '\r')
	case 'b':
		return append(tmp, '\b')
	case 't':
		return append(tmp, '\t')
	case 'f':
		return append(tmp, '\f')
	case '(', ')', '\\':
		return append(tmp, c)
	case '\r':
		if b.readByte() != '\n' && !b.eof {
			b.unreadByte()
		}
		return tmp
	case '\n':
		return tmp
	case '0', '1', '2', '3', '4', '5', '6', '7':
		return append(tmp, b.readOctalEscape(c))
	default:
		return append(tmp, '\\', c)
	}
}

func (b *buffer) readOctalEscape(first byte) byte {
	x := int(first - '0')
	for range 2 {
		c := b.readByte()
		if b.eof || c < '0' || c > '7' {
			if !b.eof {
				b.unreadByte()
			}
			break
		}
		x = x*8 + int(c-'0')
	}
	return byte(x)
}

func (b *buffer) readName() token {
	tmp := b.tmp[:0]
	for len(tmp) < maxTokenBytes {
		c := b.readByte()
		if b.eof {
			break
		}
		if isDelim(c) || isSpace(c) {
			b.unreadByte()
			break
		}
		if c == '#' {
			x := unhex(b.readByte())<<4 | unhex(b.readByte())
			if x >= 0 {
				tmp = append(tmp, byte(x))
			}
			continue
		}
		tmp = append(tmp, c)
	}
	if len(tmp) >= maxTokenBytes {
		abortf("malformed PDF: name exceeds limit")
	}
	b.tmp = tmp
	return name(string(tmp))
}

func (b *buffer) readKeyword() token {
	tmp := b.tmp[:0]
	for len(tmp) < maxTokenBytes {
		c := b.readByte()
		if b.eof {
			break
		}
		if isDelim(c) || isSpace(c) {
			b.unreadByte()
			break
		}
		tmp = append(tmp, c)
	}
	if len(tmp) >= maxTokenBytes {
		abortf("malformed PDF: keyword exceeds limit")
	}
	b.tmp = tmp
	s := string(tmp)
	switch {
	case s == "true":
		return true
	case s == "false":
		return false
	case isInteger(s):
		x, _ := strconv.ParseInt(s, 10, 64)
		return x
	case isReal(s):
		x, _ := strconv.ParseFloat(s, 64)
		return x
	}
	return keyword(s)
}

func isInteger(s string) bool {
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}
	if len(s) == 0 {
		return false
	}
	for _, c := range s {
		if c < '0' || '9' < c {
			return false
		}
	}
	return true
}

func isReal(s string) bool {
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}
	if len(s) == 0 {
		return false
	}
	ndot := 0
	for _, c := range s {
		if c == '.' {
			ndot++
			continue
		}
		if c < '0' || '9' < c {
			return false
		}
	}
	return ndot == 1
}

type object any
type dict map[name]object
type array []object

type stream struct {
	hdr    dict
	ptr    objptr
	offset int64
}

type objptr struct {
	id  uint32
	gen uint16
}

type objdef struct {
	ptr objptr
	obj object
}

func (b *buffer) readObject() (object, error) {
	if b.depth >= maxNestingDepth {
		abortf("malformed PDF: object nesting depth exceeds limit")
	}
	tok := b.readToken()
	if tok == io.EOF {
		return nil, io.EOF
	}
	if kw, ok := tok.(keyword); ok {
		return b.readKeywordObject(kw)
	}
	if str, ok := tok.(string); ok && b.key != nil && b.objptr.id != 0 {
		tok = decryptString(b.key, b.useAES, b.objptr, str)
	}
	if !b.allowObjptr {
		return tok, nil
	}
	if t1, ok := tok.(int64); ok && t1 >= 0 && int64(uint32(t1)) == t1 {
		return b.readIndirectOrInt(t1)
	}
	return tok, nil
}

func (b *buffer) readKeywordObject(kw keyword) (object, error) {
	switch kw {
	case "null":
		return nil, nil
	case "<<":
		b.depth++
		defer func() { b.depth-- }()
		return b.readDict(), nil
	case "[":
		b.depth++
		defer func() { b.depth-- }()
		return b.readArray(), nil
	default:
		return nil, fmt.Errorf("unexpected keyword %q parsing object", kw)
	}
}

func (b *buffer) readIndirectOrInt(t1 int64) (object, error) {
	tok2 := b.readToken()
	if t2, ok := tok2.(int64); ok && t2 >= 0 && int64(uint16(t2)) == t2 {
		tok3 := b.readToken()
		switch tok3 {
		case keyword("R"):
			return objptr{uint32(t1), uint16(t2)}, nil
		case keyword("obj"):
			return b.readObjDef(objptr{uint32(t1), uint16(t2)})
		}
		b.unreadToken(tok3)
	}
	b.unreadToken(tok2)
	return t1, nil
}

func (b *buffer) readObjDef(ptr objptr) (object, error) {
	old := b.objptr
	b.objptr = ptr
	defer func() { b.objptr = old }()
	b.depth++
	defer func() { b.depth-- }()
	obj, err := b.readObject()
	if err != nil {
		return nil, err
	}
	if _, ok := obj.(stream); !ok {
		if tok4 := b.readToken(); tok4 != keyword("endobj") && tok4 != io.EOF {
			b.unreadToken(tok4)
		}
	}
	return objdef{ptr, obj}, nil
}

func (b *buffer) readArray() object {
	var x array
	for len(x) < maxContainerElems {
		tok := b.readToken()
		if tok == nil || tok == io.EOF || tok == keyword("]") {
			return x
		}
		b.unreadToken(tok)
		res, err := b.readObject()
		if err != nil {
			return x
		}
		x = append(x, res)
	}
	abortf("malformed PDF: array exceeds element limit")
	return nil
}

func (b *buffer) readDict() object {
	x := make(dict)
	for len(x) < maxContainerElems {
		tok := b.readToken()
		if tok == nil || tok == io.EOF || tok == keyword(">>") {
			break
		}
		n, ok := tok.(name)
		if !ok {
			continue
		}
		res, err := b.readObject()
		if err != nil {
			return x
		}
		x[n] = res
	}
	if len(x) >= maxContainerElems {
		abortf("malformed PDF: dictionary exceeds entry limit")
	}
	return b.maybeReadStream(x)
}

func (b *buffer) maybeReadStream(x dict) object {
	if !b.allowStream {
		return x
	}
	tok := b.readToken()
	if tok != keyword("stream") {
		if tok != io.EOF {
			b.unreadToken(tok)
		}
		return x
	}
	switch b.readByte() {
	case '\r':
		if b.readByte() != '\n' && !b.eof {
			b.unreadByte()
		}
	case '\n':
	default:
		return errors.New("stream keyword not followed by newline")
	}
	return stream{x, b.objptr, b.readOffset()}
}

func isSpace(b byte) bool {
	switch b {
	case '\x00', '\t', '\n', '\f', '\r', ' ':
		return true
	}
	return false
}

func isDelim(b byte) bool {
	switch b {
	case '<', '>', '(', ')', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}
