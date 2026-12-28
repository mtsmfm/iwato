//go:build linux

package sandboxinit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"syscall"
	"time"

	"iwato/internal/netproto"
	"iwato/internal/termd"
)

const (
	dnsAddr = "127.0.0.53:53"
	// relayPort, at relayAddr, takes every outbound connection (redirect). It
	// is outside the range Linux gives outgoing connections.
	relayPort = 64641
	// maxConns bounds a sandbox's outbound connections, those a program has
	// not closed after the server did included.
	maxConns = 2048
	// netdWait is how long a new connection waits for netd (an update).
	netdWait = 5 * time.Second
	// answerWait is how long netd has to decide and to reach the destination.
	answerWait = time.Minute
)

// network carries the sandbox's outbound connections to netd. It decides
// nothing.
type network struct {
	names *names
	// open starts a connection; the request's identity is open's to fill in.
	open  func(context.Context, netproto.Request) (*netproto.Stream, error)
	dest  func(*net.TCPConn) (netip.AddrPort, error) // where a connection was going
	conns chan struct{}
}

func newNetwork(open func(context.Context, netproto.Request) (*netproto.Stream, error)) *network {
	return &network{names: newNames(maxNames), open: open, dest: originalDest, conns: make(chan struct{}, maxConns)}
}

// openNetd connects to netd as cfg's sandbox.
func openNetd(socket string, owner int, cfg relayConfig) func(context.Context, netproto.Request) (*netproto.Stream, error) {
	return func(ctx context.Context, q netproto.Request) (*netproto.Stream, error) {
		q.Sandbox, q.Secret, q.Run = cfg.Sandbox, cfg.Secret, cfg.Run
		ctx, cancel := context.WithTimeout(ctx, netdWait)
		defer cancel()
		for {
			c, err := termd.DialSocket(socket, owner)
			if err == nil {
				_ = c.SetDeadline(time.Now().Add(answerWait))
				if err = netproto.Start(c, q); err == nil {
					return netproto.NewStream(c), c.SetDeadline(time.Time{})
				}
				c.Close()
				return nil, err // maybe sent: not tried again
			}
			if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED) {
				return nil, err
			}
			select {
			case <-ctx.Done():
				return nil, &netproto.Reply{Code: netproto.CodeUnreachable, Message: "Iwato's network service is not running"}
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
}

// accept serves ln's connections and refuses those over the limit: a program
// that leaks them gets an error, not a wait without end.
func (n *network) accept(ln net.Listener, serve func(*net.TCPConn)) {
	var logged time.Time
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond) // out of descriptors
			continue
		}
		select {
		case n.conns <- struct{}{}:
		default:
			refuse(c.(*net.TCPConn))
			if time.Since(logged) > time.Minute {
				logged = time.Now()
				fmt.Fprintf(os.Stderr, "iwato-init: refusing new outbound connections: %d are open\n", cap(n.conns))
			}
			continue
		}
		go func() {
			defer func() { <-n.conns }()
			serve(c.(*net.TCPConn))
		}()
	}
}

// refuse ends a connection as an unreachable port does.
func refuse(c *net.TCPConn) {
	_ = c.SetLinger(0)
	c.Close()
}

// outbound serves a connection to a name's address, or to an outside one.
func (n *network) outbound(c *net.TCPConn) {
	to, err := n.dest(c)
	if err != nil { // to the relay itself
		refuse(c)
		return
	}
	q := netproto.Request{Kind: netproto.KindConnect, Port: to.Port()}
	if to == netip.AddrPortFrom(policyLocal, 80) {
		q = netproto.Request{Kind: netproto.KindPolicy}
	} else if host, ok := n.names.host(to.Addr()); ok {
		q.Host = host
	} else if !to.Addr().IsLoopback() {
		q.Host = to.Addr().String()
	} else {
		refuse(c)
		return
	}
	up, err := n.open(context.Background(), q)
	if err != nil {
		refuse(c)
		return
	}
	join(c, up)
}

// join copies both ways until both have ended, and closes both. It has no
// timeout: netd is the one to end connections whose server is lost or takes
// nothing more.
func join(c *net.TCPConn, up *netproto.Stream) {
	defer c.Close()
	defer up.Close()
	data := netproto.NewTCP(c)
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		if _, err := io.Copy(up, data); err != nil {
			// Either side: up may still have an answer to an upload it cut.
			_ = up.SetReadDeadline(time.Now().Add(goneGrace))
			return
		}
		_ = up.CloseWrite()
	}()
	if _, err := io.Copy(data, up); err != nil {
		refuse(c) // cut, not finished
		return
	}
	_ = c.CloseWrite()
	up.WaitClosed() // both have ended, or netd gave up on the upload
	_ = c.SetReadDeadline(time.Now())
	up.Close()
	<-sent
}
