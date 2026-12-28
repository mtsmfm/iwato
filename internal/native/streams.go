package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/pkg/sftp"

	"iwato/internal/hostterm"
	"iwato/internal/mux"
	"iwato/internal/termd"
)

var errAnswer = errors.New("unexpected answer from the sandbox")

func refusal(p []byte) error {
	e := &termd.Error{}
	if json.Unmarshal(p, e) != nil {
		return errAnswer
	}
	return e
}

func hasCode(err error, code string) bool {
	var e *termd.Error
	return errors.As(err, &e) && e.Code == code
}

// Terminals are the sandbox's running terminals.
func (r *Runtime) Terminals(ctx context.Context, name string) (termd.List, error) {
	var l termd.List
	kind, p, err := r.request(ctx, name, useTerminals, termd.KindList, nil)
	if err == nil && (kind != termd.KindListed || json.Unmarshal(p, &l) != nil) {
		err = errAnswer
	}
	return l, err
}

// Attach attaches a terminal, starting it when it does not run and o has a
// command. ctx bounds the wait for it, not the attachment.
func (r *Runtime) Attach(ctx context.Context, name string, o termd.Open) (*hostterm.Held, error) {
	st, err := r.open(ctx, name, useTerminals)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { st.Close() })
	in := bufio.NewReaderSize(st, 64<<10)
	var hello termd.Hello
	if err = termd.WriteJSON(st, termd.KindOpen, o); err == nil {
		var kind byte
		var p []byte
		if kind, p, err = answer(ctx, in); err == nil && (kind != termd.KindHello || json.Unmarshal(p, &hello) != nil) {
			err = errAnswer
		}
	}
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		st.Close()
		return nil, orCause(ctx, err)
	}
	return hostterm.NewHeld(st, in, hello), nil
}

// KillTerminal returns once the terminal has ended, or when there is none.
func (r *Runtime) KillTerminal(ctx context.Context, name, term string) error {
	kind, _, err := r.request(ctx, name, useTerminals, termd.KindKill, termd.Kill{Name: term})
	if hasCode(err, termd.ErrAbsent) {
		return nil
	}
	if err == nil && kind != termd.KindKilled {
		err = errAnswer
	}
	return err
}

// SetEnv replaces the variables that Iwato sets in the sandbox.
func (r *Runtime) SetEnv(ctx context.Context, name string, vars map[string]string) error {
	kind, _, err := r.request(ctx, name, useTerminals, termd.KindEnv, termd.Env{Vars: vars})
	if err == nil && kind != termd.KindReady {
		err = errAnswer
	}
	return err
}

// Files opens SFTP channels on the sandbox's files, from / (a dav.Transport).
type Files struct {
	ctx  context.Context
	end  context.CancelFunc
	open func(ctx context.Context) (*mux.Stream, error)
}

func (r *Runtime) Files(ctx context.Context, name string) (*Files, error) {
	open := func(ctx context.Context) (*mux.Stream, error) { return r.open(ctx, name, useFiles) }
	st, err := open(ctx) // tells whether it runs
	if err != nil {
		return nil, err
	}
	st.Close()
	f := &Files{open: open}
	f.ctx, f.end = context.WithCancel(context.Background())
	return f, nil
}

func (f *Files) OpenSFTP() (io.Reader, io.WriteCloser, error) {
	st, err := f.open(f.ctx)
	if err != nil {
		return nil, nil, err
	}
	context.AfterFunc(f.ctx, func() { st.Close() })
	if err := termd.OpenStream(st, termd.KindSFTP, nil); err != nil {
		st.Close()
		return nil, nil, err
	}
	return st, st, nil
}

func (f *Files) ClientOptions() []sftp.ClientOption {
	return []sftp.ClientOption{sftp.MaxPacket(32 << 10), sftp.UseConcurrentWrites(true)}
}

// Close ends the channels.
func (f *Files) Close() error {
	f.end()
	return nil
}

// ErrPortClosed is DialPort's error when nothing answers on the port.
var ErrPortClosed = errors.New("nothing answers on the sandbox's port")

// DialPort connects to a port of the sandbox's loopback.
func (r *Runtime) DialPort(ctx context.Context, name string, port uint16) (net.Conn, error) {
	st, err := r.open(ctx, name, usePorts)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { st.Close() })
	err = termd.OpenStream(st, termd.KindDial, termd.Forward{Port: port})
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		st.Close()
		if hasCode(err, termd.ErrRefused) {
			return nil, ErrPortClosed
		}
		return nil, orCause(ctx, err)
	}
	return portConn{st, portAddr(net.JoinHostPort(name, strconv.Itoa(int(port))))}, nil
}

type portAddr string

func (portAddr) Network() string  { return "iwato" }
func (a portAddr) String() string { return string(a) }

type portConn struct {
	*mux.Stream
	addr portAddr
}

func (c portConn) LocalAddr() net.Addr           { return c.addr }
func (c portConn) RemoteAddr() net.Addr          { return c.addr }
func (c portConn) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }

// SetWriteDeadline is not supported: Close ends a write that waits.
func (portConn) SetWriteDeadline(time.Time) error { return nil }

// Process is a program running in the sandbox without a terminal. Write is its
// input, Read its output, stderr included.
type Process struct {
	*mux.Stream
	in     *bufio.Reader
	rest   []byte
	err    error // Read's last; io.EOF: the program ended
	status int
}

// RunIn runs a program as the sandbox's user until ctx ends.
func (r *Runtime) RunIn(ctx context.Context, name string, o termd.Run) (*Process, error) {
	st, err := r.open(ctx, name, useFiles)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { st.Close() })
	if err := termd.WriteJSON(st, termd.KindRun, o); err != nil {
		stop()
		st.Close()
		return nil, orCause(ctx, err)
	}
	return &Process{Stream: st, in: bufio.NewReaderSize(st, 64<<10)}, nil
}

func (p *Process) Read(b []byte) (int, error) {
	for len(p.rest) == 0 && p.err == nil {
		kind, m, err := termd.ReadMessage(p.in)
		switch {
		case err != nil:
			p.err = hostterm.ErrLost
		case kind == termd.KindOutput:
			p.rest = m
		case kind == termd.KindError:
			p.err = refusal(m)
		case kind == termd.KindExit:
			var e termd.Exit
			if p.err = io.EOF; json.Unmarshal(m, &e) != nil {
				p.err = errAnswer
			}
			p.status = e.Status
		}
	}
	if len(p.rest) == 0 {
		return 0, p.err
	}
	n := copy(b, p.rest)
	p.rest = p.rest[n:]
	return n, nil
}

// Wait drops the output that is left and returns the program's exit status.
func (p *Process) Wait() (int, error) {
	_, err := io.Copy(io.Discard, p)
	return p.status, err
}
