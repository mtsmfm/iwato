//go:build linux

// Package netd is iwato-netd (ADR 0052), which carries every outbound
// connection of the sandboxes: their relays ask for one over internal/netproto,
// and it decides by the sandbox's policy, looks the name up and connects.
package netd

import (
	"context"
	"crypto/subtle"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	_ "golang.org/x/crypto/x509roots/fallback" // for images without CAs
	"golang.org/x/sys/unix"

	"iwato/internal/mux"
	"iwato/internal/netproto"
	"iwato/internal/policy"
)

const (
	// maxConns bounds one sandbox's connections, so that it leaves the others
	// theirs.
	maxConns  = 2048
	askWait   = 10 * time.Second // for a relay's request
	reachWait = 30 * time.Second // to look up and connect; less than the relay waits
	// answerWait is how long a server that takes no more has for its answer.
	answerWait = 10 * time.Second
	dialWait   = 10 * time.Second // for one address
	// stallWait ends a connection whose server takes nothing of what it is
	// sent, about as long as Linux tries to reach one that is gone.
	stallWait = 15 * time.Minute
)

// Sandbox is what netd knows of one.
type Sandbox struct {
	ID, Secret string
	Policy     *policy.Snapshot
	ca         *authority // nil: nothing is inspected
	creds      *policy.CredentialTable
	PolicyYAML string // the policy, for http://policy.local
	Workers    []WorkerState
	WorkerView *WorkerView
}

// Server serves the relays of the sandboxes it was given.
type Server struct {
	mu    sync.Mutex
	boxes map[string]*box

	resolve func(context.Context, string) ([]netip.Addr, error)
	dial    func(context.Context, netip.AddrPort) (*net.TCPConn, error)
	// dialWorker reaches a worker's public port.
	dialWorker func(context.Context, netip.AddrPort) (net.Conn, error)
	roots      *x509.CertPool // nil: the system's, or else Mozilla's
	serving    sync.WaitGroup
	advisor    *advisor
	guard      *guard
	desk       *desk
	ledger     *ledger
}

type box struct {
	Sandbox
	streams map[*stream]bool
	workers map[string]*tunnel // by name
	lookups chan struct{}      // the guard's slots
	sent    sent
	// requests is how many are being served: HTTP/2 has many on a connection.
	requests int
}

// stream is a connection of a sandbox. cancel ends it at any stage.
type stream struct {
	host   string
	port   uint16
	ip     netip.Addr // once connected; not when inspected
	cancel context.CancelCauseFunc

	local     bool    // to http://policy.local
	worker    *tunnel // to a worker
	inspected bool
	guarded   bool // the guard has passed it, or is asked before it connects
	requests  map[*inflight]bool
}

var errRevoked = errors.New("the sandbox's policy no longer allows it")

func NewServer() *Server {
	return &Server{boxes: map[string]*box{}, resolve: lookup, dial: dialer(stallWait), dialWorker: dialWorker, advisor: newAdvisor(""), guard: newGuard(nil), desk: newDesk(), ledger: &ledger{}}
}

// Set adds a sandbox or replaces what is known of it, and ends the connections
// its policy no longer allows.
func (s *Server) Set(sb Sandbox) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.boxes[sb.ID]
	if b == nil {
		b = &box{streams: map[*stream]bool{}, lookups: make(chan struct{}, guardLookups)}
		s.boxes[sb.ID] = b
	}
	b.Sandbox = sb
	s.setWorkers(b, sb.Workers)
	for st := range b.streams {
		if st.local || st.worker != nil {
			continue
		}
		d, err := decide(b.Sandbox, st.host, st.port)
		if err != nil || d.NeedsHostGuardCheck && !st.guarded || !st.inspected && (d.TerminateTLS || st.ip.IsValid() && !permits(sb.Policy, d, st.ip)) {
			st.cancel(errRevoked)
			continue
		}
		for f := range st.requests {
			if !f.allowed(sb) {
				f.cancel(errRevoked)
			}
		}
	}
}

