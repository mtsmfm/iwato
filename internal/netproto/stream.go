package netproto

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
)

// maxChunk is the most a Stream sends at once.
const maxChunk = 1 << 20

// Stream carries a connection's bytes so that the end of one side differs from
// a break: a socket that closes looks the same either way. Each chunk is its
// big-endian uint32 length and its bytes, and an empty one is the end. The
// socket closes once both sides have ended, or before then to cut.
type Stream struct {
	net.Conn
	r    *bufio.Reader
	left uint32 // of the current chunk
	done bool   // the other side has ended
	cut  bool
	werr error // of a Write, which may have left a chunk unfinished
}

// NewStream carries a connection over c after its Reply.
func NewStream(c net.Conn) *Stream {
	return &Stream{Conn: c, r: bufio.NewReaderSize(c, 64<<10)}
}

// Read returns io.EOF at the other side's end and io.ErrUnexpectedEOF when it
// was cut.
func (s *Stream) Read(p []byte) (int, error) {
	n, err := s.read(p)
	s.cut = err != nil && err != io.EOF
	return n, err
}

// Cut tells, after Read failed, that the other side left without an end.
func (s *Stream) Cut() bool { return s.cut }

func (s *Stream) read(p []byte) (int, error) {
	if s.done {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if s.left == 0 {
		var head [4]byte
		if _, err := io.ReadFull(s.r, head[:]); err != nil {
			return 0, broken(err)
		}
		if s.left = binary.BigEndian.Uint32(head[:]); s.left == 0 {
			s.done = true
			return 0, io.EOF
		}
	}
	n, err := s.r.Read(p[:min(len(p), int(min(s.left, maxChunk)))])
	s.left -= uint32(n)
	return n, broken(err)
}

func broken(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

func (s *Stream) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		chunk := p[:min(len(p), maxChunk)]
		n, err := (&net.Buffers{binary.BigEndian.AppendUint32(nil, uint32(len(chunk))), chunk}).WriteTo(s.Conn)
		written += max(0, int(n)-4)
		if err != nil {
			s.werr = err
			return written, err
		}
		p = p[len(chunk):]
	}
	return written, nil
}

// CloseWrite ends this side, unless a Write failed.
func (s *Stream) CloseWrite() error {
	if s.werr != nil {
		return s.werr
	}
	_, err := s.Conn.Write(make([]byte, 4))
	return err
}

// WaitClosed returns once the other side has closed the socket. It is for
// after Read returned io.EOF.
func (s *Stream) WaitClosed() { _, _ = s.r.ReadByte() }
