//go:build linux

package netd

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"iwato/internal/mux"
	"iwato/internal/netproto"
	"iwato/internal/termd"
	"iwato/internal/worker"
)

func TestWorkers(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	owner, config, err := worker.Pair(1)
	if err != nil {
		t.Fatal(err)
	}
	var last atomic.Pointer[io.ReadWriteCloser]
	var lines atomic.Int32
	var full atomic.Bool
	lease := worker.NewLeased()
	// The worker's side: a daemon that echoes instead of speaking SSH.
	go func() {
		_ = config.Serve(ln, func(rw io.ReadWriteCloser) {
			if lines.Add(1) == 1 {
				last.Store(&rw) // the tunnel's
			}
			defer lines.Add(-1)
			lease.Serve(rw, func(st *mux.Stream) {
				r := bufio.NewReader(st)
				if kind, _, _ := termd.ReadMessage(r); kind == termd.KindSSH {
					_ = termd.WriteMessage(st, termd.KindReady, nil)
					_, _ = io.Copy(st, r)
				}
				_ = st.CloseWrite()
			})
		})
	}()

	s, ask, _ := start(t, stallWait)
	public := netip.MustParseAddrPort("203.0.113.5:41234")
	s.dialWorker = func(ctx context.Context, to netip.AddrPort) (net.Conn, error) {
		if to != public {
			t.Errorf("connected to %s", to)
		}
		if full.Load() {
			return nil, errors.New("refused")
		}
		return new(net.Dialer).DialContext(ctx, "tcp", ln.Addr().String())
	}
	box := Sandbox{ID: "box", Secret: "sesame", Policy: snapshot("a.example"), Workers: []WorkerState{{Name: "worker-1", Address: public, Owner: owner, Ends: time.Now().Add(time.Hour)}}}
	s.Set(box)
	s.Set(Sandbox{ID: "other", Secret: "sesame", Policy: snapshot("*.iwato.internal")})
	t.Cleanup(func() { s.Remove("box"); s.Remove("other") })

	to := func(sandbox, host string, port uint16) (*netproto.Stream, error) {
		return ask(netproto.Request{Sandbox: sandbox, Secret: "sesame", Kind: netproto.KindConnect, Host: host, Port: port})
	}
	echo := func() {
		t.Helper()
		c, err := to("box", "Worker-1.iwato.internal", 22)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Write([]byte("hi"))
		_ = c.CloseWrite()
		if b, err := io.ReadAll(c); string(b) != "hi" || err != nil {
			t.Fatalf("%q %v", b, err)
		}
	}
	echo()
	if !s.workers()["box"]["worker-1"] {
		t.Error("the worker is not told as connected")
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		s.mu.Lock()
		sp := s.boxes["box"].workers["worker-1"].measured()
		s.mu.Unlock()
		if sp != nil && sp.Upload > 0 {
			break
		} else if sp != nil || time.Now().After(end) {
			t.Fatal("its speed was not measured", sp)
		}
	}
	// Only the sandbox that has it, and only SSH; a rule changes nothing.
	for _, q := range []struct {
		box, host string
		port      uint16
	}{{"other", "worker-1.iwato.internal", 22}, {"other", "worker-1.iwato.internal", 5432}, {"box", "worker-2.iwato.internal", 22}, {"box", "worker-1.iwato.internal", 80}} {
		_, err := to(q.box, q.host, q.port)
		if r := (*netproto.Reply)(nil); !errors.As(err, &r) || r.Code != netproto.CodeDenied {
			t.Errorf("%v: %v", q, err)
		}
	}

	// A broken tunnel is opened again.
	(*last.Load()).Close()
	time.Sleep(100 * time.Millisecond)
	s.mu.Lock()
	n, why := s.boxes["box"].workers["worker-1"].broken()
	s.mu.Unlock()
	if n == 0 || why.Why == "" {
		t.Error("the break is not told")
	}
	echo()

	// Each SSH connection beside another has a line of its own, for as long as
	// it lasts, and the tunnel's is used again.
	open := func() *netproto.Stream {
		t.Helper()
		c, err := to("box", "worker-1.iwato.internal", 22)
		if err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 2)
		_, _ = c.Write([]byte("ok"))
		if _, err := io.ReadFull(c, b); err != nil {
			t.Fatal(err)
		}
		return c
	}
	has := func(n int32) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); lines.Load() != n; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%d lines, not %d", lines.Load(), n)
			}
		}
	}
	s.mu.Lock()
	tun := s.boxes["box"].workers["worker-1"]
	s.mu.Unlock()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) { // the last echo's end
		tun.mu.Lock()
		busy := tun.busy
		tun.mu.Unlock()
		if !busy {
			break
		}
	}
	one := open()
	has(1)
	two, three := open(), open()
	has(3)
	one.Close()
	two.Close()
	has(2)
	time.Sleep(100 * time.Millisecond)
	one = open()
	has(2)
	one.Close()
	three.Close()
	has(1)
	// Without a way to another line, the tunnel's has room.
	one = open()
	full.Store(true)
	open().Close()
	full.Store(false)
	one.Close()

	// Once the traffic is used up, its connections end and none is opened, until
	// there is more.
	one = open()
	box.Workers[0].Most = tun.carried.Load() + 1
	s.Set(box)
	if sums, err := s.carried(); err != nil || sums[CarriedKey(owner)] == 0 {
		t.Error("the traffic is not told", err)
	}
	_, _ = one.Write(make([]byte, 1000))
	_, _ = one.Write(make([]byte, 1000))
	_ = one.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := io.Copy(io.Discard, one); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("goes on past its traffic:", n, err)
	}
	one.Close()
	if _, err := to("box", "worker-1.iwato.internal", 22); err == nil || !strings.Contains(err.Error(), "traffic_used_up") {
		t.Error("opened past its traffic:", err)
	}
	box.Workers[0].Most, box.Workers[0].Carried = 1<<40, 1<<30
	s.Set(box)
	echo()
	if sums, err := s.carried(); err != nil || sums[CarriedKey(owner)] <= 1<<30 {
		t.Error("what was carried before is not counted:", sums, err)
	}
	// Far past it, the tunnel is not opened again until there is more.
	box.Workers[0].Most = 1
	s.Set(box)
	(*last.Load()).Close()
	time.Sleep(1500 * time.Millisecond)
	if s.workers()["box"]["worker-1"] {
		t.Error("a worker that sends on and on stays connected")
	}
	box.Workers[0].Most = 1 << 40
	s.Set(box)
	echo()
	// Returned, its last bytes are told at once.
	s.mu.Lock()
	gone := s.boxes["box"].workers["worker-1"]
	s.mu.Unlock()
	gone.carried.Add(1 << 35)
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: snapshot("a.example")})
	if sums, err := s.carried(); err != nil || sums[CarriedKey(owner)] < 1<<35 {
		t.Error("the last bytes are not told:", sums, err)
	}
	box.Workers[0].Most = 0
	s.Set(box)

	// A policy change leaves its connections; taking the worker away ends them.
	c, err := to("box", "worker-1.iwato.internal", 22)
	if err != nil {
		t.Fatal(err)
	}
	box.Policy = snapshot("b.example")
	s.Set(box)
	b := make([]byte, 2)
	_, _ = c.Write([]byte("ok"))
	if _, err := io.ReadFull(c, b); err != nil {
		t.Fatalf("after a policy change: %v", err)
	}
	// An end that has come ends the worker, also over a tunnel opened later.
	box.Workers = []WorkerState{{Name: "worker-1", Address: public, Owner: owner, Ends: time.Now()}}
	s.Set(box)
	select {
	case <-lease.Over:
		t.Error("over before it was told")
	default:
	}
	(*last.Load()).Close()
	select {
	case <-lease.Over:
	case <-time.After(10 * time.Second):
		t.Error("the worker goes on after its rental")
	}
	if c, err = to("box", "worker-1.iwato.internal", 22); err != nil {
		t.Fatal(err)
	}
	box.Workers = nil
	s.Set(box)
	if _, err := c.Read(b); err == nil {
		t.Error("the connection goes on without its worker")
	}
	if _, err := to("box", "worker-1.iwato.internal", 22); err == nil {
		t.Error("a returned worker is reached")
	}
}
