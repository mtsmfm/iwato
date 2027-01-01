//go:build linux

package sandboxinit

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The isolation of a worker in a rented container, which has a network and
// cannot be given another (ADR 0053): every IPv4 and IPv6 socket of its
// programs is made by another process, of another user, and bound to the
// loopback device. Only CAP_NET_RAW takes that binding off.

// The kernel's structures for a filter's listener.
type (
	seccompNotif struct {
		ID         uint64
		PID, Flags uint32
		NR         int32
		Arch       uint32
		IP         uint64
		Args       [6]uint64
	}
	seccompAnswer struct {
		ID           uint64
		Value        int64
		Error, Flags int32
	}
	seccompAddFD struct {
		ID                         uint64
		Flags, From, To, FileFlags uint32
	}
)

// guardSockets has whoever holds the other end of the Unix socket to decide on
// each IPv4 or IPv6 socket this thread, and what it execs, asks for. Other
// families but Unix's are refused, and so are TCP Fast Open and TCP_ULP. It comes after restrictCalls, which refuses
// other ABIs and io_uring.
func guardSockets(to int) error {
	const (
		load   = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		eq     = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		ret    = unix.BPF_RET | unix.BPF_K
		refuse = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
	)
	f := []unix.SockFilter{
		{Code: load, K: 0}, // the call's number
	}
	for _, c := range []struct{ call, flags uint32 }{{unix.SYS_SENDTO, 3}, {unix.SYS_SENDMSG, 2}, {unix.SYS_SENDMMSG, 3}} {
		f = append(f, // it connects as well, unseen by avoidPorts
			unix.SockFilter{Code: eq, Jf: 4, K: c.call},
			unix.SockFilter{Code: load, K: 16 + 8*c.flags},
			unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K, Jf: 1, K: unix.MSG_FASTOPEN},
			unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EOPNOTSUPP)},
			unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW})
	}
	f = append(f, []unix.SockFilter{
		// TCP_ULP "smc" puts another socket in this one's place, without its device.
		{Code: eq, Jf: 6, K: uint32(unix.SYS_SETSOCKOPT)},
		{Code: load, K: 24}, // the level
		{Code: eq, Jf: 3, K: unix.IPPROTO_TCP},
		{Code: load, K: 32}, // the option
		{Code: eq, Jf: 1, K: unix.TCP_ULP},
		{Code: ret, K: refuse},
		{Code: ret, K: unix.SECCOMP_RET_ALLOW},
		{Code: eq, Jt: 1, K: uint32(unix.SYS_SOCKET)},
		{Code: ret, K: unix.SECCOMP_RET_ALLOW},
		{Code: load, K: 16}, // the family
		{Code: eq, Jf: 1, K: unix.AF_UNIX},
		{Code: ret, K: unix.SECCOMP_RET_ALLOW},
		{Code: eq, Jt: 1, K: unix.AF_INET},
		{Code: eq, Jf: 1, K: unix.AF_INET6},
		{Code: ret, K: unix.SECCOMP_RET_USER_NOTIF},
		{Code: ret, K: refuse},
	}...)
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	listener, _, e := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_NEW_LISTENER, uintptr(unsafe.Pointer(&prog)))
	if e != 0 {
		return fmt.Errorf("seccomp's listener: %w", e)
	}
	defer unix.Close(int(listener))
	return unix.Sendmsg(to, []byte{1}, unix.UnixRights(int(listener)), nil, 0)
}

// takeListener receives what guardSockets sends.
func takeListener(from int) (int, error) {
	oob := make([]byte, unix.CmsgSpace(4))
	var n int
	var err error
	for {
		if _, n, _, _, err = unix.Recvmsg(from, make([]byte, 1), oob, unix.MSG_CMSG_CLOEXEC); !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		return 0, err
	}
	if msgs, err := unix.ParseSocketControlMessage(oob[:n]); err == nil && len(msgs) == 1 {
		if fds, err := unix.ParseUnixRights(&msgs[0]); err == nil && len(fds) == 1 {
			return fds[0], nil
		}
	}
	return 0, errors.New("the isolation did not start")
}

