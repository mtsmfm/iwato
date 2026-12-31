//go:build linux

package netd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"iwato/internal/hostcheck"
	"iwato/internal/netproto"
	"iwato/internal/policy"
)

// looks answers from what a test says of the names.
type looks struct {
	mu      sync.Mutex
	asked   []string
	blocked string
	young   string
	failing string
	wait    chan struct{}
}

func (l *looks) ask(name string) {
	l.mu.Lock()
	l.asked = append(l.asked, name)
	l.mu.Unlock()
	if l.wait != nil {
		<-l.wait
	}
}

func (l *looks) Filter(_ context.Context, name string) string {
	l.ask("filter " + name)
	switch name {
	case l.blocked:
		return hostcheck.Blocked
	case l.failing:
		return hostcheck.Unknown
	}
	return hostcheck.Clean
}

func (l *looks) Registered(_ context.Context, name string) (time.Time, error) {
	l.ask("registered " + name)
	switch name {
	case l.young:
		return time.Now().Add(-29 * 24 * time.Hour), nil
	case l.failing:
		return time.Time{}, errors.New("timeout")
	case "example.jp":
		return time.Time{}, hostcheck.ErrNoDate
	}
	return time.Now().Add(-31 * 24 * time.Hour), nil
}

func (l *looks) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.asked)
}

func TestGuard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &looks{blocked: "bad.github.io", young: "young.com", failing: "down.com"}
		g := newGuard(l)
		slots := make(chan struct{}, 1)
		check := func(host string) string {
			t.Helper()
			why, err := g.check(t.Context(), slots, host)
			if err != nil {
				t.Fatal(err)
			}
			return why
		}
		for host, want := range map[string]string{
			"old.com": "", "www.example.jp": "", "good.github.io": "", "down.com": "",
			"bad.github.io": "malware", "a.young.com": "30 days", "nas.lan": "public", "metadata.google.internal": "public",
		} {
			if why := check(host); (why == "") != (want == "") || !strings.Contains(why, want) {
				t.Errorf("%s: %q", host, why)
			}
		}
		// Nothing is asked again until it is due: a failure soon, the rest later.
		n := l.count()
		time.Sleep(guardRetry)
		check("bad.github.io")
		check("www.example.jp")
		if l.count() != n {
			t.Error("asked again")
		}
		if check("down.com"); l.count() != n+2 {
			t.Error("a failure is kept")
		}
		time.Sleep(guardKeep)
		if check("old.com"); l.count() != n+4 {
			t.Error("an answer is kept for ever")
		}
		for i := range guardEntries + 1 {
			check(fmt.Sprintf("h%d.com", i))
		}
		if len(g.known) > guardEntries {
			t.Error(len(g.known), "kept")
		}
		check("bad.github.io")
		for i := range guardEntries + 1 {
			check(fmt.Sprintf("i%d.com", i))
		}
		if v := g.find("bad.github.io"); v == nil || v.reason == "" {
			t.Error("many hosts make it forget a bad one")
		}
	})
}

// TestGuardSlow: one lookup answers all that wait for the name, and outlives
// the connection that began it; a sandbox waits for its own lookups only.
func TestGuardSlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &looks{wait: make(chan struct{})}
		g := newGuard(l)
		slots, other := make(chan struct{}, 1), make(chan struct{}, 1)
		ctx, cancel := context.WithCancel(t.Context())
		results := make(chan error, 4)
		ask := func(ctx context.Context, slots chan struct{}, host string) {
			go func() {
				_, err := g.check(ctx, slots, host)
				results <- err
			}()
			synctest.Wait()
		}
		ask(ctx, slots, "a.com")
		ask(t.Context(), slots, "a.com")
		cancel()
		if err := <-results; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		ask(t.Context(), slots, "b.com")
		if n := l.count(); n != 2 {
			t.Error(n, "lookups: more than the sandbox's one at once")
		}
		ask(t.Context(), other, "c.com")
		if n := l.count(); n != 4 {
			t.Error(n, "lookups: another sandbox has to wait")
		}
		close(l.wait)
		for range 3 {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		if l.count() != 6 {
			t.Error(l.asked)
		}
	})
}

