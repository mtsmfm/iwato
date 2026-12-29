package termd

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
)

// The SSH server of a worker (ADR 0053). Who may connect was decided before:
// only what reaches the daemon's socket gets here, so it asks for no key, and
// its own is a new one at each start.

const (
	maxSSH        = 64
	handshakeWait = 30 * time.Second
)

var hostKey = sync.OnceValues(func() (ssh.Signer, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(key)
})

// readConn is a connection some of which r has already read.
type readConn struct {
	*net.UnixConn
	r *bufio.Reader
}

func (c readConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (n *native) serveSSH(c *net.UnixConn, r *bufio.Reader) *Error {
	select {
	case n.ssh <- struct{}{}:
		defer func() { <-n.ssh }()
	default:
		return &Error{ErrLimit, fmt.Sprintf("at most %d SSH connections", maxSSH)}
	}
	key, err := hostKey()
	if err != nil {
		return &Error{ErrStart, err.Error()}
	}
	if WriteMessage(c, KindReady, nil) != nil {
		return nil
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(key)
	_ = c.SetDeadline(time.Now().Add(handshakeWait))
	conn, chans, reqs, err := ssh.NewServerConn(readConn{c, r}, config)
	if err != nil {
		return nil
	}
	_ = c.SetDeadline(time.Time{})
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for {
		select {
		case <-n.ctx.Done():
			return nil
		case ch, ok := <-chans:
			if !ok {
				return nil
			}
			switch ch.ChannelType() {
			case "session":
				go n.sshSession(ch)
			case "direct-tcpip":
				go n.sshForward(ch)
			default:
				_ = ch.Reject(ssh.UnknownChannelType, "not supported")
			}
		}
	}
}

// sshForward is `ssh -L`, to the loopback only.
func (n *native) sshForward(ch ssh.NewChannel) {
	var to struct {
		Host     string
		Port     uint32
		From     string
		FromPort uint32
	}
	if ssh.Unmarshal(ch.ExtraData(), &to) != nil || !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, to.Host) || to.Port == 0 || to.Port > 65535 {
		_ = ch.Reject(ssh.Prohibited, "only ports of localhost")
		return
	}
	up, e := n.dialPort(uint16(to.Port))
	if e != nil {
		_ = ch.Reject(ssh.ConnectionFailed, e.Message)
		return
	}
	defer up.Close()
	c, reqs, err := ch.Accept()
	if err != nil {
		return
	}
	defer c.Close()
	go ssh.DiscardRequests(reqs)
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_, _ = io.Copy(up, c)
		_ = up.CloseWrite()
	}()
	if _, err := io.Copy(c, up); err != nil {
		return
	}
	_ = c.CloseWrite()
	<-sent
}

// sshPTY is a pty-req's payload.
type sshPTY struct {
	Term                      string
	Cols, Rows, Width, Height uint32
	Modes                     string
}

const maxSide = 10000

func (p sshPTY) valid() bool {
	return p.Cols > 0 && p.Cols <= maxSide && p.Rows > 0 && p.Rows <= maxSide && p.Width <= 65535 && p.Height <= 65535
}

// sshSession serves one session channel: one program, with the environment and
// the terminal asked for before it.
func (n *native) sshSession(nc ssh.NewChannel) {
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	var (
		env     []string
		pty     *sshPTY
		ptm     *os.File
		cmd     *exec.Cmd
		started bool
		ended   = make(chan struct{})
	)
	defer func() {
		if !started {
			ch.Close()
		}
	}()
	for {
		var r *ssh.Request
		var ok bool
		select {
		case <-ended:
			go ssh.DiscardRequests(reqs)
			return
		case r, ok = <-reqs:
			if !ok {
				if ptm != nil {
					ptm.Close() // hangs up
				}
				return
			}
		}
		done := false
		switch r.Type {
		case "env":
			var kv struct{ Name, Value string }
			if !started && ssh.Unmarshal(r.Payload, &kv) == nil && envName.MatchString(kv.Name) && !strings.Contains(kv.Value, "\x00") {
				env = append(env, kv.Name+"="+kv.Value)
				done = len(env) <= 256
			}
		case "pty-req":
			var p sshPTY
			ok := !started && ssh.Unmarshal(r.Payload, &p) == nil
			if p.Cols == 0 || p.Rows == 0 { // ssh -tt without a terminal of its own
				p.Cols, p.Rows = 80, 24
			}
			if ok && p.valid() {
				pty, done = &p, true
			}
		case "window-change":
			var p struct{ Cols, Rows, Width, Height uint32 }
			if ptm != nil && ssh.Unmarshal(r.Payload, &p) == nil && (sshPTY{Cols: p.Cols, Rows: p.Rows, Width: p.Width, Height: p.Height}).valid() {
				done = setSize(ptm, int(p.Cols), int(p.Rows), int(p.Width), int(p.Height)) == nil
			}
		case "signal":
			var s struct{ Name string }
			if started && ssh.Unmarshal(r.Payload, &s) == nil {
				if sig, ok := sshSignals[s.Name]; ok {
					done = syscall.Kill(-cmd.Process.Pid, sig) == nil
				}
			}
		case "shell", "exec", "subsystem":
			var p struct{ Command string }
			if started || r.Type != "shell" && ssh.Unmarshal(r.Payload, &p) != nil || r.Type == "subsystem" && p.Command != "sftp" {
				break
			}
			cmd = n.sshCommand(r.Type, p.Command, env)
			var wait func()
			if ptm, wait, err = startSSH(cmd, ch, pty); err != nil {
				fmt.Fprintf(ch.Stderr(), "%v\r\n", err)
				_ = r.Reply(false, nil)
				return
			}
			started, done = true, true
			_ = r.Reply(true, nil)
			go func() {
				defer close(ended)
				wait()
				_ = ch.CloseWrite()
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(exitStatus(cmd))}))
				ch.Close()
			}()
			continue
		}
		if r.WantReply {
			_ = r.Reply(done, nil)
		}
	}
}

