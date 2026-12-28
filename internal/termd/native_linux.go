package termd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Options are the native runtime's (ADR 0052).
type Options struct {
	// PeerUID is the only user served: the bridge's, never the workload's.
	PeerUID int
	// SFTP is the command that serves SFTP on its stdin and stdout.
	SFTP []string
	// EnvFile is where EnvScript goes, in a directory of the user's own.
	EnvFile string
	// Environ is what terminals and the SFTP server start with.
	Environ []string
	// ReservedPorts are the runtime's own, never dialed.
	ReservedPorts []uint16
}

// Bounds, so that streams cannot take the descriptors the terminals need.
const (
	maxSFTP     = 16
	maxForwards = 512
	// goneCheck is how often a forward looks whether its client is gone, and
	// goneGrace how long what it sent last has to reach the port.
	goneCheck = 5 * time.Second
	goneGrace = 30 * time.Second
)

// ServeListener runs the daemon on a socket that root bound and listens on
// (the workload can neither replace it nor connect to it) until ctx ends,
// which ends its terminals and streams.
func ServeListener(ctx context.Context, ln *net.UnixListener, o Options) error {
	if o.PeerUID <= 0 {
		return fmt.Errorf("invalid peer uid %d", o.PeerUID)
	}
	if len(o.SFTP) == 0 || !filepath.IsAbs(o.EnvFile) {
		return errors.New("the SFTP command and the env file are required")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := newDaemon(append(slices.Clone(Capabilities), CapSFTPStream, CapForward, CapEnv))
	d.native = &native{ctx: ctx, o: o, sftp: make(chan struct{}, maxSFTP), forwards: make(chan struct{}, maxForwards)}
	d.listen(ctx, ln, o.PeerUID)
	return nil
}

// DialSocket connects to the daemon's socket at path, which owner must listen
// on (root, for ServeListener's).
func DialSocket(path string, owner int) (*net.UnixConn, error) {
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if !peerIs(c, owner) {
		c.Close()
		return nil, errors.New("the terminal daemon's socket is another user's")
	}
	return c, nil
}

// native is what ServeListener's daemon serves besides terminals.
type native struct {
	ctx            context.Context
	o              Options
	sftp, forwards chan struct{} // one entry each while it runs
	mu             sync.Mutex
	env            Env
}

func (n *native) environ(own []string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append(n.env.environ(n.o.Environ), own...)
}

// serve answers one request and closes c when its stream has ended.
func (n *native) serve(c *net.UnixConn, r *bufio.Reader, kind byte, p []byte) {
	defer c.Close()
	var e *Error
	switch kind {
	case KindSFTP:
		e = n.serveSFTP(c, r)
	case KindDial:
		var d Forward
		if json.Unmarshal(p, &d) != nil {
			e = &Error{ErrInvalid, "invalid dial request"}
		} else {
			e = n.forward(c, r, d.Port)
		}
	case KindEnv:
		var env Env
		if err := json.Unmarshal(p, &env); err != nil {
			e = &Error{ErrInvalid, "invalid env request"}
		} else if err := env.check(); err != nil {
			e = &Error{ErrInvalid, err.Error()}
		} else if err := n.setEnv(env); err != nil {
			e = &Error{ErrUnavailable, err.Error()}
		} else {
			_ = WriteMessage(c, KindReady, nil)
		}
	}
	if e != nil {
		_ = WriteJSON(c, KindError, e)
	}
}

// setEnv writes the env file, then has new terminals use env.
func (n *native) setEnv(env Env) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	f, err := os.CreateTemp(filepath.Dir(n.o.EnvFile), ".env-*") // 0600
	if err != nil {
		return err
	}
	_, err = f.WriteString(EnvScript(env))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), n.o.EnvFile)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	n.env = env
	return nil
}

// serveSFTP hands the connection to a process of its own, so that a fault
// there leaves the terminals alone.
func (n *native) serveSFTP(c *net.UnixConn, r *bufio.Reader) *Error {
	if r.Buffered() > 0 { // the process would not see it
		return &Error{ErrInvalid, "data before the answer"}
	}
	select {
	case n.sftp <- struct{}{}:
		defer func() { <-n.sftp }()
	default:
		return &Error{ErrLimit, fmt.Sprintf("at most %d SFTP connections", maxSFTP)}
	}
	f, err := c.File()
	if err != nil {
		return &Error{ErrStart, err.Error()}
	}
	cmd := exec.CommandContext(n.ctx, n.o.SFTP[0], n.o.SFTP[1:]...)
	cmd.Env, cmd.Dir = n.o.Environ, "/"
	cmd.Stdin, cmd.Stdout = f, f
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	f.Close()
	if err != nil {
		return &Error{ErrStart, err.Error()}
	}
	_ = WriteMessage(c, KindReady, nil)
	c.Close() // the process has its own copy: its end is the client's EOF
	_ = cmd.Wait()
	return nil
}

// forward connects c to a port of the sandbox's loopback.
func (n *native) forward(c *net.UnixConn, r *bufio.Reader, port uint16) *Error {
	if port == 0 || slices.Contains(n.o.ReservedPorts, port) {
		return &Error{ErrRefused, fmt.Sprintf("port %d is reserved", port)}
	}
	select {
	case n.forwards <- struct{}{}:
		defer func() { <-n.forwards }()
	default:
		return &Error{ErrLimit, fmt.Sprintf("at most %d connections", maxForwards)}
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	var up net.Conn
	var err error
	for _, host := range []string{"127.0.0.1", "::1"} { // Node's localhost may be only ::1
		if up, err = dialer.DialContext(n.ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port)))); err == nil {
			break
		}
	}
	if err != nil {
		return &Error{ErrRefused, fmt.Sprintf("nothing answers on port %d", port)}
	}
	defer up.Close()
	defer context.AfterFunc(n.ctx, func() { up.Close(); c.Close() })()
	if WriteMessage(c, KindReady, nil) != nil {
		return nil
	}
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		tick := time.NewTicker(goneCheck)
		defer tick.Stop()
		for {
			select {
			case <-ended:
				return
			case <-tick.C:
				if HungUp(c) {
					_ = up.SetDeadline(time.Now().Add(goneGrace))
					return
				}
			}
		}
	}()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_, _ = io.Copy(up, r)
		_ = up.(*net.TCPConn).CloseWrite()
	}()
	_, err = io.Copy(c, up)
	if err != nil {
		return nil
	}
	_ = c.CloseWrite()
	<-sent
	return nil
}

// HungUp tells whether the peer closed the connection, not only its writing
// side: a read cannot tell them apart, nor see either while data waits.
func HungUp(c *net.UnixConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return true
	}
	gone := false
	err = raw.Control(func(fd uintptr) {
		p := []unix.PollFd{{Fd: int32(fd)}}
		_, _ = unix.Poll(p, 0)
		gone = p[0].Revents&unix.POLLHUP != 0
	})
	return gone || err != nil
}