// giveSockets answers a listener. While nobody does, no socket can be made.
func giveSockets(listener int) error {
	for {
		var q seccompNotif
		_, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(listener), unix.SECCOMP_IOCTL_NOTIF_RECV, uintptr(unsafe.Pointer(&q)))
		if e == unix.EINTR || e == unix.ENOENT { // the program was interrupted, and asks again
			continue
		}
		if e != 0 {
			return fmt.Errorf("seccomp's listener: %w", e)
		}
		s, err := loopbackSocket(int(q.Args[0]), int(int32(q.Args[1])), int(int32(q.Args[2])))
		if err == nil {
			a := seccompAddFD{ID: q.ID, Flags: unix.SECCOMP_ADDFD_FLAG_SEND, From: uint32(s), FileFlags: uint32(q.Args[1]) & unix.SOCK_CLOEXEC}
			_, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(listener), unix.SECCOMP_IOCTL_NOTIF_ADDFD, uintptr(unsafe.Pointer(&a)))
			unix.Close(s)
			if e == 0 || e == unix.ENOENT {
				continue
			}
			err = e // it has too many files open
		}
		var no unix.Errno
		if !errors.As(err, &no) {
			no = unix.EPERM
		}
		a := seccompAnswer{ID: q.ID, Error: -int32(no)}
		_, _, _ = unix.Syscall(unix.SYS_IOCTL, uintptr(listener), unix.SECCOMP_IOCTL_NOTIF_SEND, uintptr(unsafe.Pointer(&a)))
	}
}

// loopbackSocket makes a TCP socket that reaches, and is reached by, the
// loopback only. No UDP: IP_PKTINFO chooses another device for each packet.
func loopbackSocket(family, kind, protocol int) (int, error) {
	if kind&^(unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK) != unix.SOCK_STREAM || protocol != 0 && protocol != unix.IPPROTO_TCP {
		return 0, unix.EPERM
	}
	s, err := unix.Socket(family, kind|unix.SOCK_CLOEXEC, unix.IPPROTO_TCP)
	if err != nil {
		return 0, err
	}
	if err := unix.SetsockoptString(s, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, "lo"); err != nil {
		unix.Close(s)
		return 0, unix.EPERM
	}
	return s, nil
}

// checkGuarded makes sure that this process's sockets are such ones. outside
// are addresses that must not answer: those that did without the isolation, and
// the container's other listeners.
func checkGuarded(outside []string) error {
	for _, family := range []int{unix.AF_INET, unix.AF_INET6} {
		s, err := unix.Socket(family, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if family == unix.AF_INET6 && errors.Is(err, unix.EAFNOSUPPORT) {
			continue
		}
		if err != nil {
			return fmt.Errorf("the isolation gives no socket: %w", err)
		}
		device, err := unix.GetsockoptString(s, unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
		off := unix.SetsockoptString(s, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, "")
		unix.Close(s)
		if err != nil || device != "lo" || !errors.Is(off, unix.EPERM) {
			return fmt.Errorf("the isolation is not in place: device %q (%v), taking it off: %v", device, err, off)
		}
	}
	for _, q := range [][3]int{{unix.AF_INET, unix.SOCK_DGRAM, 0}, {unix.AF_INET6, unix.SOCK_DGRAM, 0}, {unix.AF_INET, unix.SOCK_RAW, unix.IPPROTO_ICMP}, {unix.AF_INET, unix.SOCK_STREAM, unix.IPPROTO_MPTCP},
		{unix.AF_NETLINK, unix.SOCK_RAW, 0}, {unix.AF_PACKET, unix.SOCK_RAW, 0}, {unix.AF_VSOCK, unix.SOCK_STREAM, 0}} {
		if s, err := unix.Socket(q[0], q[1], q[2]); err == nil {
			unix.Close(s)
			return fmt.Errorf("the isolation is not in place: a socket of family %d and kind %d was given", q[0], q[1])
		}
	}
	s, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("the isolation gives no socket: %w", err)
	}
	err = unix.SetsockoptString(s, unix.IPPROTO_TCP, unix.TCP_ULP, "smc")
	unix.Close(s)
	if !errors.Is(err, unix.EPERM) {
		return fmt.Errorf("the isolation is not in place: TCP_ULP: %v", err)
	}
	if got := reachable(outside); len(got) > 0 {
		return fmt.Errorf("the isolation is not in place: %s answers", got[0])
	}
	return nil
}
