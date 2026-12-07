package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestResolveGuardsCyclicIndirectReferences(t *testing.T) {
	// Self-referencing ObjStm /Length (obj 5 stored inside ObjStm 2 itself).
	var selfBuf bytes.Buffer
	selfBuf.WriteString("%PDF-1.5\n")
	off1 := selfBuf.Len()
	selfBuf.WriteString("1 0 obj\n<< /Type /Catalog /Pages 3 0 R >>\nendobj\n")
	off2 := selfBuf.Len()
	fmt.Fprintf(&selfBuf, "2 0 obj\n<< /Type /ObjStm /N 2 /First 9 /Length 5 0 R >>\nstream\n3 0 5 5 << >> 14\nendstream\nendobj\n")
	off4 := selfBuf.Len()
	xrefSelf := []byte{
		0, 0, 0, 0,
		1, byte(off1 >> 8), byte(off1), 0,
		1, byte(off2 >> 8), byte(off2), 0,
		2, 0, 2, 0,
		1, byte(off4 >> 8), byte(off4), 0,
		2, 0, 2, 1,
	}
	fmt.Fprintf(&selfBuf, "4 0 obj\n<< /Type /XRef /Size 6 /Root 1 0 R /W [1 2 1] /Length %d >>\nstream\n%s\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n",
		len(xrefSelf), string(xrefSelf), off4)

	r, err := NewReaderContext(context.Background(), bytes.NewReader(selfBuf.Bytes()), int64(selfBuf.Len()))
	if err != nil {
		t.Fatalf("NewReaderContext failed: %v", err)
	}
	if _, err := r.CollectPages(10); err == nil || !strings.Contains(err.Error(), "cyclic indirect object reference") {
		t.Fatalf("self-length cycle err = %v, want cyclic indirect object reference", err)
	}
}

func TestXRefIndexBoundsRejected(t *testing.T) {
	entry := []byte{1, 0, 10, 0}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.5\n")
	off := buf.Len()
	fmt.Fprintf(&buf, "1 0 obj\n<< /Type /XRef /Size 3 /Index [200000000 1] /W [1 2 1] /Length %d >>\nstream\n%s\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n",
		len(entry), string(entry), off)
	if _, err := NewReaderContext(context.Background(), bytes.NewReader(buf.Bytes()), int64(buf.Len())); err == nil || !strings.Contains(err.Error(), "xref Index out of bounds") {
		t.Fatalf("huge Index err = %v, want xref Index out of bounds", err)
	}
}

func TestNewReaderRespectsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	raw := []byte("%PDF-1.4\n%%EOF\n")
	if _, err := NewReaderContext(ctx, bytes.NewReader(raw), int64(len(raw))); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ctx err = %v, want context.Canceled", err)
	}
}
