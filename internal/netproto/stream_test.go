package netproto

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
)

func TestStream(t *testing.T) {
	a, b := net.Pipe()
	in, out := NewStream(a), NewStream(b)
	sent := bytes.Repeat([]byte("0123456789"), maxChunk/4) // several chunks
	go func() {
		_, _ = in.Write(sent)
		_, _ = in.Write(nil) // not an end
		_, _ = in.Write([]byte("x"))
		_ = in.CloseWrite()
	}()
	if got, err := io.ReadAll(out); err != nil || !bytes.Equal(got, append(sent, 'x')) {
		t.Errorf("%d bytes, %v", len(got), err)
	}
	go func() { // the other way still works
		_, _ = out.Write([]byte("answer"))
		out.Close()
	}()
	if got, err := io.ReadAll(in); string(got) != "answer" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a cut after %q reads as %v", got, err)
	}

	a, b = net.Pipe()
	go func() {
		_, _ = a.Write([]byte{0, 0, 0, 9, 'x'})
		a.Close()
	}()
	if got, err := io.ReadAll(NewStream(b)); string(got) != "x" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a cut chunk reads as %q %v", got, err)
	}
}
