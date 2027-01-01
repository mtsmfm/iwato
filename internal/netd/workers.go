//go:build linux

package netd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"iwato/internal/mux"
	"iwato/internal/netproto"
	"iwato/internal/termd"
	"iwato/internal/worker"
)

// workerDomain has the names of a sandbox's workers (ADR 0053). No policy rule
// reaches it, nor DNS.
const workerDomain = ".iwato.internal"

const (
	// The tunnels stay open and renew the lease every workerCheck, whether
	// used or not: a worker that hears nothing ends itself.
	workerCheck = 30 * time.Second
	workerWait  = 60 * time.Second // for an answer, which has a frame of each upload before it
	workerRetry = 30 * time.Second // at most, between two tries
	lineWait    = 10 * time.Second // for a line beside the tunnel, within reachWait
	mostTries   = 2                // to measure the speed
	// workerConns are a worker's connections at once, as many as its daemon takes.
	workerConns = 64
)

func (w WorkerState) same(o WorkerState) bool {
	return w.Name == o.Name && w.Address == o.Address && w.Owner.Key.Equal(o.Owner.Key) && w.Owner.Worker.Equal(o.Owner.Worker)
}

var errCarried = errors.New("the traffic it was rented with is used up")

var errEarly = errors.New("the worker's SSH server ended a connection")

// tunnel keeps the connection to one worker.
type tunnel struct {
	WorkerState // Ends under mu
	dial        func(context.Context, netip.AddrPort) (net.Conn, error)
	ctx         context.Context
	end         context.CancelFunc

	mu      sync.Mutex
	session *mux.Session  // nil: not connected
	changed chan struct{} // closed when session is set
	conns   int
	speed   *worker.Speed // nil until it was measured, once
	busy    bool          // an SSH connection uses the session
	tries   int           // to measure it
	breaks  int
	last    *WorkerBreak

	carried, most atomic.Int64 // bytes; most 0: any
	settled       int64        // the ledger's: of carried, what is written down
}

func dialWorker(ctx context.Context, to netip.AddrPort) (net.Conn, error) {
	d := net.Dialer{Control: worker.ShortQueue, Timeout: dialWait, KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: time.Minute, Interval: 15 * time.Second, Count: 8}}
	return d.DialContext(ctx, "tcp", to.String())
}

func newTunnel(w WorkerState, dial func(context.Context, netip.AddrPort) (net.Conn, error), l *ledger) *tunnel {
	t := &tunnel{WorkerState: w, changed: make(chan struct{})}
	t.dial = func(ctx context.Context, to netip.AddrPort) (net.Conn, error) {
		if t.over() {
			return nil, errCarried
		}
		c, err := dial(ctx, to)
		if err != nil {
			return nil, err
		}
		return counted{c, t}, nil
	}
	t.ctx, t.end = context.WithCancel(context.Background())
	t.count(w, l)
	if w.Most > 0 {
		go t.settling(l)
	}
	go t.keep()
	return t
}

// counted counts what a connection carries, and ends it far past the limit.
type counted struct {
	net.Conn
	t *tunnel
}

func (c counted) Read(p []byte) (int, error) {
	if c.t.over() {
		return 0, errCarried
	}
	n, err := c.Conn.Read(p)
	c.t.carried.Add(int64(n))
	return n, err
}

func (c counted) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.t.carried.Add(int64(n))
	return n, err
}

// count takes the limit and what was carried before: the ledger's, or Iwato's
// where that was lost.
func (t *tunnel) count(w WorkerState, l *ledger) {
	if t.most.Store(w.Most); w.Most == 0 {
		return
	}
	_, err := l.settle(t)
	l.mu.Lock()
	defer l.mu.Unlock()
	if more := w.Carried - t.carried.Load(); more > 0 {
		t.carried.Add(more)
		if err != nil { // the ledger may have it
			t.settled += more
		}
	}
	if err != nil {
		log.Printf("the workers' traffic: %v", err)
	}
}

func (t *tunnel) full() bool {
	most := t.most.Load()
	return most > 0 && t.carried.Load() >= most
}

// overMost is how far past its limit a worker gets only when it sends what
// nobody asked for.
const overMost = 200e6

