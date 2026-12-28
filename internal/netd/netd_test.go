//go:build linux

package netd

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iwato/internal/netproto"
	"iwato/internal/policy"
)

const public = "93.184.215.14" // where the names of these tests are

func snapshot(hosts ...string) *policy.Snapshot {
	rules := map[string]policy.Rule{}
	for _, h := range hosts {
		rules[h] = policy.Rule{Name: h, Binaries: []policy.Binary{{Path: "/**"}}, Endpoints: []policy.Endpoint{{Host: h, Port: 5432}}}
	}
	s, _ := policy.CompileSnapshot(rules, policy.SnapshotOptions{})
	return s
}

// start serves with every address being a listener of the test's, and returns
// what a relay does to ask and the server's side of the connections.
func start(t *testing.T, stall time.Duration) (s *Server, ask func(netproto.Request) (*net.UnixConn, error), servers chan *net.TCPConn) {
	t.Helper()
	tl, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	servers = make(chan *net.TCPConn, 8)
	go func() {
		for {
			c, err := tl.Accept()
			if err != nil {
				return
			}
			servers <- c.(*net.TCPConn)
		}
	}()
	s = NewServer()
	s.goneCheck = 50 * time.Millisecond
	s.resolve = func(_ context.Context, h string) ([]netip.Addr, error) {
		if h == "private.example" {
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr(public)}, nil
	}
	dial := dialer(stall)
	s.dial = func(ctx context.Context, to netip.AddrPort) (*net.TCPConn, error) {
		if to != netip.MustParseAddrPort(public+":5432") {
			t.Errorf("connected to %s", to)
		}
		return dial(ctx, netip.MustParseAddrPort(tl.Addr().String()))
	}
	path := filepath.Join(t.TempDir(), "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve(ln) }()
	t.Cleanup(func() { ln.Close(); tl.Close() })
	return s, func(q netproto.Request) (*net.UnixConn, error) {
		c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		return c, netproto.Start(c, q)
	}, servers
}

func request(host string) netproto.Request {
	return netproto.Request{Sandbox: "box", Secret: "sesame", Run: "r", Kind: netproto.KindConnect, Host: host, Port: 5432}
}

// open is the number of the sandbox's connections once it is n, or after a while.
func open(s *Server, n int) int {
	for range 100 {
		s.mu.Lock()
		got := len(s.boxes["box"].streams)
		s.mu.Unlock()
		if got == n {
			return n
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.boxes["box"].streams)
}

func TestRequests(t *testing.T) {
	s, ask, servers := start(t, stallWait)
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: snapshot("db.example", "private.example")})
	s.Set(Sandbox{ID: "bare", Policy: snapshot("db.example")})
	for name, c := range map[string]struct {
		change func(*netproto.Request)
		code   string
	}{
		"another secret":    {func(q *netproto.Request) { q.Secret = "x" }, netproto.CodeInvalid},
		"no secret":         {func(q *netproto.Request) { q.Sandbox, q.Secret = "bare", "" }, netproto.CodeInvalid},
		"another sandbox":   {func(q *netproto.Request) { q.Sandbox = "x" }, netproto.CodeInvalid},
		"another kind":      {func(q *netproto.Request) { q.Kind = "x" }, netproto.CodeInvalid},
		"a host not named":  {func(q *netproto.Request) { q.Host = "x.example" }, netproto.CodeDenied},
		"another port":      {func(q *netproto.Request) { q.Port = 22 }, netproto.CodeDenied},
		"a private address": {func(q *netproto.Request) { q.Host = "private.example" }, netproto.CodeDenied},
	} {
		q := request("db.example")
		c.change(&q)
		var r *netproto.Reply
		if _, err := ask(q); !errors.As(err, &r) || r.Code != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}
	c, err := ask(request("db.example"))
	if err != nil {
		t.Fatal(err)
	}
	server := <-servers
	// The program's end reaches the server, which can still answer.
	_, _ = c.Write([]byte("question"))
	_ = c.CloseWrite()
	if b, err := io.ReadAll(server); err != nil || string(b) != "question" {
		t.Errorf("the server got %q %v", b, err)
	}
	time.Sleep(3 * s.goneCheck)
	_, _ = server.Write([]byte("answer"))
	server.Close()
	if b, err := io.ReadAll(c); err != nil || string(b) != "answer" {
		t.Errorf("the program got %q %v", b, err)
	}
	if n := open(s, 0); n != 0 {
		t.Errorf("%d connections left", n)
	}
}

func TestPolicyChange(t *testing.T) {
	s, ask, servers := start(t, stallWait)
	both := snapshot("a.example", "b.example")
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: both})
	a, err := ask(request("a.example"))
	if err != nil {
		t.Fatal(err)
	}
	serverA := <-servers
	b, err := ask(request("b.example"))
	if err != nil {
		t.Fatal(err)
	}
	serverB := <-servers
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: snapshot("b.example")})
	if _, err := io.ReadAll(serverA); err == nil {
		t.Error("the server of a cut connection sees an end, not an error")
	}
	if _, err := a.Read(make([]byte, 1)); err == nil {
		t.Error("a is still open")
	}
	_, _ = serverB.Write([]byte("x"))
	if _, err := io.ReadFull(b, make([]byte, 1)); err != nil {
		t.Error("b was cut:", err)
	}
	s.Remove("box")
	if _, err := b.Read(make([]byte, 1)); err == nil {
		t.Error("b outlived its sandbox")
	}
}

// TestStalledServer: a server that has finished sending and takes nothing more
// does not keep the connection of a program that left amid an upload.
func TestStalledServer(t *testing.T) {
	s, ask, servers := start(t, time.Second)
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: snapshot("db.example")})
	c, err := ask(request("db.example"))
	if err != nil {
		t.Fatal(err)
	}
	server := <-servers
	defer server.Close()
	_ = server.CloseWrite()
	_ = c.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
	if _, err := io.Copy(c, strings.NewReader(strings.Repeat("x", 64<<20))); err == nil {
		t.Fatal("the upload did not stall")
	}
	c.Close()
	if n := open(s, 0); n != 0 {
		t.Errorf("%d connections left", n)
	}
}

// TestRelayLeft: neither does a silent one.
func TestRelayLeft(t *testing.T) {
	s, ask, servers := start(t, stallWait)
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: snapshot("db.example")})
	c, err := ask(request("db.example"))
	if err != nil {
		t.Fatal(err)
	}
	defer (<-servers).Close()
	c.Close()
	if n := open(s, 0); n != 0 {
		t.Errorf("%d connections left", n)
	}
}
