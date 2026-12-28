package netproto

import (
	"errors"
	"io"
	"net"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// TCP is the copied bytes of a TCP connection whose Read tells a break from an
// end also when a Write at the same time got the error: the kernel reports a
// reset once, and an end after that.
type TCP struct {
	c  *net.TCPConn
	mu sync.Mutex // held while writing
	// broken is a Write's error that says the peer had not ended: EPIPE comes
	// when it had.
	broken error
}

func NewTCP(c *net.TCPConn) *TCP { return &TCP{c: c} }

func (t *TCP) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n, err := t.c.Write(p)
	if err != nil && !errors.Is(err, syscall.EPIPE) {
		t.broken = err
	}
	return n, err
}

func (t *TCP) Read(p []byte) (int, error) {
	n, err := t.c.Read(p)
	if err == io.EOF && t.closed() {
		// A Write under way returns at once on a closed connection.
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.broken != nil {
			return n, io.ErrUnexpectedEOF
		}
	}
	return n, err
}

// closed tells whether the connection is over both ways, as after a reset.
func (t *TCP) closed() bool {
	raw, err := t.c.SyscallConn()
	if err != nil {
		return true
	}
	closed := true
	_ = raw.Control(func(fd uintptr) {
		if i, err := unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO); err == nil {
			closed = i.State == unix.BPF_TCP_CLOSE
		}
	})
	return closed
}
