//go:build linux

package netd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/http/httpguts"

	"iwato/internal/netproto"
	"iwato/internal/policy"
)

// inspection is a connection whose HTTP requests are decided one by one.
type inspection struct {
	asked atomic.Bool // a request has come
	s     *Server
	box   string
	st    *stream
	https bool

	mu sync.Mutex
	// upstreams are the server's connections by the policy and the addresses it
	// granted the request: one for a request with a grant must not serve
	// another without, nor one of an earlier policy.
	upstreams map[upstreamKey]*http.Transport
}

type upstreamKey struct {
	policy  *policy.Snapshot
	granted string
}

// inflight is a request being carried, which a change of the policy may end.
type inflight struct {
	in     policy.RequestInput
	ip     netip.Addr // once connected
	cancel context.CancelCauseFunc

	creds   *policy.CredentialTable
	account string // whose credentials it may carry, "" for none
}

// account names the provider a request's endpoint is bound to and its
// attachment, which differs once it is detached or has another account.
func account(creds *policy.CredentialTable, d policy.RequestDecision) string {
	id := creds.Attached(d.BoundProvider)
	if id == "" {
		return ""
	}
	return d.BoundProvider + "\x00" + id
}

func (f *inflight) allowed(b Sandbox) bool {
	d := b.Policy.EvaluateRequest(f.in)
	if !d.Allowed || f.account != "" && f.account != account(b.creds, d) {
		return false
	}
	if !f.ip.IsValid() {
		return true
	}
	_, err := b.Policy.VerifyDestinationIPs(d.Port, d.ExplicitAllowedIPs, []netip.Addr{f.ip})
	return err == nil
}

// inspect serves the program's side of the connection itself, with a
// certificate of the sandbox's CA when it speaks TLS.
func (s *Server) inspect(c *netproto.Stream, box string, st *stream, ca *authority) {
	conn := &served{Stream: c, r: bufio.NewReader(c), done: make(chan struct{})}
	defer conn.Stream.Close()
	first, err := conn.r.Peek(1)
	if err != nil {
		return
	}
	i := &inspection{s: s, box: box, st: st, https: first[0] == 0x16, upstreams: map[upstreamKey]*http.Transport{}}
	defer i.close()
	srv := &http.Server{Handler: i, ReadHeaderTimeout: time.Minute, ErrorLog: log.New(handshakeErrors{i}, "", 0)}
	ln := &oneConn{c: conn}
	if i.https {
		srv.TLSConfig = &tls.Config{GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if h.ServerName != "" && !sameHost(h.ServerName, st.host) {
				return nil, errors.New("the server name is not the connection's host")
			}
			return ca.certificate(st.host)
		}}
		_ = srv.ServeTLS(ln, "", "")
	} else {
		_ = srv.Serve(ln)
	}
	<-conn.done
	if !i.https && !i.asked.Load() {
		i.uninspectable()
	}
}

// uninspectable tells the owner of a connection that only the network mode
// let in, and that no request came out of: it needs a rule without inspection.
func (i *inspection) uninspectable() {
	if i.st.guarded {
		i.s.advisor.block(i.box, i.st.host, i.st.port, "", "", "not_inspectable")
	}
}

// handshakeErrors finds the programs that do not trust the sandbox's CA in
// net/http's log, the only place that has them.
type handshakeErrors struct{ i *inspection }

func (h handshakeErrors) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("TLS handshake error")) {
		h.i.uninspectable()
	}
	return len(b), nil
}

func (i *inspection) close() {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, t := range i.upstreams {
		t.CloseIdleConnections()
	}
}