var sshSignals = map[string]syscall.Signal{
	"HUP": syscall.SIGHUP, "INT": syscall.SIGINT, "QUIT": syscall.SIGQUIT, "TERM": syscall.SIGTERM,
	"KILL": syscall.SIGKILL, "USR1": syscall.SIGUSR1, "USR2": syscall.SIGUSR2,
}

func (n *native) sshCommand(kind, command string, own []string) *exec.Cmd {
	env := n.environ(own)
	get := func(key string) string {
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, key+"="); ok {
				return v
			}
		}
		return ""
	}
	var cmd *exec.Cmd
	if kind == "subsystem" {
		cmd = exec.CommandContext(n.ctx, n.o.SFTP[0], n.o.SFTP[1:]...)
	} else {
		shell := get("SHELL")
		if shell == "" {
			shell = "/bin/sh"
			if _, err := os.Stat("/bin/bash"); err == nil {
				shell = "/bin/bash"
			}
		}
		if kind == "shell" {
			cmd = exec.CommandContext(n.ctx, shell, "-l")
		} else {
			cmd = exec.CommandContext(n.ctx, shell, "-c", command)
		}
	}
	cmd.Env, cmd.Dir = env, "/"
	if home := get("HOME"); home != "" {
		if fi, err := os.Stat(home); err == nil && fi.IsDir() {
			cmd.Dir = home // SFTP's relative paths start here too
		}
	}
	return cmd
}

// startSSH starts cmd on the channel. As with OpenSSH, a program without a
// terminal goes on when the connection breaks, until it reads or writes, and
// one with a terminal gets a hangup. wait returns once it has ended and its
// output was sent.
func startSSH(cmd *exec.Cmd, ch ssh.Channel, pty *sshPTY) (ptm *os.File, wait func(), err error) {
	if pty == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
		in, err := cmd.StdinPipe() // not cmd.Stdin: Wait would wait for the client's end
		if err != nil {
			return nil, nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, nil, err
		}
		go func() {
			_, _ = io.Copy(in, ch)
			_ = in.Close()
		}()
		return nil, func() { _ = cmd.Wait() }, nil
	}
	ptm, pts, err := openPTY(int(pty.Cols), int(pty.Rows))
	if err != nil {
		return nil, nil, err
	}
	defer pts.Close()
	_ = setSize(ptm, int(pty.Cols), int(pty.Rows), int(pty.Width), int(pty.Height))
	cmd.Env = append(withoutKey(cmd.Env, "TERM"), "TERM="+pty.Term)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pts, pts, pts
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		ptm.Close()
		return nil, nil, err
	}
	go func() {
		_, _ = io.Copy(ptm, ch)
	}()
	return ptm, func() {
		sent := make(chan struct{})
		go func() { _, _ = io.Copy(ch, ptm); close(sent) }()
		_ = cmd.Wait()
		// What it left running may hold the terminal.
		select {
		case <-sent:
		case <-time.After(runGrace):
		}
		ptm.Close()
		<-sent
	}, nil
}

func exitStatus(cmd *exec.Cmd) int {
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return cmd.ProcessState.ExitCode()
}

// dialPort connects to a port of the loopback that is not the runtime's own.
func (n *native) dialPort(port uint16) (*net.TCPConn, *Error) {
	if port == 0 || slices.Contains(n.o.ReservedPorts, port) {
		return nil, &Error{ErrRefused, fmt.Sprintf("port %d is reserved", port)}
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	for _, host := range []string{"127.0.0.1", "::1"} { // Node's localhost may be only ::1
		if up, err := dialer.DialContext(n.ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port)))); err == nil {
			return up.(*net.TCPConn), nil
		}
	}
	return nil, &Error{ErrRefused, fmt.Sprintf("nothing answers on port %d", port)}
}
