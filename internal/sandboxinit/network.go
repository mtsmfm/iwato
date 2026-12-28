//go:build linux

package sandboxinit

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"

	"iwato/internal/netproto"
	"iwato/internal/termd"
)

const (
	dnsAddr = "127.0.0.53:53"
	// proxyAddr is an HTTP and SOCKS5 proxy, for ports other than 80 and 443:
	// those a program reaches by name alone.
	proxyAddr = "127.0.0.54:3128"
	// maxConns bounds a sandbox's outbound connections.
	maxConns = 2048
	// netdWait is how long a new connection waits for netd (an update).
	netdWait = 5 * time.Second
	// answerWait is how long netd has to decide and to reach the destination.
	answerWait = time.Minute
	// proxyWait is how long a client has to say where to.
	proxyWait = 30 * time.Second
)

// network carries the sandbox's outbound connections to netd. It decides
// nothing.
type network struct {
	names *names
	// open starts a connection; the request's identity is open's to fill in.
	open  func(context.Context, netproto.Request) (net.Conn, error)
	conns chan struct{}
}

func newNetwork(open func(context.Context, netproto.Request) (net.Conn, error)) *network {
	return &network{names: newNames(maxNames), open: open, conns: make(chan struct{}, maxConns)}
}

// openNetd connects to netd as cfg's sandbox.
func openNetd(socket string, owner int, cfg relayConfig) func(context.Context, netproto.Request) (net.Conn, error) {
	return func(ctx context.Context, q netproto.Request) (net.Conn, error) {
		q.Sandbox, q.Secret, q.Run = cfg.Sandbox, cfg.Secret, cfg.Run
		ctx, cancel := context.WithTimeout(ctx, netdWait)
		defer cancel()
		for {
			c, err := termd.DialSocket(socket, owner)
			if err == nil {
				_ = c.SetDeadline(time.Now().Add(answerWait))
				if err = netproto.Start(c, q); err == nil {
					return c, c.SetDeadline(time.Time{})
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

// accept serves ln's connections, those over the limit once others end.
func (n *network) accept(ln net.Listener, serve func(*net.TCPConn)) {
	for {
		n.conns <- struct{}{}
		c, err := ln.Accept()
		if err != nil {
			<-n.conns
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond) // out of descriptors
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

// transparent serves a connection to port 80 or 443 of a name's address.
func (n *network) transparent(c *net.TCPConn) {
	to := c.LocalAddr().(*net.TCPAddr).AddrPort()
	addr := to.Addr().Unmap()
	q := netproto.Request{Kind: netproto.KindConnect, Port: to.Port()}
	if addr == policyLocal && to.Port() == 80 {
		q = netproto.Request{Kind: netproto.KindPolicy}
	} else if host, ok := n.names.host(addr); ok {
		q.Host = host
	} else {
		refuse(c)
		return
	}
	up, err := n.open(context.Background(), q)
	if err != nil {
		refuse(c)
		return
	}
	join(c, c, up)
}

// target is what a proxy's client asked for as a request, false when it is
// the sandbox itself.
func (n *network) target(host string, port uint16) (netproto.Request, bool) {
	if a, err := netip.ParseAddr(host); err == nil {
		if a = a.Unmap(); pool.Contains(a) {
			// A client that resolved the name itself.
			name, ok := n.names.host(a)
			return netproto.Request{Kind: netproto.KindConnect, Host: name, Port: port}, ok && port != 0
		}
		return netproto.Request{Kind: netproto.KindConnect, Host: a.String(), Port: port}, port != 0 && !a.IsLoopback() && !a.IsUnspecified() && a.Zone() == ""
	}
	host = hostName(host)
	if host == policyHost && port == 80 {
		return netproto.Request{Kind: netproto.KindPolicy}, true
	}
	return netproto.Request{Kind: netproto.KindConnect, Host: host, Port: port}, port != 0 && host != "" && host != "localhost"
}

func (n *network) proxy(c *net.TCPConn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(proxyWait))
	r := bufio.NewReader(c)
	first, err := r.Peek(1)
	if err != nil {
		return
	}
	if first[0] == 5 {
		n.socks(c, r)
	} else {
		n.httpProxy(c, r)
	}
}

func (n *network) httpProxy(c *net.TCPConn, r *bufio.Reader) {
	fail := func(status int, message string) {
		_ = (&http.Response{StatusCode: status, ProtoMajor: 1, ProtoMinor: 1, Close: true, ContentLength: int64(len(message)),
			Header: http.Header{"Content-Type": {"text/plain; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(message))}).Write(c)
	}
	req, err := http.ReadRequest(r)
	if err != nil {
		fail(http.StatusBadRequest, "not a proxy request\n")
		return
	}
	connect := req.Method == http.MethodConnect
	host, port := req.URL.Hostname(), req.URL.Port()
	if port == "" && !connect && req.URL.Scheme == "http" {
		port = "80"
	}
	number, _ := strconv.ParseUint(port, 10, 16)
	q, ok := n.target(host, uint16(number))
	if !ok || !connect && req.URL.Scheme != "http" {
		fail(http.StatusBadRequest, "this proxy takes CONNECT and http:// URLs of other hosts\n")
		return
	}
	up, err := n.open(context.Background(), q)
	if err != nil {
		var reply *netproto.Reply
		if errors.As(err, &reply) && reply.Code == netproto.CodeDenied {
			fail(http.StatusForbidden, reply.Message+"\n")
		} else {
			fail(http.StatusBadGateway, err.Error()+"\n")
		}
		return
	}
	_ = c.SetDeadline(time.Time{})
	if connect {
		if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
			up.Close()
			return
		}
		join(c, r, up)
		return
	}
	// One request a connection: the next may be for another host.
	defer up.Close()
	req.Header.Del("Proxy-Connection")
	req.Header.Del("Proxy-Authorization")
	req.Close = true
	go func() {
		if req.Write(up) != nil {
			up.Close()
		}
	}()
	_, _ = io.Copy(c, up)
}

// socks is RFC 1928's CONNECT without authentication.
func (n *network) socks(c *net.TCPConn, r *bufio.Reader) {
	read := func(size int) []byte {
		b := make([]byte, size)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil
		}
		return b
	}
	head := read(2)
	if head == nil || read(int(head[1])) == nil {
		return
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return
	}
	answer := func(code byte) { _, _ = c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0}) }
	head = read(4)
	if head == nil {
		return
	}
	var host string
	switch head[3] {
	case 1, 4:
		b := read(map[byte]int{1: 4, 4: 16}[head[3]])
		if b == nil {
			return
		}
		a, _ := netip.AddrFromSlice(b)
		host = a.String()
	case 3:
		size := read(1)
		if size == nil {
			return
		}
		b := read(int(size[0]))
		if b == nil {
			return
		}
		host = string(b)
	default:
		answer(8)
		return
	}
	port := read(2)
	if port == nil {
		return
	}
	if head[1] != 1 {
		answer(7)
		return
	}
	q, ok := n.target(host, binary.BigEndian.Uint16(port))
	if !ok {
		answer(2)
		return
	}
	up, err := n.open(context.Background(), q)
	if err != nil {
		var reply *netproto.Reply
		if errors.As(err, &reply) && reply.Code == netproto.CodeDenied {
			answer(2)
		} else {
			answer(4)
		}
		return
	}
	_ = c.SetDeadline(time.Time{})
	answer(0)
	join(c, r, up)
}

type halfCloser interface{ CloseWrite() error }

// join copies both ways until both have ended, and closes both. from is c, or
// what was already read from it.
func join(c *net.TCPConn, from io.Reader, up net.Conn) {
	defer c.Close()
	defer up.Close()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		if _, err := io.Copy(up, from); err != nil {
			// Either side: up may still have an answer to an upload it cut.
			_ = up.SetReadDeadline(time.Now().Add(goneGrace))
			return
		}
		if h, ok := up.(halfCloser); ok {
			_ = h.CloseWrite()
		}
	}()
	if _, err := io.Copy(c, up); err != nil {
		refuse(c) // cut, not finished
		return
	}
	_ = c.CloseWrite()
	<-sent
}