func (t *tunnel) over() bool {
	most := t.most.Load()
	return most > 0 && t.carried.Load() >= most+overMost
}

// limited ends what is read once the tunnel has carried its limit. The tunnel
// itself goes on: it renews the lease.
type limited struct {
	io.Reader
	t *tunnel
}

func (l limited) Read(p []byte) (int, error) {
	if l.t.full() {
		return 0, errCarried
	}
	return l.Reader.Read(p)
}

func (t *tunnel) keep() {
	wait, told := time.Second, false
	for t.ctx.Err() == nil {
		s, err := t.connect()
		if err == nil {
			since := time.Now()
			told = false
			t.mu.Lock()
			t.session = s
			close(t.changed)
			first := t.speed == nil && t.tries < mostTries // one that breaks it off costs traffic each time
			if first {
				t.tries++
			}
			t.mu.Unlock()
			if first {
				go t.measure(s)
			}
			watch(t.ctx, s, func() error { return t.renew(s) })
			t.broke(s.Err())
			s.Close()
			t.mu.Lock()
			t.session, t.changed = nil, make(chan struct{})
			t.mu.Unlock()
			if time.Since(since) > time.Minute {
				wait = time.Second
			}
		} else if !told && t.ctx.Err() == nil {
			told = true
			log.Printf("the worker %s: %q", t.Name, err.Error()) // the other side has a say in it
		}
		select {
		case <-t.ctx.Done():
		case <-time.After(wait):
			wait = min(2*wait, workerRetry)
		}
	}
}

// connect returns once the worker answers over the tunnel.
func (t *tunnel) connect() (*mux.Session, error) {
	c, err := t.dial(t.ctx, t.Address)
	if err != nil {
		return nil, err
	}
	s, err := t.Owner.Client(t.ctx, c)
	if err != nil {
		return nil, err
	}
	if err := t.renew(s); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (t *tunnel) measure(s *mux.Session) {
	sp := worker.Measure(s)
	t.mu.Lock()
	defer t.mu.Unlock()
	select {
	case <-s.Done():
		if t.tries < mostTries {
			return // the next connection is measured
		}
		sp = worker.Speed{}
	default:
	}
	t.speed = &sp
}

// measured is nil until the speed is known, or known not to be.
func (t *tunnel) measured() *worker.Speed {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.speed
}

// broke notes why a connection to the worker ended, unless this side closed it.
func (t *tunnel) broke(err error) {
	if err == nil || errors.Is(err, mux.ErrClosed) || t.ctx.Err() != nil {
		return
	}
	log.Printf("a connection to the worker %s broke: %q", t.Name, err.Error())
	why := err.Error()
	if o := (*net.OpError)(nil); errors.As(err, &o) {
		why = o.Err.Error() // without the addresses
	} else if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		why = "closed from the worker's side"
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.breaks++
	t.last = &WorkerBreak{At: time.Now().UTC().Truncate(time.Second), Why: why}
}

// broken is how often a connection broke, and the last time.
func (t *tunnel) broken() (int, *WorkerBreak) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.breaks, t.last
}

// watch returns when the session no longer answers.
func watch(ctx context.Context, s *mux.Session, check func() error) {
	tick := time.NewTicker(workerCheck)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.Done():
			return
		case <-tick.C:
			if check() != nil {
				return
			}
		}
	}
}

func (t *tunnel) renew(s *mux.Session) error {
	t.mu.Lock()
	left := time.Until(t.Ends)
	t.mu.Unlock()
	return worker.Renew(s, left, workerWait)
}

// take counts a connection to the worker, until done.
func (t *tunnel) take() (done func(), err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conns >= workerConns {
		return nil, fmt.Errorf("too many connections to %s", t.Name)
	}
	t.conns++
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.conns--
	}, nil
}

// line is a session for one more SSH connection, until done: the tunnel's when
// no other uses it, or one of its own. One TCP connection carries only so much
// to a machine far away, and what is lost on it holds up all.
func (t *tunnel) line(ctx context.Context, s *mux.Session) (_ *mux.Session, done func()) {
	t.mu.Lock()
	first := !t.busy
	t.busy = true
	t.mu.Unlock()
	if first {
		return s, func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.busy = false
		}
	}
	own, err := t.another(ctx)
	if err != nil {
		return s, func() {} // the worker's port may take no more
	}
	go func() {
		watch(t.ctx, own, func() error { return worker.Here(own, workerWait) })
		t.broke(own.Err())
		own.Close()
	}()
	return own, func() { own.Close() }
}