// hung is services that do not answer but that bad.com is bad.
type hung struct{}

func (hung) Filter(_ context.Context, name string) string {
	if name == "bad.com" {
		return hostcheck.Blocked
	}
	time.Sleep(4 * time.Second)
	return hostcheck.Unknown
}

func (hung) Registered(ctx context.Context, _ string) (time.Time, error) {
	time.Sleep(4 * time.Second)
	return time.Time{}, errors.Join(ctx.Err(), errors.New("timeout"))
}

// TestGuardHung: a host passes once its own lookups failed, never because it
// had to wait for others'.
func TestGuardHung(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g, slots := newGuard(hung{}), make(chan struct{}, 1)
		began := time.Now()
		if why, _ := g.check(t.Context(), slots, "bad.com"); why == "" || time.Since(began) != 0 {
			t.Error("waits for the registry, or passes a bad host", time.Since(began))
		}
		if why, err := g.check(t.Context(), slots, "www.down.com"); why != "" || err != nil || time.Since(began) != 8*time.Second {
			t.Error(why, err, time.Since(began))
		}
		slots <- struct{}{}
		ctx, cancel := context.WithTimeout(t.Context(), reachWait)
		defer cancel()
		if _, err := g.check(ctx, slots, "queued.com"); err == nil {
			t.Error("passes without a lookup")
		}
	})
}

// TestOpenNetwork connects to what the guard passes, and never through what a
// rule allowed until now.
func TestOpenNetwork(t *testing.T) {
	s, ask, servers := start(t, stallWait)
	l := &looks{blocked: "bad.com"}
	s.guard.look = l
	open := map[string]policy.Rule{policy.OpenNetworkRuleName: {}}
	set := func(rules map[string]policy.Rule) {
		p, dropped := policy.CompileSnapshot(rules, policy.SnapshotOptions{})
		if len(dropped) > 0 {
			t.Fatal(dropped)
		}
		s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: p})
	}
	set(open)
	web := func(host string) netproto.Request {
		q := request(host)
		q.Port = 443
		return q
	}
	dial := s.dial // to the test's server, on its port
	s.dial = func(ctx context.Context, to netip.AddrPort) (*net.TCPConn, error) {
		return dial(ctx, netip.AddrPortFrom(to.Addr(), 5432))
	}
	var r *netproto.Reply
	if _, err := ask(web("bad.com")); !errors.As(err, &r) || r.Code != netproto.CodeDenied || !strings.Contains(r.Message, "malware") {
		t.Error(err)
	}
	if b := s.advisor.denials("box"); len(b) != 1 || b[0].Host != "bad.com" {
		t.Error(b)
	}
	c, err := ask(web("good.com"))
	if err != nil {
		t.Fatal(err)
	}
	<-servers
	set(open)
	for end := time.Now().Add(5 * time.Second); s.connections()["box"] > 1 && time.Now().Before(end); { // the refused one leaves after its answer
		time.Sleep(time.Millisecond)
	}
	if s.connections()["box"] != 1 {
		t.Error("the same policy ended it")
	}
	// Named by a rule, it is not checked; without the rule, it was not.
	named := map[string]policy.Rule{policy.OpenNetworkRuleName: {}, "bad": {Name: "bad", Binaries: []policy.Binary{{Path: "/**"}}, Endpoints: []policy.Endpoint{{Host: "bad.com", Port: 443}}}}
	set(named)
	b, err := ask(web("bad.com"))
	if err != nil {
		t.Fatal(err)
	}
	<-servers
	set(open)
	if _, err := b.Read(make([]byte, 1)); err == nil {
		t.Error("the connection that was not checked stays")
	}
	set(nil)
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("the open network's connection stays")
	}
}