func (i *inspection) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	i.asked.Store(true)
	host, port := r.Host, ""
	if h, p, err := net.SplitHostPort(r.Host); err == nil {
		host, port = h, p
	}
	if !sameHost(strings.Trim(host, "[]"), i.st.host) || port != "" && port != strconv.Itoa(int(i.st.port)) {
		refuseRequest(w, r, http.StatusMisdirectedRequest, "host_mismatch")
		return
	}
	leave, ok := i.s.enter(i.box)
	if !ok {
		refuseRequest(w, r, http.StatusServiceUnavailable, "too_many_requests")
		return
	}
	defer leave()
	// Those that Connection names do not reach the server: they must not decide.
	for _, l := range r.Header["Connection"] {
		for name := range strings.SplitSeq(l, ",") {
			switch name = strings.TrimSpace(name); strings.ToLower(name) {
			case "upgrade", "te":
			default:
				r.Header.Del(name)
			}
		}
	}
	ws := httpguts.HeaderValuesContainsToken(r.Header["Connection"], "upgrade") && len(r.Header["Upgrade"]) == 1 && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") && r.Method == http.MethodGet
	in := policy.RequestInput{Host: i.st.host, Port: i.st.port, Method: r.Method, RawPath: r.URL.EscapedPath(), RawQuery: r.URL.RawQuery, Headers: r.Header, IsWebSocketUpgrade: ws, HasBody: r.ContentLength != 0}
	p := i.s.policy(i.box)
	if p == nil || r.Method == http.MethodConnect {
		refuseRequest(w, r, http.StatusForbidden, "method_not_allowed")
		return
	}
	body := &upload{ReadCloser: r.Body}
	body.ended.Store(r.ContentLength == 0)
	r.Body = body
	// With full duplex net/http closes the connection after an answer amid an
	// upload without saying so.
	last := func(h http.Header) {
		if r.ProtoMajor == 1 && !body.ended.Load() {
			h.Set("Connection", "close")
		}
	}
	if limit := p.BodyLimit(in); limit > 0 { // the server gets nothing before it
		b, err := io.ReadAll(io.LimitReader(r.Body, int64(limit)+1))
		if err != nil {
			refuseRequest(w, r, http.StatusBadRequest, "incomplete_body")
			return
		}
		in.Body = b
		// An endpoint that does not read the body may take a longer one.
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(b), r.Body), r.Body}
	}
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	f := &inflight{in: in, cancel: cancel}
	d, done := i.s.begin(i.box, i.st, f)
	defer done()
	if !d.Allowed {
		i.block(r, d.Reason)
		refuseRequest(w, r, http.StatusForbidden, d.Reason)
		return
	}
	path, err := url.PathUnescape(d.WirePath)
	to := &url.URL{Scheme: "http", Host: net.JoinHostPort(d.Host, strconv.Itoa(int(d.Port))), Path: path, RawPath: d.WirePath, RawQuery: r.URL.RawQuery, ForceQuery: r.URL.ForceQuery}
	if i.https {
		to.Scheme = "https"
	}
	if err != nil || to.EscapedPath() != d.WirePath {
		refuseRequest(w, r, http.StatusBadRequest, "invalid_path")
		return
	}
	if r, err = substitute(r, f.creds, d, to); err != nil {
		refuseRequest(w, r, http.StatusForbidden, err.Error())
		return
	}
	if d.ReadOnly {
		r.Header, r.Host, r.Trailer = readHeaders(r.Header), d.Host, nil // the host's case and trailers' names could carry something
		if !i.s.spend(i.box, d.Host, d.WirePath, to.RawQuery, r.Header) {
			i.block(r, "read_limit")
			refuseRequest(w, r, http.StatusForbidden, "read_limit")
			return
		}
	}
	if d.NeedsHostGuardCheck {
		// After the limit: a lookup tells the host's name to its owner.
		if err := i.s.checkHost(ctx, i.box, d.Host); err != nil {
			var refused *netproto.Reply
			if errors.As(err, &refused) {
				i.block(r, refused.Message)
				refuseRequest(w, r, http.StatusForbidden, refused.Message)
			} else {
				refuseRequest(w, r, http.StatusBadGateway, "unreachable: "+err.Error())
			}
			return
		}
	}
	// Not the ones net/http adds when the server sent none.
	w.Header()["Content-Type"], w.Header()["Date"] = nil, nil
	_ = http.NewResponseController(w).EnableFullDuplex() // servers may answer amid an upload
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(c httptrace.GotConnInfo) {
		a, ok := c.Conn.RemoteAddr().(*net.TCPAddr)
		if !ok || i.s.connected(i.box, f, a.AddrPort().Addr().Unmap()) {
			return
		}
		// Over HTTP/1 net/http would still send the request. HTTP/2 does not,
		// and has others' on the connection.
		if t, ok := c.Conn.(*tls.Conn); !ok || t.ConnectionState().NegotiatedProtocol != "h2" {
			c.Conn.Close()
		}
	}})
	send := func() {}
	if r.ContentLength != 0 {
		// Closing an HTTP/1 body waits for the program to send the rest, which
		// would hold back the answer. Closing a pipe does not.
		out, in := io.Pipe()
		defer out.Close()
		whole := r.Body
		send = func() {
			_, err := io.Copy(in, whole)
			in.CloseWithError(err)
		}
		r.Body = out
	}
	proxy := httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				if v, ok := pr.In.Header[h]; ok {
					pr.Out.Header[h] = v // the program's own
				}
			}
			if !ws {
				pr.Out.Header.Del("Connection") // no other protocol is inspected
				pr.Out.Header.Del("Upgrade")
			}
			pr.Out.URL, pr.Out.Host = to, r.Host
			go send() // not before: the body's end writes the trailers that ReverseProxy copies
		},
		Transport:     i.upstream(p, d),
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			last(w.Header())
			var refused *netproto.Reply
			if errors.As(unlessRevoked(ctx, err), &refused) && refused.Code == netproto.CodeDenied {
				i.block(r, refused.Message)
				refuseRequest(w, r, http.StatusForbidden, refused.Message)
				return
			}
			refuseRequest(w, r, http.StatusBadGateway, "unreachable: "+err.Error())
		},
		ModifyResponse: func(res *http.Response) error {
			if server, ok := res.Body.(io.ReadWriteCloser); ok && res.StatusCode == http.StatusSwitchingProtocols {
				res.Body = &frames{ReadWriteCloser: server, allowed: func(kind string) bool {
					in := in
					in.Method, in.IsWebSocketUpgrade, in.IsWebSocketFrame = kind, false, true
					p := i.s.policy(i.box)
					return p != nil && p.EvaluateRequest(in).Allowed
				}}
				return nil
			}
			if ws && res.StatusCode < 400 { // the server took it as a plain request
				in := in
				in.IsWebSocketUpgrade = false
				if p := i.s.policy(i.box); p == nil || !p.EvaluateRequest(in).Allowed {
					return denied("websocket_not_upgraded")
				}
			}
			last(res.Header)
			return nil
		},
	}
	proxy.ServeHTTP(w, r.WithContext(ctx))
}

