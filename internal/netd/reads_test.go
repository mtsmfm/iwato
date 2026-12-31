//go:build linux

package netd

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"iwato/internal/policy"
)

// TestReads: a host that no rule names is read from, without what the program
// adds, and gets nothing else.
func TestReads(t *testing.T) {
	var seen atomic.Pointer[http.Request]
	s, client, _ := inspected(t, true, func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Clone(context.Background()))
		http.SetCookie(w, &http.Cookie{Name: "a", Value: "b"})
	})
	l := &looks{}
	s.guard.look = l
	mode := func(names ...string) {
		rules := map[string]policy.Rule{}
		for _, n := range names {
			rules[n] = policy.Rule{Binaries: []policy.Binary{{Path: "/**"}}, Endpoints: []policy.Endpoint{{Host: n, Port: 443}}}
		}
		p, dropped := policy.CompileSnapshot(rules, policy.SnapshotOptions{})
		if len(dropped) > 0 {
			t.Fatal(dropped)
		}
		s.mu.Lock()
		ca := s.boxes["box"].ca
		s.mu.Unlock()
		s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: p, ca: ca})
	}
	ask := func(method, url, body string, headers ...string) (int, string) {
		t.Helper()
		seen.Store(nil)
		var in io.Reader
		if body != "" {
			in = strings.NewReader(body)
		}
		r, _ := http.NewRequest(method, url, in)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	const url = "https://a.com/docs?q=1"
	mode(policy.ReadNetworkRuleName)
	if code, _ := ask("GET", "https://A.com/docs?q=1", "", "Cookie", "secret", "X-Data", "secret", "Referer", "secret", "Range", "bytes=0-1"); code != 200 {
		t.Fatal(code)
	}
	got := seen.Load()
	if h := got.Header; got.Host != "a.com" || h.Get("Cookie")+h.Get("X-Data")+h.Get("Referer") != "" || h.Get("Range") != "bytes=0-1" || got.URL.RawQuery != "q=1" {
		t.Error(got.Host, got.URL, h)
	}
	r, _ := http.NewRequest("GET", url, nil)
	r.Header.Set("Trailer", "X-Secret")
	if res, err := client.Do(r); err != nil || res.StatusCode != 200 {
		t.Fatal(res, err)
	}
	if got := seen.Load(); len(got.Trailer) != 0 {
		t.Error("trailers' names are sent", got.Trailer)
	}
	for _, c := range [][]string{{"POST", "", "only_reads"}, {"GET", "body", "only_reads"}, {"DELETE", "", "only_reads"}, {"GET", "", "only_anonymous_reads", "Authorization", "Bearer x"}} {
		if code, b := ask(c[0], url, c[1], c[3:]...); code != 403 || !strings.Contains(b, c[2]) || seen.Load() != nil {
			t.Error(c, code, b, seen.Load() != nil)
		}
	}
	if d := s.advisor.denials("box"); !slices.ContainsFunc(d, func(b Blocked) bool { return b.Method == "POST" && b.Path == "/docs" }) {
		t.Error("the owner is not told what was refused", d)
	}
	s.mu.Lock()
	s.boxes["box"].sent.bytes = readLimit - 100
	s.mu.Unlock()
	if code, b := ask("GET", "https://a.com/"+strings.Repeat("x", 100), ""); code != 403 || !strings.Contains(b, "read_limit") || seen.Load() != nil {
		t.Error(code, b)
	}
	if code, _ := ask("GET", url, ""); code != 200 {
		t.Error("what fits does not pass any more", code)
	}
	// A program that does not take the sandbox's certificate, and one that does
	// not speak HTTP.
	uninspectable := func() bool {
		return slices.ContainsFunc(s.advisor.denials("box"), func(b Blocked) bool { return b.Host == "b.com" && b.Reason == "not_inspectable" })
	}
	dial := client.Transport.(*http.Transport).DialContext
	for _, talk := range []func(net.Conn){
		func(c net.Conn) { _ = tls.Client(c, &tls.Config{ServerName: "b.com"}).Handshake() },
		func(c net.Conn) { _, _ = io.WriteString(c, "SSH-2.0-test\r\n\r\n"); _, _ = io.ReadAll(c) },
	} {
		s.advisor = newAdvisor("")
		c, err := dial(t.Context(), "tcp", "b.com:443")
		if err != nil {
			t.Fatal(err)
		}
		talk(c)
		c.Close()
		for until := time.Now().Add(5 * time.Second); !uninspectable(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(until) {
				t.Fatal("the owner is not told of a connection that cannot be inspected")
			}
		}
	}
	// The open network keeps the connection, a stricter policy does not.
	mode(policy.OpenNetworkRuleName)
	if code, _ := ask("POST", url, "body"); code != 200 {
		t.Error(code)
	}
	mode("b.example")
	seen.Store(nil)
	if res, err := client.Get(url); err == nil && res.StatusCode != 403 || seen.Load() != nil { // refused, or the connection is cut first
		t.Error("no mode, and still read")
	}
}

func TestReadsBlocked(t *testing.T) {
	s, client, _ := inspected(t, true, func(http.ResponseWriter, *http.Request) { t.Error("a bad host was asked") })
	s.guard.look = &looks{blocked: "a.com"}
	p, _ := policy.CompileSnapshot(map[string]policy.Rule{policy.ReadNetworkRuleName: {}}, policy.SnapshotOptions{})
	s.mu.Lock()
	ca := s.boxes["box"].ca
	s.mu.Unlock()
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: p, ca: ca})
	res, err := client.Get("https://a.com/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); res.StatusCode != 403 || !strings.Contains(string(b), "malware") {
		t.Error(res.StatusCode, string(b))
	}
}

// TestReadLimit: the limit is for all hosts together, repeats are nearly free,
// and it is full again after a day.
func TestReadLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s sent
		for i := range 1000 {
			if !s.add(time.Now(), []string{"a.example", "/", "agent"}) {
				t.Fatal("repeats are counted", i)
			}
		}
		n := 0
		for s.add(time.Now(), []string{fmt.Sprintf("%06d.example", n), strings.Repeat("x", 1000) + fmt.Sprint(n)}) {
			n++
		}
		if n < 200 || n > readLimit/1000 {
			t.Error(n)
		}
		time.Sleep(readWindow)
		if !s.add(time.Now(), []string{strings.Repeat("y", 1000)}) {
			t.Error("not full again")
		}
		// Words sent before, in an order that says something.
		if s.add(time.Now(), slices.Repeat([]string{"y"}, readLimit/readCost)) {
			t.Error("any number of repeats passes")
		}
	})
}