// Remove forgets a sandbox and ends its connections.
func (s *Server) Remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.boxes[id]; b != nil {
		delete(s.boxes, id)
		s.setWorkers(b, nil)
		for st := range b.streams {
			st.cancel(errRevoked)
		}
	}
}

// Serve accepts relays until ln closes.
func (s *Server) Serve(ln *net.UnixListener) error {
	for {
		c, err := ln.AcceptUnix()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			log.Printf("accepting a relay: %v", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		s.serving.Go(func() { s.serve(c) })
	}
}

// Wait returns once the connections have ended, after Serve did.
func (s *Server) Wait() { s.serving.Wait() }

func (s *Server) connections() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := map[string]int{}
	for id, b := range s.boxes {
		n[id] = len(b.streams)
	}
	return n
}

func (s *Server) serve(c *net.UnixConn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(askWait))
	var q netproto.Request
	if err := netproto.Read(c, &q); err != nil {
		return
	}
	_ = c.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	st := &stream{host: q.Host, port: q.Port, cancel: cancel}
	sb, d, err := s.admit(q, st)
	defer s.forget(q.Sandbox, st)
	var server *net.TCPConn
	var ssh *mux.Stream
	switch {
	case err != nil:
	case st.worker != nil:
		var leave func()
		if leave, err = st.worker.take(); err == nil {
			defer leave()
			wait, done := context.WithTimeout(ctx, reachWait)
			var hangUp func()
			if ssh, hangUp, err = st.worker.ssh(wait); err == nil {
				defer hangUp()
			}
			done()
		}
	case !d.TerminateTLS && !st.local:
		server, err = s.connect(ctx, q, st, sb.Policy, d)
	}
	var r *netproto.Reply
	if err != nil && !errors.As(err, &r) {
		r = &netproto.Reply{Code: netproto.CodeUnreachable, Message: err.Error()}
	}
	if r != nil {
		if r.Code == netproto.CodeDenied {
			s.advisor.block(q.Sandbox, st.host, st.port, "", "", r.Message)
		}
		_ = netproto.Write(c, r)
		return
	}
	if server == nil {
		stop := context.AfterFunc(ctx, func() { c.Close() })
		defer stop()
		if netproto.Write(c, netproto.Reply{}) != nil {
			return
		}
		switch {
		case ssh != nil:
			st.worker.join(netproto.NewStream(c), ssh)
		case st.local:
			s.advise(netproto.NewStream(c), q.Sandbox)
		default:
			s.inspect(netproto.NewStream(c), q.Sandbox, st, sb.ca)
		}
		return
	}
	stop := context.AfterFunc(ctx, func() { cut(c, server) })
	defer stop()
	if err := netproto.Write(c, netproto.Reply{}); err != nil {
		cut(c, server)
		return
	}
	join(netproto.NewStream(c), server)
}

// connect connects a stream that was admitted.
func (s *Server) connect(ctx context.Context, q netproto.Request, st *stream, p *policy.Snapshot, d policy.ConnectDecision) (*net.TCPConn, error) {
	ctx, cancel := context.WithTimeout(ctx, reachWait)
	defer cancel()
	if d.NeedsHostGuardCheck {
		if err := s.checkHost(ctx, q.Sandbox, d.Host); err != nil {
			return nil, err
		}
	}
	c, revoked, err := s.reach(ctx, p, d.Host, d.Port, d.ExplicitAllowedIPs, func(ip netip.Addr) bool {
		// The policy may have changed meanwhile: Set checks the address of
		// those that have one.
		s.mu.Lock()
		defer s.mu.Unlock()
		b := s.boxes[q.Sandbox]
		if b == nil || !b.streams[st] {
			return false
		}
		d, err := decide(b.Sandbox, st.host, st.port)
		st.ip = ip
		return err == nil && !d.TerminateTLS && (st.guarded || !d.NeedsHostGuardCheck) && permits(b.Policy, d, ip)
	})
	if revoked {
		return nil, denied(errRevoked.Error())
	}
	return c, err
}

