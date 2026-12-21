package proxy

import (
	"bytes"
	"io"
	"testing"
	"testing/iotest"
)

type shortWriter struct {
	bytes.Buffer
	limit int
}

func (w *shortWriter) Write(p []byte) (int, error) {
	return w.Buffer.Write(p[:min(w.limit, len(p))])
}

func TestForward(t *testing.T) {
	input := bytes.Repeat([]byte("a\x00b\r\n"), 30000)
	dst := &shortWriter{limit: 13}
	src := iotest.DataErrReader(bytes.NewReader(input))
	if err := forward(dst, src, nil); err != nil || !bytes.Equal(input, dst.Bytes()) {
		t.Fatalf("forwarded %d of %d bytes, error %v", dst.Len(), len(input), err)
	}
	dst.limit = 0
	if err := forward(dst, bytes.NewReader(input), nil); err != io.ErrShortWrite {
		t.Fatalf("stalled writer returned %v", err)
	}
}

// Each read returns one complete response without an allocation by the source.
type responses int

func (r *responses) Read(p []byte) (int, error) {
	if *r == 0 {
		return 0, io.EOF
	}
	*r--
	return copy(p, "bestmove e2e4\n"), nil
}

func BenchmarkForward(b *testing.B) {
	src := responses(b.N)
	b.ReportAllocs()
	if err := forward(io.Discard, &src, nil); err != nil {
		b.Fatal(err)
	}
}