// substitute is r, to be sent to the URL, with its handles replaced by the
// credentials. r itself keeps them: it is decided again when the policy changes.
func substitute(r *http.Request, creds *policy.CredentialTable, d policy.RequestDecision, to *url.URL) (*http.Request, error) {
	if to.Scheme == "http" && d.Port == 443 {
		d.CredentialMode = policy.CredentialModeForbidden // the program chose not to encrypt
	}
	out := r.WithContext(r.Context())
	out.Header = r.Header.Clone()
	var body []byte
	if d.RequestBodyCredentialRewrite && r.ContentLength != 0 && creds.Attached(d.BoundProvider) != "" {
		var err error
		if body, err = io.ReadAll(io.LimitReader(r.Body, policy.MaxBodyCredentialRewriteBytes+1)); err != nil {
			return r, err
		}
		if len(body) > policy.MaxBodyCredentialRewriteBytes {
			return r, policy.ErrCredentialBodyLimit
		}
	}
	query, body, err := creds.SubstituteRequest(d, out.Header, to.RawQuery, body)
	if err != nil {
		return r, err
	}
	to.RawQuery = query
	if body != nil {
		out.Body, out.ContentLength, out.TransferEncoding = io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
		if r.Header["Content-Length"] != nil {
			out.Header.Set("Content-Length", strconv.Itoa(len(body)))
		}
	}
	return out, nil
}

func (i *inspection) upstream(p *policy.Snapshot, d policy.RequestDecision) http.RoundTripper {
	i.mu.Lock()
	defer i.mu.Unlock()
	for k, t := range i.upstreams {
		if k.policy != p {
			t.CloseIdleConnections()
			delete(i.upstreams, k)
		}
	}
	key := upstreamKey{p, fmt.Sprint(d.ExplicitAllowedIPs)}
	t := i.upstreams[key]
	if t == nil {
		t = &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: i.s.roots}, ForceAttemptHTTP2: true,
			HTTP2:              &http.HTTP2Config{SendPingTimeout: 30 * time.Second, PingTimeout: 15 * time.Second}, // a connection that died unnoticed, as in a sleep
			DisableCompression: true, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: dialWait,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var to reached
				var err error
				to.TCPConn, _, err = i.s.reach(ctx, p, d.Host, d.Port, d.ExplicitAllowedIPs, func(ip netip.Addr) bool {
					to.ip = ip
					return true // see connected
				})
				if err != nil {
					return nil, err
				}
				return to, nil
			},
		}
		i.upstreams[key] = t
	}
	return t
}

// upload is a request's body that knows whether it was read to its end.
type upload struct {
	io.ReadCloser
	ended atomic.Bool
}