// checkHost asks the guard about a host that no rule names.
func (s *Server) checkHost(ctx context.Context, id, host string) error {
	s.mu.Lock()
	b := s.boxes[id]
	s.mu.Unlock()
	if b == nil {
		return denied(errRevoked.Error())
	}
	wait, cancel := context.WithTimeout(ctx, reachWait)
	defer cancel()
	why, err := s.guard.check(wait, b.lookups, host)
	if err != nil {
		return unlessRevoked(ctx, fmt.Errorf("checking %s: %w", host, err))
	}
	if why != "" {
		return denied(why)
	}
	return nil
}

// reach looks host up and connects to one of its addresses that the policy
// permits and still accepts once connected.
func (s *Server) reach(ctx context.Context, p *policy.Snapshot, host string, port uint16, granted []netip.Prefix, still func(netip.Addr) bool) (c *net.TCPConn, revoked bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, reachWait)
	defer cancel()
	addrs := []netip.Addr{}
	if ip, perr := netip.ParseAddr(host); perr == nil {
		addrs = append(addrs, ip)
	} else if addrs, err = s.resolve(ctx, host); err != nil {
		return nil, false, unlessRevoked(ctx, fmt.Errorf("looking up %s: %w", host, err))
	}
	addrs, err = p.VerifyDestinationIPs(port, granted, addrs)
	if err != nil {
		return nil, false, denied(err.Error())
	}
	for _, ip := range addrs {
		if c, err = s.dial(ctx, netip.AddrPortFrom(ip, port)); err != nil {
			continue
		}
		if !still(ip) {
			c.Close()
			return nil, true, nil
		}
		return c, false, nil
	}
	return nil, false, unlessRevoked(ctx, err)
}

// policy is a sandbox's current one, nil when it is gone.
func (s *Server) policy(id string) *policy.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.boxes[id]; b != nil {
		return b.Policy
	}
	return nil
}

// enter counts a request against its sandbox's limit until leave.
func (s *Server) enter(id string) (leave func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.boxes[id]
	if b == nil || b.requests >= maxConns {
		return nil, false
	}
	b.requests++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		b.requests--
	}, true
}

// connected notes the address a request goes to, and ends it when the policy
// does not permit that (any more).
func (s *Server) connected(id string, f *inflight, ip netip.Addr) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f.ip = ip
	if b := s.boxes[id]; b == nil || !f.allowed(b.Sandbox) {
		f.cancel(errRevoked)
		return false
	}
	return true
}

// begin decides a request and, when allowed, registers it for Set until done.
func (s *Server) begin(id string, st *stream, f *inflight) (d policy.RequestDecision, done func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.boxes[id]
	if b == nil || !b.streams[st] {
		return policy.RequestDecision{Reason: "no_policy"}, func() {}
	}
	if d = b.Policy.EvaluateRequest(f.in); d.Allowed {
		st.requests[f] = true
		f.creds, f.account = b.creds, account(b.creds, d)
	}
	return d, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(st.requests, f)
	}
}

// admit decides a connection and registers it, so that a change of the policy
// reaches it from then on.
func (s *Server) admit(q netproto.Request, st *stream) (Sandbox, policy.ConnectDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.boxes[q.Sandbox]
	if b == nil || b.Secret == "" || subtle.ConstantTimeCompare([]byte(b.Secret), []byte(q.Secret)) != 1 {
		return Sandbox{}, policy.ConnectDecision{}, &netproto.Reply{Code: netproto.CodeInvalid, Message: "unknown sandbox"}
	}
	st.local = q.Kind == netproto.KindPolicy
	if q.Kind != netproto.KindConnect && !st.local {
		return Sandbox{}, policy.ConnectDecision{}, &netproto.Reply{Code: netproto.CodeInvalid, Message: "unknown kind of request"}
	}
	var d policy.ConnectDecision
	if name := workerName(q.Host); name != "" && !st.local {
		if st.worker = b.workers[name]; st.worker == nil {
			return Sandbox{}, d, denied("no_such_worker")
		}
		if q.Port != 22 {
			return Sandbox{}, d, denied("workers_have_only_ssh")
		}
	} else if !st.local {
		var err error
		if d, err = decide(b.Sandbox, q.Host, q.Port); err != nil {
			return Sandbox{}, d, err
		}
	}
	if len(b.streams) >= maxConns {
		return Sandbox{}, d, &netproto.Reply{Code: netproto.CodeUnreachable, Message: "the sandbox has too many connections"}
	}
	st.inspected, st.guarded, st.requests = d.TerminateTLS, d.NeedsHostGuardCheck, map[*inflight]bool{}
	b.streams[st] = true
	return b.Sandbox, d, nil
}

