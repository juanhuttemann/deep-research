// Copyright 2014 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.
//
// Forked and hardened from github.com/dslipak/pdf (derived from rsc.io/pdf).

package pdf

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rc4"
	"encoding/ascii85"
	"errors"
	"fmt"
	"io"
	"sort"
)

// ErrInvalidPassword is returned when an encrypted PDF requires a user password.
var ErrInvalidPassword = errors.New("encrypted PDF: invalid password")

// errStreamLimit is returned when a decoded PDF stream exceeds maxStreamBytes.
var errStreamLimit = errors.New("stream exceeds decoded size limit")

// Reader reads a single PDF document with context cancellation and hard safety
// bounds on memory, recursion, and loop iterations.
type Reader struct {
	ctx          context.Context
	f            io.ReaderAt
	end          int64
	xref         []xref
	trailer      dict
	trailerptr   objptr
	key          []byte
	useAES       bool
	resolveDepth int
	resolving    map[objptr]bool
}

type xref struct {
	ptr      objptr
	inStream bool
	stream   objptr
	offset   int64
}

// NewReaderContext opens a PDF from f (total size bytes) under ctx.
func NewReaderContext(ctx context.Context, f io.ReaderAt, size int64) (r *Reader, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			r = nil
			err = recoverErr(rec)
		}
	}()
	checkCtx(ctx)
	startxref, err := locateStartXRef(ctx, f, size)
	if err != nil {
		return nil, err
	}
	r = &Reader{ctx: ctx, f: f, end: size}
	b := newBuffer(ctx, io.NewSectionReader(r.f, startxref, r.end-startxref), startxref)
	table, trailerptr, trailer, err := readXref(r, b, startxref)
	if err != nil {
		return nil, err
	}
	r.xref = table
	r.trailer = trailer
	r.trailerptr = trailerptr
	if trailer["Encrypt"] != nil {
		if err := r.initEncrypt(""); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func recoverErr(rec any) error {
	if ab, ok := rec.(pdfAbort); ok {
		return ab.err
	}
	if e, ok := rec.(error); ok {
		return e
	}
	return fmt.Errorf("malformed PDF: %v", rec)
}

func locateStartXRef(ctx context.Context, f io.ReaderAt, size int64) (int64, error) {
	if size < 10 {
		return 0, errors.New("not a PDF file: too small")
	}
	var hdr [10]byte
	if _, err := f.ReadAt(hdr[:], 0); err != nil && !errors.Is(err, io.EOF) {
		return 0, fmt.Errorf("not a PDF file: %w", err)
	}
	if !validPDFHeader(hdr[:]) {
		return 0, errors.New("not a PDF file: invalid header")
	}
	endChunk := min(size, int64(100))
	buf := make([]byte, endChunk)
	if _, err := f.ReadAt(buf, size-endChunk); err != nil && !errors.Is(err, io.EOF) {
		return 0, fmt.Errorf("not a PDF file: %w", err)
	}
	buf = bytes.TrimRight(buf, "\r\n\t ")
	if !bytes.HasSuffix(buf, []byte("%%EOF")) {
		return 0, errors.New("not a PDF file: missing %%EOF")
	}
	i := findLastLine(buf, "startxref")
	if i < 0 {
		return 0, errors.New("malformed PDF file: missing final startxref")
	}
	pos := size - endChunk + int64(i)
	b := newBuffer(ctx, io.NewSectionReader(f, pos, size-pos), pos)
	if b.readToken() != keyword("startxref") {
		return 0, errors.New("malformed PDF file: missing startxref")
	}
	startxref, ok := b.readToken().(int64)
	if !ok || startxref < 0 || startxref >= size {
		return 0, errors.New("malformed PDF file: invalid startxref offset")
	}
	return startxref, nil
}

func validPDFHeader(hdr []byte) bool {
	if !bytes.HasPrefix(hdr, []byte("%PDF-")) {
		return false
	}
	maj, dot, minV, eol := hdr[5], hdr[6], hdr[7], hdr[8]
	if dot != '.' || (eol != '\r' && eol != '\n') {
		return false
	}
	return (maj == '1' && minV >= '0' && minV <= '7') || (maj == '2' && minV == '0')
}

// Trailer returns the document's trailer dictionary value.
func (r *Reader) Trailer() Value {
	if r == nil {
		return Value{}
	}
	return Value{r: r, ptr: r.trailerptr, data: r.trailer}
}

func readXref(r *Reader, b *buffer, startOff int64) ([]xref, objptr, dict, error) {
	tok := b.readToken()
	if tok == keyword("xref") {
		return readXrefTable(r, b, startOff)
	}
	if _, ok := tok.(int64); ok {
		b.unreadToken(tok)
		return readXrefStream(r, b, startOff)
	}
	return nil, objptr{}, nil, fmt.Errorf("malformed PDF: cross-reference table not found: %v", tok)
}

func readXrefStream(r *Reader, b *buffer, startOff int64) ([]xref, objptr, dict, error) {
	strmptr, strm, err := readXrefStreamObj(b)
	if err != nil {
		return nil, objptr{}, nil, err
	}
	size, ok := strm.hdr["Size"].(int64)
	if !ok || size < 0 || size > maxXRefSize {
		return nil, objptr{}, nil, errors.New("malformed PDF: invalid xref stream Size")
	}
	table := make([]xref, size)
	if err := readXrefStreamData(r, strm, table, size); err != nil {
		return nil, objptr{}, nil, fmt.Errorf("malformed PDF: %w", err)
	}
	if err := readPrevXrefStreams(r, strm.hdr["Prev"], startOff, table, size); err != nil {
		return nil, objptr{}, nil, err
	}
	return table, strmptr, strm.hdr, nil
}

func readPrevXrefStreams(r *Reader, prevoff any, startOff int64, table []xref, size int64) error {
	seen := map[int64]bool{startOff: true}
	for hops := 0; prevoff != nil; hops++ {
		checkCtx(r.ctx)
		if hops >= maxXRefHops {
			return errors.New("malformed PDF: xref Prev chain exceeds limit")
		}
		off, ok := prevoff.(int64)
		if !ok || off < 0 || off >= r.end || seen[off] {
			return errors.New("malformed PDF: invalid or cyclic xref Prev offset")
		}
		seen[off] = true
		pb := newBuffer(r.ctx, io.NewSectionReader(r.f, off, r.end-off), off)
		_, prevstrm, err := readXrefStreamObj(pb)
		if err != nil {
			return err
		}
		psize, ok := prevstrm.hdr["Size"].(int64)
		if !ok || psize < 0 || psize > size {
			return errors.New("malformed PDF: invalid xref prev stream Size")
		}
		if err := readXrefStreamData(r, prevstrm, table, psize); err != nil {
			return fmt.Errorf("malformed PDF: reading xref prev stream: %w", err)
		}
		prevoff = prevstrm.hdr["Prev"]
	}
	return nil
}

func readXrefStreamObj(b *buffer) (objptr, stream, error) {
	obj1, err := b.readObject()
	if err != nil {
		return objptr{}, stream{}, err
	}
	obj, ok := obj1.(objdef)
	if !ok {
		return objptr{}, stream{}, errors.New("malformed PDF: xref stream object not found")
	}
	strm, ok := obj.obj.(stream)
	if !ok {
		return objptr{}, stream{}, errors.New("malformed PDF: xref entry is not a stream")
	}
	if strm.hdr["Type"] != name("XRef") {
		return objptr{}, stream{}, errors.New("malformed PDF: xref stream does not have type XRef")
	}
	return obj.ptr, strm, nil
}

func readXrefStreamData(r *Reader, strm stream, table []xref, size int64) error {
	index, err := parseXrefIndex(strm.hdr, size, len(table))
	if err != nil {
		return err
	}
	w, wtotal, err := parseXrefW(strm.hdr)
	if err != nil {
		return err
	}
	v := Value{r: r, data: strm}
	data := v.reader()
	defer func() { _ = data.Close() }()
	buf := make([]byte, wtotal)
	for _, pair := range index {
		for i := int64(0); i < pair.count; i++ {
			checkCtx(r.ctx)
			if _, err := io.ReadFull(data, buf); err != nil {
				return fmt.Errorf("error reading xref stream: %w", err)
			}
			if err := applyXrefStreamEntry(table, int(pair.start+i), buf, w); err != nil {
				return err
			}
		}
	}
	return nil
}

type xrefRange struct {
	start int64
	count int64
}

func parseXrefIndex(hdr dict, size int64, tableLen int) ([]xrefRange, error) {
	raw, _ := hdr["Index"].(array)
	if raw == nil {
		if size > int64(tableLen) {
			return nil, errors.New("xref stream Size exceeds table")
		}
		return []xrefRange{{start: 0, count: size}}, nil
	}
	if len(raw)%2 != 0 {
		return nil, errors.New("invalid Index array")
	}
	out := make([]xrefRange, 0, len(raw)/2)
	var total int64
	for i := 0; i < len(raw); i += 2 {
		start, ok1 := raw[i].(int64)
		count, ok2 := raw[i+1].(int64)
		if !ok1 || !ok2 || start < 0 || count < 0 || start+count > size || start+count > int64(tableLen) {
			return nil, errors.New("xref Index out of bounds")
		}
		total += count
		if total > maxXRefSize {
			return nil, errors.New("xref Index total exceeds limit")
		}
		out = append(out, xrefRange{start: start, count: count})
	}
	return out, nil
}

func parseXrefW(hdr dict) ([3]int, int, error) {
	var w [3]int
	ww, ok := hdr["W"].(array)
	if !ok || len(ww) != 3 {
		return w, 0, errors.New("xref stream missing or invalid W array")
	}
	total := 0
	for i, x := range ww {
		v, ok := x.(int64)
		if !ok || v < 0 || v > maxXRefWidth {
			return w, 0, errors.New("invalid W array width")
		}
		w[i] = int(v)
		total += int(v)
	}
	if total == 0 {
		return w, 0, errors.New("empty W array")
	}
	return w, total, nil
}

func applyXrefStreamEntry(table []xref, x int, buf []byte, w [3]int) error {
	v1 := 1
	if w[0] > 0 {
		v1 = decodeInt(buf[0:w[0]])
	}
	v2 := decodeInt(buf[w[0] : w[0]+w[1]])
	v3 := decodeInt(buf[w[0]+w[1] : w[0]+w[1]+w[2]])
	if table[x].ptr != (objptr{}) {
		return nil
	}
	switch v1 {
	case 0:
		table[x] = xref{ptr: objptr{0, 65535}}
	case 1:
		table[x] = xref{ptr: objptr{uint32(x), uint16(v3)}, offset: int64(v2)}
	case 2:
		table[x] = xref{ptr: objptr{uint32(x), 0}, inStream: true, stream: objptr{uint32(v2), 0}, offset: int64(v3)}
	default:
		return fmt.Errorf("invalid xref stream type %d", v1)
	}
	return nil
}

func decodeInt(b []byte) int {
	x := 0
	for _, c := range b {
		x = x<<8 | int(c)
	}
	return x
}

func readXrefTable(r *Reader, b *buffer, startOff int64) ([]xref, objptr, dict, error) {
	table, trailer, err := readOneXrefTable(r.ctx, b, nil)
	if err != nil {
		return nil, objptr{}, nil, err
	}
	seen := map[int64]bool{startOff: true}
	prevoff := trailer["Prev"]
	for hops := 0; prevoff != nil; hops++ {
		checkCtx(r.ctx)
		if hops >= maxXRefHops {
			return nil, objptr{}, nil, errors.New("malformed PDF: xref Prev chain exceeds limit")
		}
		off, ok := prevoff.(int64)
		if !ok || off < 0 || off >= r.end || seen[off] {
			return nil, objptr{}, nil, errors.New("malformed PDF: invalid or cyclic xref Prev offset")
		}
		seen[off] = true
		pb := newBuffer(r.ctx, io.NewSectionReader(r.f, off, r.end-off), off)
		if pb.readToken() != keyword("xref") {
			return nil, objptr{}, nil, errors.New("malformed PDF: xref Prev does not point to xref")
		}
		var prevTrailer dict
		table, prevTrailer, err = readOneXrefTable(r.ctx, pb, table)
		if err != nil {
			return nil, objptr{}, nil, err
		}
		prevoff = prevTrailer["Prev"]
	}
	size, ok := trailer[name("Size")].(int64)
	if !ok || size < 0 || size > maxXRefSize {
		return nil, objptr{}, nil, errors.New("malformed PDF: invalid trailer /Size entry")
	}
	if size < int64(len(table)) {
		table = table[:size]
	}
	return table, objptr{}, trailer, nil
}

func readOneXrefTable(ctx context.Context, b *buffer, table []xref) ([]xref, dict, error) {
	table, err := readXrefTableData(ctx, b, table)
	if err != nil {
		return nil, nil, fmt.Errorf("malformed PDF: %w", err)
	}
	res, err := b.readObject()
	if err != nil {
		return nil, nil, err
	}
	trailer, ok := res.(dict)
	if !ok {
		return nil, nil, errors.New("malformed PDF: xref table not followed by trailer dictionary")
	}
	return table, trailer, nil
}

func readXrefTableData(ctx context.Context, b *buffer, table []xref) ([]xref, error) {
	total := 0
	for {
		checkCtx(ctx)
		tok := b.readToken()
		if tok == keyword("trailer") {
			return table, nil
		}
		start, ok1 := tok.(int64)
		n, ok2 := b.readToken().(int64)
		if !ok1 || !ok2 || start < 0 || n < 0 || start+n > maxXRefSize {
			return nil, errors.New("malformed or oversized xref table")
		}
		total += int(n)
		if total > maxXRefSize {
			return nil, errors.New("xref table exceeds entry limit")
		}
		need := int(start + n)
		if need > len(table) {
			grown := make([]xref, need)
			copy(grown, table)
			table = grown
		}
		for i := 0; i < int(n); i++ {
			if err := readXrefTableEntry(b, table, int(start)+i); err != nil {
				return nil, err
			}
		}
	}
}

func readXrefTableEntry(b *buffer, table []xref, x int) error {
	off, ok1 := b.readToken().(int64)
	gen, ok2 := b.readToken().(int64)
	alloc, ok3 := b.readToken().(keyword)
	if !ok1 || !ok2 || !ok3 || (alloc != keyword("f") && alloc != keyword("n")) {
		return errors.New("malformed xref table")
	}
	if alloc == "n" && table[x].offset == 0 {
		table[x] = xref{ptr: objptr{uint32(x), uint16(gen)}, offset: off}
	}
	return nil
}

func findLastLine(buf []byte, s string) int {
	bs := []byte(s)
	limit := len(buf)
	for {
		i := bytes.LastIndex(buf[:limit], bs)
		if i <= 0 || i+len(bs) >= len(buf) {
			return -1
		}
		if (buf[i-1] == '\n' || buf[i-1] == '\r') && (buf[i+len(bs)] == '\n' || buf[i+len(bs)] == '\r') {
			return i
		}
		limit = i
	}
}

// Value is a single PDF value (dictionary, array, stream, string, etc.).
type Value struct {
	r    *Reader
	ptr  objptr
	data any
}

// IsNull reports whether v is a null value.
func (v Value) IsNull() bool { return v.data == nil }

// ValueKind specifies the kind of data underlying a Value.
type ValueKind int

// The PDF value kinds.
const (
	Null ValueKind = iota
	Bool
	Integer
	Real
	String
	Name
	Dict
	Array
	Stream
)

// Kind reports the kind of value underlying v.
func (v Value) Kind() ValueKind {
	switch v.data.(type) {
	case bool:
		return Bool
	case int64:
		return Integer
	case float64:
		return Real
	case string:
		return String
	case name:
		return Name
	case dict:
		return Dict
	case array:
		return Array
	case stream:
		return Stream
	default:
		return Null
	}
}

// Int64 returns v's int64 value, or 0 if not an Integer.
func (v Value) Int64() int64 {
	x, _ := v.data.(int64)
	return x
}

// Float64 returns v's float64 value, converting from Integer if necessary.
func (v Value) Float64() float64 {
	if x, ok := v.data.(float64); ok {
		return x
	}
	if x, ok := v.data.(int64); ok {
		return float64(x)
	}
	return 0
}

// RawString returns v's raw string bytes, or "" if not a String.
func (v Value) RawString() string {
	x, _ := v.data.(string)
	return x
}

// Text returns v's string decoded from PDFDocEncoding or UTF-16BE to UTF-8.
func (v Value) Text() string {
	x, ok := v.data.(string)
	if !ok {
		return ""
	}
	if isPDFDocEncoded(x) {
		return pdfDocDecode(x)
	}
	if isUTF16(x) {
		return utf16Decode(x[2:])
	}
	return x
}

// Name returns v's name without its leading slash.
func (v Value) Name() string {
	x, _ := v.data.(name)
	return string(x)
}

// Key returns the dictionary entry for key (or stream header entry).
func (v Value) Key(key string) Value {
	x, ok := v.data.(dict)
	if !ok {
		strm, ok := v.data.(stream)
		if !ok {
			return Value{}
		}
		x = strm.hdr
	}
	if v.r == nil {
		return Value{data: x[name(key)]}
	}
	return v.r.resolve(v.ptr, x[name(key)])
}

func (v Value) keys() []string {
	x, ok := v.data.(dict)
	if !ok {
		strm, ok := v.data.(stream)
		if !ok {
			return nil
		}
		x = strm.hdr
	}
	out := make([]string, 0, len(x))
	for k := range x {
		out = append(out, string(k))
	}
	sort.Strings(out)
	return out
}

// Index returns the i-th element of an Array value.
func (v Value) Index(i int) Value {
	x, ok := v.data.(array)
	if !ok || i < 0 || i >= len(x) {
		return Value{}
	}
	if v.r == nil {
		return Value{data: x[i]}
	}
	return v.r.resolve(v.ptr, x[i])
}

// Len returns the length of an Array value.
func (v Value) Len() int {
	x, ok := v.data.(array)
	if !ok {
		return 0
	}
	return len(x)
}

func (r *Reader) resolve(parent objptr, x any) Value {
	checkCtx(r.ctx)
	if ptr, ok := x.(objptr); ok {
		if r.resolveDepth >= maxResolveDepth {
			abortf("malformed PDF: object resolution depth exceeds limit")
		}
		if r.resolving[ptr] {
			abortf("malformed PDF: cyclic indirect object reference %v", ptr)
		}
		if r.resolving == nil {
			r.resolving = make(map[objptr]bool, 8)
		}
		r.resolving[ptr] = true
		r.resolveDepth++
		defer func() {
			delete(r.resolving, ptr)
			r.resolveDepth--
		}()
		x = r.resolvePtr(parent, ptr)
		parent = ptr
	}
	switch x.(type) {
	case nil, bool, int64, float64, name, dict, array, stream, string:
		return Value{r: r, ptr: parent, data: x}
	default:
		return Value{}
	}
}

func (r *Reader) resolvePtr(parent, ptr objptr) any {
	if ptr.id >= uint32(len(r.xref)) {
		return nil
	}
	entry := r.xref[ptr.id]
	if entry.ptr != ptr || (!entry.inStream && entry.offset == 0) {
		return nil
	}
	if entry.inStream {
		return r.resolveInStream(parent, ptr, entry)
	}
	return r.resolveDirect(ptr, entry)
}

func (r *Reader) resolveDirect(ptr objptr, entry xref) any {
	if entry.offset < 0 || entry.offset >= r.end {
		return nil
	}
	b := newBuffer(r.ctx, io.NewSectionReader(r.f, entry.offset, r.end-entry.offset), entry.offset)
	b.key = r.key
	b.useAES = r.useAES
	obj, err := b.readObject()
	if err != nil {
		return nil
	}
	def, ok := obj.(objdef)
	if !ok || def.ptr != ptr {
		abortf("malformed PDF: indirect object mismatch for %v", ptr)
	}
	return def.obj
}

func (r *Reader) resolveInStream(parent, ptr objptr, entry xref) any {
	strm := r.resolve(parent, entry.stream)
	seen := make(map[objptr]bool, 4)
	for hops := 0; hops < maxExtendsHops; hops++ {
		checkCtx(r.ctx)
		if strm.Kind() != Stream || strm.Key("Type").Name() != "ObjStm" {
			abortf("malformed PDF: expected ObjStm")
		}
		if seen[strm.ptr] {
			abortf("malformed PDF: cyclic ObjStm /Extends chain")
		}
		seen[strm.ptr] = true
		if obj, found := r.findInObjStm(strm, ptr); found {
			return obj
		}
		ext := strm.Key("Extends")
		if ext.Kind() != Stream {
			abortf("malformed PDF: object %v not found in ObjStm", ptr)
		}
		strm = ext
	}
	abortf("malformed PDF: ObjStm /Extends chain exceeds limit")
	return nil
}

func (r *Reader) findInObjStm(strm Value, ptr objptr) (any, bool) {
	n := int(strm.Key("N").Int64())
	first := strm.Key("First").Int64()
	if n < 0 || n > maxObjStmCount || first <= 0 || first > maxStreamBytes {
		abortf("malformed PDF: invalid ObjStm header")
	}
	rd := strm.reader()
	defer func() { _ = rd.Close() }()
	b := newBuffer(r.ctx, rd, 0)
	b.allowEOF = true
	for i := 0; i < n; i++ {
		id, ok1 := b.readToken().(int64)
		off, ok2 := b.readToken().(int64)
		if !ok1 || !ok2 {
			return nil, false
		}
		if id >= 0 && uint32(id) == ptr.id {
			if err := b.seekForward(first + off); err != nil {
				return nil, true
			}
			obj, err := b.readObject()
			if err != nil {
				return nil, true
			}
			return obj, true
		}
	}
	return nil, false
}

type multiCloser struct {
	io.Reader
	closers []io.Closer
}

func (m *multiCloser) Close() error {
	var first error
	for _, c := range m.closers {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

type limitedStreamReader struct {
	ctx       context.Context
	r         io.Reader
	remaining int64
}

func (l *limitedStreamReader) Read(p []byte) (int, error) {
	checkCtx(l.ctx)
	if l.remaining <= 0 {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			return 0, errStreamLimit
		}
		if err != nil {
			return 0, err
		}
		return 0, errStreamLimit
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}

func (v Value) reader() io.ReadCloser {
	x, ok := v.data.(stream)
	if !ok || v.r == nil {
		return io.NopCloser(bytes.NewReader(nil))
	}
	length := v.Key("Length").Int64()
	if length < 0 || x.offset < 0 || x.offset > v.r.end || length > v.r.end-x.offset {
		abortf("malformed PDF: invalid stream length")
	}
	var rd io.Reader = io.NewSectionReader(v.r.f, x.offset, length)
	if v.r.key != nil {
		rd = decryptStream(v.r.key, v.r.useAES, x.ptr, rd)
	}
	var closers []io.Closer
	rd, closers = applyStreamFilters(rd, v.Key("Filter"), v.Key("DecodeParms"), closers)
	return &multiCloser{
		Reader:  &limitedStreamReader{ctx: v.r.ctx, r: rd, remaining: maxStreamBytes},
		closers: closers,
	}
}

func applyStreamFilters(rd io.Reader, filter, param Value, closers []io.Closer) (io.Reader, []io.Closer) {
	switch filter.Kind() {
	case Null:
		return rd, closers
	case Name:
		return applyFilter(rd, filter.Name(), param, closers)
	case Array:
		if filter.Len() > 8 {
			abortf("unsupported PDF: too many stream filters")
		}
		for i := 0; i < filter.Len(); i++ {
			rd, closers = applyFilter(rd, filter.Index(i).Name(), param.Index(i), closers)
		}
		return rd, closers
	default:
		abortf("unsupported PDF filter")
		return nil, closers
	}
}

func applyFilter(rd io.Reader, filterName string, param Value, closers []io.Closer) (io.Reader, []io.Closer) {
	switch filterName {
	case "FlateDecode":
		zr, err := zlib.NewReader(rd)
		if err != nil {
			abortf("malformed PDF flate stream: %v", err)
		}
		closers = append(closers, zr)
		pred := param.Key("Predictor")
		if pred.Kind() == Null {
			return zr, closers
		}
		if pred.Kind() != Integer || pred.Int64() != 12 {
			abortf("unsupported FlateDecode predictor")
		}
		cols := param.Key("Columns").Int64()
		if cols < 0 || cols > maxPNGColumns {
			abortf("malformed PDF: PNG predictor columns out of bounds")
		}
		return &pngUpReader{r: zr, hist: make([]byte, 1+cols), tmp: make([]byte, 1+cols)}, closers
	case "ASCII85Decode":
		if len(param.keys()) > 0 {
			abortf("unsupported DecodeParms for ASCII85Decode")
		}
		return ascii85.NewDecoder(newAlphaReader(rd)), closers
	default:
		abortf("unsupported stream filter %q", filterName)
		return nil, closers
	}
}

type pngUpReader struct {
	r    io.Reader
	hist []byte
	tmp  []byte
	pend []byte
}

func (r *pngUpReader) Read(b []byte) (int, error) {
	n := 0
	for len(b) > 0 {
		if len(r.pend) > 0 {
			m := copy(b, r.pend)
			n += m
			b = b[m:]
			r.pend = r.pend[m:]
			continue
		}
		if _, err := io.ReadFull(r.r, r.tmp); err != nil {
			return n, err
		}
		if r.tmp[0] != 2 {
			return n, errors.New("malformed PNG-Up encoding")
		}
		for i, v := range r.tmp {
			r.hist[i] += v
		}
		r.pend = r.hist[1:]
	}
	return n, nil
}

var passwordPad = []byte{
	0x28, 0xBF, 0x4E, 0x5E, 0x4E, 0x75, 0x8A, 0x41, 0x64, 0x00, 0x4E, 0x56, 0xFF, 0xFA, 0x01, 0x08,
	0x2E, 0x2E, 0x00, 0xB6, 0xD0, 0x68, 0x3E, 0x80, 0x2F, 0x0C, 0xA9, 0xFE, 0x64, 0x53, 0x69, 0x7A,
}

type encryptParams struct {
	keyBits int64
	version int64
	rev     int64
	o, u    string
	id      []byte
	perm    uint32
}

func (r *Reader) initEncrypt(password string) error {
	p, err := r.parseEncryptParams()
	if err != nil {
		return err
	}
	key := deriveEncryptKey(password, p)
	if !verifyUserPassword(key, p) {
		return ErrInvalidPassword
	}
	r.key = key
	r.useAES = p.version == 4
	return nil
}

func (r *Reader) parseEncryptParams() (encryptParams, error) {
	encrypt, _ := r.resolve(objptr{}, r.trailer["Encrypt"]).data.(dict)
	if encrypt["Filter"] != name("Standard") {
		return encryptParams{}, errors.New("unsupported PDF encryption filter")
	}
	n, _ := encrypt["Length"].(int64)
	if n == 0 {
		n = 40
	}
	if n%8 != 0 || n > 128 || n < 40 {
		return encryptParams{}, fmt.Errorf("malformed PDF: %d-bit encryption key", n)
	}
	v, _ := encrypt["V"].(int64)
	if v != 1 && v != 2 && (v != 4 || !okayV4(encrypt)) {
		return encryptParams{}, fmt.Errorf("unsupported PDF encryption version V=%d", v)
	}
	rev, _ := encrypt["R"].(int64)
	if rev < 2 || rev > 4 {
		return encryptParams{}, fmt.Errorf("unsupported PDF encryption revision R=%d", rev)
	}
	id, err := trailerDocID(r.trailer)
	if err != nil {
		return encryptParams{}, err
	}
	o, _ := encrypt["O"].(string)
	u, _ := encrypt["U"].(string)
	if len(o) != 32 || len(u) != 32 {
		return encryptParams{}, errors.New("malformed PDF: missing O/U encryption parameters")
	}
	perm, _ := encrypt["P"].(int64)
	return encryptParams{keyBits: n, version: v, rev: rev, o: o, u: u, id: id, perm: uint32(perm)}, nil
}

func trailerDocID(trailer dict) ([]byte, error) {
	ids, ok := trailer["ID"].(array)
	if !ok || len(ids) < 1 {
		return nil, errors.New("malformed PDF: missing ID in trailer")
	}
	idstr, ok := ids[0].(string)
	if !ok {
		return nil, errors.New("malformed PDF: missing ID in trailer")
	}
	return []byte(idstr), nil
}

func deriveEncryptKey(password string, p encryptParams) []byte {
	pw := []byte(password)
	h := md5.New()
	if len(pw) >= 32 {
		h.Write(pw[:32])
	} else {
		h.Write(pw)
		h.Write(passwordPad[:32-len(pw)])
	}
	h.Write([]byte(p.o))
	h.Write([]byte{byte(p.perm), byte(p.perm >> 8), byte(p.perm >> 16), byte(p.perm >> 24)})
	h.Write(p.id)
	key := h.Sum(nil)
	if p.rev >= 3 {
		for range 50 {
			h.Reset()
			h.Write(key[:p.keyBits/8])
			key = h.Sum(key[:0])
		}
		return key[:p.keyBits/8]
	}
	return key[:40/8]
}

func verifyUserPassword(key []byte, p encryptParams) bool {
	c, err := rc4.NewCipher(key)
	if err != nil {
		return false
	}
	if p.rev == 2 {
		u := make([]byte, 32)
		copy(u, passwordPad)
		c.XORKeyStream(u, u)
		return bytes.HasPrefix([]byte(p.u), u)
	}
	h := md5.New()
	h.Write(passwordPad)
	h.Write(p.id)
	u := h.Sum(nil)
	c.XORKeyStream(u, u)
	for i := 1; i <= 19; i++ {
		key1 := make([]byte, len(key))
		for j, b := range key {
			key1[j] = b ^ byte(i)
		}
		c, _ = rc4.NewCipher(key1)
		c.XORKeyStream(u, u)
	}
	return bytes.HasPrefix([]byte(p.u), u)
}

func okayV4(encrypt dict) bool {
	cf, ok := encrypt["CF"].(dict)
	if !ok {
		return false
	}
	stmf, ok1 := encrypt["StmF"].(name)
	strf, ok2 := encrypt["StrF"].(name)
	if !ok1 || !ok2 || stmf != strf {
		return false
	}
	cfparam, ok := cf[stmf].(dict)
	if !ok {
		return false
	}
	if cfparam["AuthEvent"] != nil && cfparam["AuthEvent"] != name("DocOpen") {
		return false
	}
	if cfparam["Length"] != nil && cfparam["Length"] != int64(16) {
		return false
	}
	return cfparam["CFM"] == name("AESV2")
}

func cryptKey(key []byte, useAES bool, ptr objptr) []byte {
	h := md5.New()
	h.Write(key)
	h.Write([]byte{byte(ptr.id), byte(ptr.id >> 8), byte(ptr.id >> 16), byte(ptr.gen), byte(ptr.gen >> 8)})
	if useAES {
		h.Write([]byte("sAlT"))
	}
	return h.Sum(nil)
}

func decryptString(key []byte, useAES bool, ptr objptr, x string) string {
	key = cryptKey(key, useAES, ptr)
	if useAES {
		abortf("unsupported PDF: AES string decryption not implemented")
	}
	c, _ := rc4.NewCipher(key)
	data := []byte(x)
	c.XORKeyStream(data, data)
	return string(data)
}

func decryptStream(key []byte, useAES bool, ptr objptr, rd io.Reader) io.Reader {
	key = cryptKey(key, useAES, ptr)
	if useAES {
		cb, err := aes.NewCipher(key)
		if err != nil {
			abortf("AES cipher: %v", err)
		}
		iv := make([]byte, 16)
		if _, err := io.ReadFull(rd, iv); err != nil {
			abortf("malformed AES stream: %v", err)
		}
		return &cbcReader{cbc: cipher.NewCBCDecrypter(cb, iv), rd: rd, buf: make([]byte, 16)}
	}
	c, _ := rc4.NewCipher(key)
	return &cipher.StreamReader{S: c, R: rd}
}

type cbcReader struct {
	cbc  cipher.BlockMode
	rd   io.Reader
	buf  []byte
	pend []byte
}

func (r *cbcReader) Read(b []byte) (int, error) {
	if len(r.pend) == 0 {
		if _, err := io.ReadFull(r.rd, r.buf); err != nil {
			return 0, err
		}
		r.cbc.CryptBlocks(r.buf, r.buf)
		r.pend = r.buf
	}
	n := copy(b, r.pend)
	r.pend = r.pend[n:]
	return n, nil
}