func (u *upload) Read(p []byte) (int, error) {
	n, err := u.ReadCloser.Read(p)
	if err == io.EOF {
		u.ended.Store(true)
	}
	return n, err
}

// reached is a connection to an address the policy permitted.
type reached struct {
	*net.TCPConn
	ip netip.Addr
}

func (c reached) RemoteAddr() net.Addr { return net.TCPAddrFromAddrPort(netip.AddrPortFrom(c.ip, 0)) }

func (i *inspection) block(r *http.Request, reason string) {
	path, _, err := policy.CanonicalizePath(r.URL.EscapedPath()) // as a rule for it has it
	if err != nil {
		path = r.URL.EscapedPath()
	}
	i.s.advisor.block(i.box, i.st.host, i.st.port, r.Method, path, reason)
}

// refuseRequest answers in place of the server. Agents know "policy_denied".
func refuseRequest(w http.ResponseWriter, r *http.Request, status int, reason string) {
	kind := "policy_denied"
	if status != http.StatusForbidden {
		kind = "proxy_error"
	}
	b, _ := json.Marshal(map[string]string{"error": kind, "reason": reason, "method": r.Method, "host": r.Host, "path": r.URL.EscapedPath()})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(b, '\n'))
}

func sameHost(a, b string) bool {
	x, _, _, err := policy.NormalizeHost(a)
	y, _, _, yerr := policy.NormalizeHost(b)
	return err == nil && yerr == nil && x == y
}

// frames passes on a program's WebSocket messages after asking for each by its
// kind.
type frames struct {
	io.ReadWriteCloser
	allowed func(kind string) bool
	head    []byte // of a frame, until it is whole
	left    uint64 // of the frame's body
}

func (f *frames) Write(p []byte) (int, error) {
	for i := 0; i < len(p); {
		if f.left > 0 {
			n := min(f.left, uint64(len(p)-i))
			f.left -= n
			i += int(n)
			continue
		}
		f.head = append(f.head, p[i])
		i++
		if len(f.head) < 2 {
			continue
		}
		size, extended := uint64(f.head[1]&0x7f), 0
		switch size {
		case 126:
			extended = 2
		case 127:
			extended = 8
		}
		mask := 0
		if f.head[1]&0x80 != 0 {
			mask = 4
		}
		if len(f.head) < 2+extended+mask {
			continue
		}
		if extended > 0 {
			size = 0
			for _, b := range f.head[2 : 2+extended] {
				size = size<<8 | uint64(b)
			}
		}
		kind := map[byte]string{1: "WEBSOCKET_TEXT", 2: "WEBSOCKET_BINARY"}[f.head[0]&0x0f]
		if kind != "" && !f.allowed(kind) {
			return 0, errors.New("the policy does not allow the message")
		}
		f.head, f.left = f.head[:0], size
	}
	return f.ReadWriteCloser.Write(p)
}

// served is the program's side as a net.Conn: closing it is an end, not a
// break. HTTP itself tells an answer that is not whole.
type served struct {
	*netproto.Stream
	r     *bufio.Reader
	mu    sync.Mutex // held while writing
	ended bool
	once  sync.Once
	done  chan struct{}
}

func (c *served) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c *served) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return 0, net.ErrClosed
	}
	return c.Stream.Write(p)
}

func (c *served) CloseWrite() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.end()
}

func (c *served) end() error {
	if c.ended {
		return nil
	}
	c.ended = true
	return c.Stream.CloseWrite()
}

// Close waits, like the kernel, for a program that is slow to read the rest.
func (c *served) Close() error {
	c.once.Do(func() {
		if !c.mu.TryLock() { // a Write is stuck: this gives up on it
			_ = c.Stream.SetWriteDeadline(time.Now())
			c.mu.Lock()
		}
		_ = c.Stream.SetWriteDeadline(time.Now().Add(stallWait))
		_ = c.end()
		c.mu.Unlock()
		_ = c.Stream.Close()
		close(c.done)
	})
	return nil
}

// SetWriteDeadline is nothing: crypto/tls gives its last message five seconds,
// which a slow program may exceed.
func (c *served) SetWriteDeadline(time.Time) error { return nil }

func (c *served) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }

// oneConn is a listener with one connection.
type oneConn struct{ c *served }

func (l *oneConn) Accept() (net.Conn, error) {
	if c := l.c; c != nil {
		l.c = nil
		return c, nil
	}
	return nil, net.ErrClosed
}
func (l *oneConn) Close() error   { return nil }
func (l *oneConn) Addr() net.Addr { return &net.UnixAddr{Net: "unix"} }
