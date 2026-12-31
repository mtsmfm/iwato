package worker

import (
	"cmp"
	"syscall"

	"golang.org/x/sys/unix"
)

// ShortQueue is the Control of the tunnel's sockets, inherited by those a
// listener accepts. A transfer over a slow line would otherwise fill the
// kernel's buffer, and the lease's renewal wait behind megabytes.
func ShortQueue(_, _ string, c syscall.RawConn) error {
	var err error
	return cmp.Or(c.Control(func(fd uintptr) {
		err = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_NOTSENT_LOWAT, 64<<10)
	}), err)
}