func (t *tunnel) another(ctx context.Context) (*mux.Session, error) {
	ctx, cancel := context.WithTimeout(ctx, lineWait)
	defer cancel()
	c, err := t.dial(ctx, t.Address)
	if err != nil {
		return nil, err
	}
	s, err := t.Owner.Client(ctx, c)
	if err != nil {
		return nil, err
	}
	if err := worker.Here(s, lineWait/2); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// ssh opens an SSH connection, waiting for the tunnel if need be. done is for
// when it has ended.
func (t *tunnel) ssh(ctx context.Context) (_ *mux.Stream, done func(), err error) {
	if t.full() {
		return nil, nil, denied("traffic_used_up")
	}
	for {
		t.mu.Lock()
		s, changed := t.session, t.changed
		t.mu.Unlock()
		if s != nil {
			s, done := t.line(ctx, s)
			st, err := worker.Daemon(s)
			if err != nil {
				done()
				select {
				case <-ctx.Done():
				case <-time.After(100 * time.Millisecond): // until keep has seen it
					continue
				}
				return nil, nil, fmt.Errorf("the connection to %s was lost: %w", t.Name, err)
			}
			stop := context.AfterFunc(ctx, func() { st.Close() })
			defer stop()
			if err := termd.OpenStream(st, termd.KindSSH, nil); err != nil {
				st.Close()
				done()
				return nil, nil, err
			}
			return st, done, nil
		}
		select {
		case <-changed:
		case <-t.ctx.Done():
			return nil, nil, denied("no_such_worker")
		case <-ctx.Done():
			return nil, nil, fmt.Errorf("%s cannot be reached", t.Name)
		}
	}
}

func (t *tunnel) connected() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.session != nil
}

// workerName is the name of the worker that host names, "" when it is no
// worker's.
func workerName(host string) string {
	name, ok := strings.CutSuffix(strings.TrimSuffix(strings.ToLower(host), "."), workerDomain)
	if !ok {
		return ""
	}
	return name
}

// setWorkers replaces the tunnels of b by those of ws; s.mu is held.
func (s *Server) setWorkers(b *box, ws []WorkerState) {
	next := map[string]*tunnel{}
	for _, w := range ws {
		if t := b.workers[w.Name]; t != nil && t.same(w) {
			next[w.Name] = t
			t.mu.Lock()
			t.Ends = w.Ends
			t.mu.Unlock()
			t.count(w, s.ledger)
		} else {
			next[w.Name] = newTunnel(w, s.dialWorker, s.ledger)
		}
	}
	for name, t := range b.workers {
		if next[name] != t {
			t.end() // and with it its session and what uses it
			if t.most.Load() > 0 {
				_, _ = s.ledger.settle(t) // Iwato may ask for it next; settling tells of an error
			}
		}
	}
	b.workers = next
}

// workers tells which are connected, by sandbox and name.
func (s *Server) workers() map[string]map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]map[string]bool{}
	for id, b := range s.boxes {
		for name, t := range b.workers {
			if out[id] == nil {
				out[id] = map[string]bool{}
			}
			out[id][name] = t.connected()
		}
	}
	return out
}

// join copies both ways until both have ended, or the worker's traffic is used
// up.
func (t *tunnel) join(c *netproto.Stream, st *mux.Stream) {
	defer c.Close()
	defer st.Close()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		if _, err := io.Copy(st, limited{c, t}); err != nil {
			st.Close()
			return
		}
		_ = st.CloseWrite()
	}()
	_, err := io.Copy(c, limited{st, t})
	if err == nil {
		select {
		case <-sent:
		default: // an SSH server is not the first to end it
			t.broke(errEarly)
		}
	} else if t.full() {
		t.broke(errCarried)
	}
	if err != nil || c.CloseWrite() != nil {
		c.Close()
	}
	<-sent
}