func (s *Server) forget(id string, st *stream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.boxes[id]; b != nil {
		delete(b.streams, st)
	}
}

// decide is the policy's answer for a connection, but for the guard's.
func decide(b Sandbox, host string, port uint16) (policy.ConnectDecision, error) {
	if b.Policy == nil {
		return policy.ConnectDecision{}, denied("no_policy")
	}
	d := b.Policy.EvaluateConnect(policy.ConnectInput{Host: host, Port: port})
	switch {
	case !d.Allowed:
		return d, denied(d.Reason)
	case d.TerminateTLS && b.ca == nil:
		return d, denied("inspection_unavailable")
	}
	return d, nil
}

func permits(p *policy.Snapshot, d policy.ConnectDecision, ip netip.Addr) bool {
	_, err := p.VerifyDestinationIPs(d.Port, d.ExplicitAllowedIPs, []netip.Addr{ip})
	return err == nil
}

func denied(why string) error {
	return &netproto.Reply{Code: netproto.CodeDenied, Message: why}
}

func unlessRevoked(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), errRevoked) {
		return denied(errRevoked.Error())
	}
	return err
}

func lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host+".") // no search domains
}

// dialer connects with stall as how long the server may take nothing.
func dialer(stall time.Duration) func(context.Context, netip.AddrPort) (*net.TCPConn, error) {
	d := net.Dialer{Timeout: dialWait, KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: time.Minute, Interval: 15 * time.Second, Count: 8}}
	return func(ctx context.Context, to netip.AddrPort) (*net.TCPConn, error) {
		c, err := d.DialContext(ctx, "tcp", to.String())
		if err != nil {
			return nil, err
		}
		tc := c.(*net.TCPConn)
		raw, err := tc.SyscallConn()
		if err == nil {
			cerr := raw.Control(func(fd uintptr) {
				err = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, int(stall/time.Millisecond))
			})
			err = errors.Join(err, cerr)
		}
		if err != nil {
			c.Close()
			return nil, err
		}
		return tc, nil
	}
}

// cut ends both sides as broken: a server must not take what it got for all.
func cut(c net.Conn, server *net.TCPConn) {
	_ = server.SetLinger(0)
	server.Close()
	c.Close()
}

// join copies both ways until both have ended. An end on one side is passed on
// as one, a break as a break.
func join(c *netproto.Stream, server *net.TCPConn) {
	data := netproto.NewTCP(server)
	uploaded := make(chan error, 1)
	var received atomic.Bool
	go func() {
		_, err := io.Copy(data, c)
		switch {
		case err == nil:
			_ = server.CloseWrite()
		case c.Cut():
			cut(c, server)
		default: // the server takes no more, but may have answered
			_ = server.SetReadDeadline(time.Now().Add(answerWait))
		}
		uploaded <- err
		if err == nil {
			// A silent server would hide that the relay left.
			if c.WaitClosed(); !received.Load() {
				cut(c, server)
			}
		}
	}()
	_, err := io.Copy(c, data)
	received.Store(err == nil)
	if err != nil || c.CloseWrite() != nil || <-uploaded != nil {
		cut(c, server)
		return
	}
	server.Close()
	c.Close()
}
