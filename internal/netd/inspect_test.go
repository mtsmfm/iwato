//go:build linux

package netd

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"iwato/internal/netproto"
	"iwato/internal/policy"
)

func testCA(t *testing.T) (cert, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Iwato test"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := x509.MarshalPKCS8PrivateKey(k)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}))
}

// inspected serves handler as every host over TLS, to a sandbox with the
// endpoints, and returns the program's HTTP client.
func inspected(t *testing.T, h2 bool, handler http.HandlerFunc, eps ...policy.Endpoint) (*Server, *http.Client, func(...policy.Endpoint)) {
	t.Helper()
	return inspectedBy(t, h2, true, handler, eps...)
}

func inspectedBy(t *testing.T, h2, serverH2 bool, handler http.HandlerFunc, eps ...policy.Endpoint) (s *Server, client *http.Client, set func(...policy.Endpoint)) {
	t.Helper()
	s, ask, _ := start(t, stallWait)
	serverCA, serverKey := testCA(t)
	server, err := newAuthority(serverCA, serverKey)
	if err != nil {
		t.Fatal(err)
	}
	up := httptest.NewUnstartedServer(handler)
	up.EnableHTTP2 = serverH2
	up.TLS = &tls.Config{GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) { return server.certificate(h.ServerName) }}
	up.StartTLS()
	t.Cleanup(up.Close)
	s.roots = x509.NewCertPool()
	s.roots.AppendCertsFromPEM([]byte(serverCA))
	dial := dialer(stallWait)
	s.dial = func(ctx context.Context, _ netip.AddrPort) (*net.TCPConn, error) {
		return dial(ctx, netip.MustParseAddrPort(up.Listener.Addr().String()))
	}
	ca, key := testCA(t)
	box, err := newAuthority(ca, key)
	if err != nil {
		t.Fatal(err)
	}
	set = func(eps ...policy.Endpoint) {
		for i := range eps {
			eps[i].Port, eps[i].Enforcement = 443, policy.EnforcementEnforce
			if eps[i].Host == "" {
				eps[i].Host = "a.example"
			}
		}
		p, dropped := policy.CompileSnapshot(map[string]policy.Rule{"r": {Binaries: []policy.Binary{{Path: "/**"}}, Endpoints: eps}}, policy.SnapshotOptions{})
		if len(dropped) > 0 {
			t.Fatal(dropped)
		}
		s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: p, ca: box})
	}
	set(eps...)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(ca))
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, ForceAttemptHTTP2: h2, DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
		q := request("a.example")
		if host, _, _ := net.SplitHostPort(addr); host != "" {
			q.Host = host
		}
		q.Port = 443
		c, err := ask(q)
		if err != nil {
			return nil, err
		}
		return c, nil
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return s, &http.Client{Transport: tr, Timeout: 20 * time.Second}, set
}

func rest(path string, access policy.AccessPreset) policy.Endpoint {
	return policy.Endpoint{Path: path, Protocol: "rest", Access: access}
}

func do(t *testing.T, c *http.Client, method, url, body string) (status int, answer string, h http.Header, proto int) {
	t.Helper()
	r, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Forwarded-For", "mine")
	res, err := c.Do(r)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Errorf("%s %s: %v", method, url, err)
	}
	return res.StatusCode, string(b), res.Header, res.ProtoMajor
}

func TestInspect(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%v", h2), func(t *testing.T) {
			_, c, _ := inspected(t, h2, func(w http.ResponseWriter, r *http.Request) {
				w.Header()["Date"], w.Header()["Content-Type"] = nil, nil
				b, _ := io.ReadAll(r.Body)
				fmt.Fprintf(w, "%s %s %s %s%s", r.Method, r.Host, r.RequestURI, r.Header.Get("X-Forwarded-For"), b)
			}, rest("/v1/**", policy.AccessReadOnly), policy.Endpoint{Path: "/graphql", Protocol: "graphql", Access: policy.AccessReadOnly})
			for _, q := range []struct {
				method, url, body string
				status            int
				answer            string
			}{
				{"GET", "https://a.example/v1/x%20y?a=1;b", "", 200, "GET a.example /v1/x%20y?a=1;b mine"},
				{"GET", "https://a.example/v1/a/../b", "", 200, "GET a.example /v1/b mine"},
				{"GET", "https://a.example/v1/../admin", "", 403, "policy_denied"},
				{"POST", "https://a.example/v1/x", "{}", 403, "method_not_allowed"},
				{"POST", "https://a.example/graphql", `{"query":"{a}"}`, 200, `POST a.example /graphql mine{"query":"{a}"}`},
				{"POST", "https://a.example/graphql", `{"query":"mutation{a}"}`, 403, "graphql_mutation_denied"},
				{"POST", "https://a.example/graphql", `{"query":"{a}"` + strings.Repeat(" ", policy.DefaultMaxBodyBytes) + "}", 403, "policy_denied"},
			} {
				status, answer, h, proto := do(t, c, q.method, q.url, q.body)
				if status != q.status || status == 200 && answer != q.answer || !strings.Contains(answer, q.answer) {
					t.Errorf("%s %s: %d %s", q.method, q.url, status, answer)
				}
				if status == 200 && (h["Date"] != nil || h["Content-Type"] != nil) {
					t.Errorf("added headers: %v", h)
				}
				if (proto == 2) != h2 {
					t.Errorf("HTTP/%d", proto)
				}
			}
			r, _ := http.NewRequest("GET", "https://a.example/v1/x", nil)
			r.Host = "b.example"
			res, err := c.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusMisdirectedRequest {
				t.Errorf("another host: %d", res.StatusCode)
			}
		})
	}
}

// TestInspectRevoke: a changed policy ends the requests it no longer allows,
// and only those, and holds for the next on the same connection.
func TestInspectRevoke(t *testing.T) {
	more := make(chan bool)
	_, c, set := inspected(t, true, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "first")
		w.(http.Flusher).Flush() // arrives while the answer goes on
		if r.URL.Path == "/b" {
			<-more
			fmt.Fprintln(w, "second")
			return
		}
		<-r.Context().Done()
	}, rest("/a", policy.AccessReadOnly), rest("/b", policy.AccessReadOnly))
	open := func(path string) *bufio.Reader {
		res, err := c.Get("https://a.example" + path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		r := bufio.NewReader(res.Body)
		if l, err := r.ReadString('\n'); l != "first\n" {
			t.Fatalf("%q %v", l, err)
		}
		return r
	}
	a, b := open("/a"), open("/b")
	set(rest("/b", policy.AccessReadOnly))
	if _, err := a.ReadByte(); err == nil || err == io.EOF {
		t.Error("the revoked request ended as", err)
	}
	more <- true
	if l, err := b.ReadString('\n'); l != "second\n" {
		t.Errorf("the other one: %q %v", l, err)
	}
	if status, _, _, _ := do(t, c, "GET", "https://a.example/a", ""); status != 403 {
		t.Errorf("the next one: %d", status)
	}
}

func TestInspectWebSocket(t *testing.T) {
	echo := func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		c.SetReadLimit(-1)
		for {
			kind, b, err := c.Read(r.Context())
			if err != nil || c.Write(r.Context(), kind, b) != nil {
				return
			}
		}
	}
	for access, want := range map[policy.AccessPreset]bool{policy.AccessReadWrite: true, policy.AccessReadOnly: false} {
		_, c, _ := inspected(t, false, echo, policy.Endpoint{Path: "/ws", Protocol: "websocket", Access: access})
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, "wss://a.example/ws", &websocket.DialOptions{HTTPClient: c})
		if err != nil {
			t.Fatal(err)
		}
		conn.SetReadLimit(-1)
		if err := conn.Ping(conn.CloseRead(ctx)); err != nil && want {
			t.Error("ping:", err)
		}
		conn.CloseNow()
		if conn, _, err = websocket.Dial(ctx, "wss://a.example/ws", &websocket.DialOptions{HTTPClient: c}); err != nil {
			t.Fatal(err)
		}
		conn.SetReadLimit(-1)
		ok := true
		for _, size := range []int{1, 200, 70000} { // each length's form
			sent := strings.Repeat("x", size)
			_ = conn.Write(ctx, websocket.MessageText, []byte(sent))
			_, b, err := conn.Read(ctx)
			ok = ok && err == nil && string(b) == sent
		}
		if ok != want {
			t.Errorf("access %v: echoed %v", access, ok)
		}
		conn.CloseNow()
		if status, _, _, _ := do(t, c, "GET", "https://a.example/ws", ""); status != 403 {
			t.Errorf("a plain request to a WebSocket: %d", status)
		}
	}
}

// TestInspectNotWebSocket: a request that only looks like a WebSocket's gets
// neither another protocol nor a plain answer.
func TestInspectNotWebSocket(t *testing.T) {
	upgrades := make(chan bool, 1)
	_, c, _ := inspected(t, false, func(w http.ResponseWriter, r *http.Request) {
		upgrades <- true
		fmt.Fprint(w, "content")
	}, policy.Endpoint{Path: "/**", Protocol: "websocket", Access: policy.AccessFull}, rest("/plain", policy.AccessReadOnly))
	for _, tc := range []struct {
		path    string
		upgrade []string
		status  int
		reaches bool
	}{
		{"/ws", []string{"websocket"}, 403, true},
		{"/plain", []string{"websocket"}, 200, true},
		{"/ws", []string{"h2c", "websocket"}, 403, false},
		{"/ws", []string{"h2c, websocket"}, 403, false},
	} {
		r, _ := http.NewRequest("GET", "https://a.example"+tc.path, nil)
		r.Header["Connection"], r.Header["Upgrade"] = []string{"Upgrade"}, tc.upgrade
		res, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		reached := false
		select {
		case <-upgrades:
			reached = true
		default:
		}
		if res.StatusCode != tc.status || (string(b) == "content") != (tc.status == 200) || reached != tc.reaches {
			t.Errorf("%s %q: %d %s, reached the server: %v", tc.path, tc.upgrade, res.StatusCode, b, reached)
		}
	}
}

// TestInspectBody: an endpoint that does not read bodies takes a long one where
// another that does covers the path, and an answer may come amid the upload.
func TestInspectBody(t *testing.T) {
	_, c, set := inspected(t, false, func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).EnableFullDuplex()
		w.(http.Flusher).Flush()
		n, err := io.Copy(io.Discard, r.Body)
		fmt.Fprint(w, n, err)
	}, policy.Endpoint{Path: "/**", Protocol: "graphql", Access: policy.AccessFull}, rest("/upload/**", policy.AccessFull))
	const size = 3 << 20
	if status, answer, _, _ := do(t, c, "POST", "https://a.example/upload/x", strings.Repeat("x", size)); status != 200 || answer != fmt.Sprint(size, nil) {
		t.Errorf("%d %s", status, answer)
	}
	// The next part is sent once the answer has begun; not possible where the
	// policy reads the body first.
	set(rest("/upload/**", policy.AccessFull))
	r, w := io.Pipe()
	q, _ := http.NewRequest("POST", "https://a.example/upload/x", r)
	go func() { _, _ = w.Write([]byte("begin")) }()
	res, err := c.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	go func() {
		_, _ = w.Write([]byte("and more"))
		w.Close()
	}()
	if b, err := io.ReadAll(res.Body); err != nil || string(b) != fmt.Sprint(13, nil) {
		t.Errorf("%q %v", b, err)
	}
}

// TestInspectConnectionHeader: a header that is not passed on does not decide.
func TestInspectConnectionHeader(t *testing.T) {
	_, c, _ := inspected(t, false, func(w http.ResponseWriter, r *http.Request) {}, policy.Endpoint{Path: "/graphql", Protocol: "graphql", Access: policy.AccessFull})
	for connection, want := range map[string]int{"keep-alive": 200, "content-type": 403} {
		r, _ := http.NewRequest("POST", "https://a.example/graphql", strings.NewReader(`{"query":"{a}"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Connection", connection)
		res, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("Connection: %s: %d", connection, res.StatusCode)
		}
	}
}

// TestInspectClose: the end of a plain connection waits for a program that is
// slow to read, and a WebSocket's server that leaves is noticed.
func TestInspectClose(t *testing.T) {
	const size = 2 << 20
	s, ask, servers := start(t, stallWait)
	ca, key := testCA(t)
	box, _ := newAuthority(ca, key)
	p, _ := policy.CompileSnapshot(map[string]policy.Rule{"r": {Binaries: []policy.Binary{{Path: "/**"}}, Endpoints: []policy.Endpoint{
		{Host: "db.example", Port: 5432, Path: "/a", Protocol: "rest", Access: policy.AccessFull}, {Host: "db.example", Port: 5432, Path: "/ws", Protocol: "websocket", Access: policy.AccessFull}}}}, policy.SnapshotOptions{})
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: p, ca: box})
	open := func(head, answer string) *netproto.Stream {
		c, err := ask(request("db.example"))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Write([]byte(head + "Host: db.example:5432\r\n\r\n"))
		server := <-servers
		if _, err := http.ReadRequest(bufio.NewReader(server)); err != nil {
			t.Fatal(err)
		}
		_, _ = server.Write([]byte(answer))
		server.Close()
		return c
	}
	c := open("GET /a HTTP/1.1\r\nConnection: close\r\n", fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", size)+strings.Repeat("x", size))
	time.Sleep(1500 * time.Millisecond)
	if b, err := io.ReadAll(c); err != nil || len(b) < size {
		t.Errorf("%d bytes, %v", len(b), err)
	}
	c = open("GET /ws HTTP/1.1\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n", "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	if b, err := io.ReadAll(c); err != nil || !strings.HasPrefix(string(b), "HTTP/1.1 101 ") {
		t.Errorf("%q %v", b, err)
	}
}

// TestInspectGrant: a private address granted to one path does not serve
// another over the same connection.
func TestInspectGrant(t *testing.T) {
	granted := rest("/lan/**", policy.AccessReadOnly)
	granted.AllowedIPs = []string{"10.0.0.0/8"}
	s, c, set := inspected(t, false, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/lan/wait" {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}, granted, rest("/web/**", policy.AccessReadOnly))
	s.resolve = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
	}
	for path, want := range map[string]int{"/lan/x": 200, "/web/x": 403} {
		if status, answer, _, _ := do(t, c, "GET", "https://a.example"+path, ""); status != want {
			t.Errorf("%s: %d %s", path, status, answer)
		}
	}
	// The path stays allowed, the address does not.
	res, err := c.Get("https://a.example/lan/wait")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	set(rest("/lan/**", policy.AccessReadOnly))
	if _, err := res.Body.Read(make([]byte, 1)); err == nil || err == io.EOF {
		t.Error("a request to an address that is not granted any more:", err)
	}
}

// TestInspectRevokeWhileDialing: a request whose address grant goes while it
// connects is not sent.
func TestInspectRevokeWhileDialing(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		granted := rest("/lan/**", policy.AccessFull)
		granted.AllowedIPs = []string{"10.0.0.0/8"}
		var got atomic.Int32
		s, c, set := inspected(t, h2, func(http.ResponseWriter, *http.Request) { got.Add(1) }, granted)
		s.resolve = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		}
		dial := s.dial
		s.dial = func(ctx context.Context, a netip.AddrPort) (*net.TCPConn, error) {
			set(rest("/lan/**", policy.AccessFull))
			return dial(ctx, a)
		}
		if status, answer, _, _ := do(t, c, "POST", "https://a.example/lan/x", "{}"); status == 200 {
			t.Errorf("h2=%v: %d %s", h2, status, answer)
		}
		time.Sleep(100 * time.Millisecond)
		if got.Load() != 0 {
			t.Errorf("h2=%v: the server got the request", h2)
		}
	}
}

// TestInspectEarlyAnswer: an answer amid an upload says that the connection
// closes, any other keeps it.
func TestInspectEarlyAnswer(t *testing.T) {
	_, c, _ := inspected(t, false, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/early" {
			_ = http.NewResponseController(w).EnableFullDuplex() // or it waits for the rest first
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
	}, rest("/**", policy.AccessFull))
	for path, want := range map[string]bool{"/early": true, "/whole": false} {
		r, w := io.Pipe()
		q, _ := http.NewRequest("POST", "https://a.example"+path, r)
		go func() {
			_, _ = w.Write([]byte("begin"))
			if !want {
				w.Close()
			}
		}()
		res, err := c.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		w.Close()
		if res.Close != want {
			t.Errorf("%s: %d, close %v", path, res.StatusCode, res.Close)
		}
	}
}

// TestInspectAnswerAmidUpload: an answer arrives whole while the program still
// uploads, for each version of HTTP on either side.
func TestInspectAnswerAmidUpload(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		for _, proto := range []string{"HTTP/1.1", "HTTP/2.0"} {
			t.Run(fmt.Sprintf("h2=%v,server=%s", h2, proto), func(t *testing.T) {
				_, c, _ := inspectedBy(t, h2, proto == "HTTP/2.0", func(w http.ResponseWriter, r *http.Request) {
					_ = http.NewResponseController(w).EnableFullDuplex()
					w.WriteHeader(http.StatusUnauthorized)
					fmt.Fprint(w, r.Proto)
				}, rest("/**", policy.AccessFull))
				r, w := io.Pipe()
				late := time.AfterFunc(5*time.Second, func() { w.CloseWithError(errors.New("the answer did not end")) })
				defer late.Stop()
				q, _ := http.NewRequest("POST", "https://a.example/x", r)
				go func() { _, _ = w.Write([]byte("begin")) }()
				res, err := c.Do(q)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				if b, err := io.ReadAll(res.Body); err != nil || string(b) != proto || !late.Stop() {
					t.Errorf("%q %v", b, err)
				}
				w.Close()
			})
		}
	}
}

// TestInspectTrailers: net/http writes the trailers of a body into the request
// when it has read it, which must not meet ReverseProxy's copy of them. Sent in
// one piece, the body is there at once.
func TestInspectTrailers(t *testing.T) {
	_, c, _ := inspected(t, false, func(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) }, rest("/**", policy.AccessFull))
	tr := c.Transport.(*http.Transport)
	raw, err := tr.DialContext(t.Context(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	conf := tr.TLSClientConfig.Clone()
	conf.ServerName = "a.example"
	conn := tls.Client(raw, conf)
	var names []string
	values := ""
	for i := range 50 {
		names = append(names, fmt.Sprintf("X-%d", i))
		values += fmt.Sprintf("X-%d: 1\r\n", i)
	}
	r := bufio.NewReader(conn)
	for range 300 {
		fmt.Fprintf(conn, "POST /x HTTP/1.1\r\nHost: a.example\r\nTransfer-Encoding: chunked\r\nTrailer: %s\r\n\r\n1\r\nx\r\n0\r\n%s\r\n", strings.Join(names, ", "), values)
		res, err := http.ReadResponse(r, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		if res.StatusCode != http.StatusOK {
			t.Fatal(res.Status)
		}
	}
}

// TestCredentials: handles become secrets where the provider's profile puts them
// and only on its endpoints, and the requests of a detached one end.
func TestCredentials(t *testing.T) {
	bound := func(e policy.Endpoint) policy.Endpoint {
		e.CredentialBinding = &policy.CredentialBinding{Provider: "corp"}
		return e
	}
	jobs := bound(rest("/jobs", policy.AccessFull))
	jobs.RequestBodyCredentialRewrite = true
	s, c, set := inspected(t, false, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s|%s|%s|%s|%d\n", r.Header.Get("Authorization"), r.Header.Get("X-Key"), r.URL.RawQuery, b, r.ContentLength)
		if r.URL.Path == "/api/wait" {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	})
	set(bound(rest("/api/**", policy.AccessFull)), jobs, rest("/other", policy.AccessFull))
	attach := func(id, token string) map[string]string {
		s.mu.Lock()
		b := s.boxes["box"].Sandbox
		s.mu.Unlock()
		var env map[string]string
		b.creds, env = policy.BuildCredentialTable([]byte("key"), []policy.Attachment{{AttachmentID: id, Provider: "corp", Secrets: map[string]string{"token": token, "key": "k&1", "q": "q 1"}, Profile: &policy.Profile{Credentials: []policy.ProfileCredential{
			{Name: "token", EnvVars: []string{"TOKEN"}, HeaderName: "authorization"}, {Name: "key", EnvVars: []string{"KEY"}, HeaderName: "x-key"}, {Name: "q", EnvVars: []string{"Q"}, QueryParam: "q"}, {Name: "none", EnvVars: []string{"NONE"}, HeaderName: "authorization"}}}}})
		s.Set(b)
		return env
	}
	before, err := c.Post("https://a.example/api/wait", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer before.Body.Close()
	big := strings.Repeat(" ", policy.MaxBodyCredentialRewriteBytes)
	whole, err := c.Post("https://a.example/jobs", "", strings.NewReader(big+"{}"))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(whole.Body); !strings.HasSuffix(string(b), fmt.Sprintf("{}|%d\n", len(big)+2)) {
		t.Errorf("a long body without a provider: %d bytes", len(b))
	}
	whole.Body.Close()
	env := attach("1", "secret")
	send := func(path, auth, key, body string) (*http.Response, string) {
		t.Helper()
		r, _ := http.NewRequest("POST", "https://a.example"+path, strings.NewReader(body))
		r.Header.Set("Authorization", auth)
		r.Header.Set("X-Key", key)
		res, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		line, _ := bufio.NewReader(res.Body).ReadString('\n')
		return res, strings.TrimSpace(line)
	}
	basic := func(pass string) string { return "Basic " + base64.StdEncoding.EncodeToString([]byte("x:"+pass)) }
	token, key := env["TOKEN"], env["KEY"]
	for _, q := range []struct{ path, auth, key, body, want string }{
		{"/api/x?q=" + env["Q"], "Bearer " + token, key, token, "Bearer secret|k&1|q=q+1|" + token + "|54"},
		{"/api/x", basic(token), "mine", "", basic("secret") + "|mine|||0"},
		{"/jobs", "", "", `{"a":["` + token + `"]}`, `|||{"a":["secret"]}|16`},
		{"/jobs", "", "", big + "{}", ""},
		{"/api/x", key, "", "", ""},
		{"/api/x", env["NONE"], "", "", ""},
		{"/other", "Bearer " + token, "", "", ""},
		{"/other", "Bearer mine", "", token, "Bearer mine|||" + token + "|54"},
	} {
		res, got := send(q.path, q.auth, q.key, q.body)
		if (res.StatusCode == 200) != (q.want != "") || res.StatusCode == 200 && got != q.want || strings.Contains(got, "secret") && res.StatusCode != 200 {
			t.Errorf("%s %.60s: %d %.200s", q.path, q.auth, res.StatusCode, got)
		}
	}

	// Attaching ends no request that had no credentials.
	if _, err := bufio.NewReader(before.Body).ReadString('\n'); err != nil {
		t.Error("the answer from before:", err)
	}
	ending := make(chan error, 1)
	go func() {
		_, err := before.Body.Read(make([]byte, 1))
		ending <- err
	}()
	select {
	case err := <-ending:
		t.Error("attaching ended a request:", err)
	case <-time.After(200 * time.Millisecond):
	}

	// A refreshed token leaves requests alone, another account does not.
	res, got := send("/api/wait", "Bearer "+token, "", "")
	if !strings.HasPrefix(got, "Bearer secret|") {
		t.Error(got)
	}
	attach("1", "newer")
	if _, got := send("/api/x", "Bearer "+token, "", ""); !strings.HasPrefix(got, "Bearer newer|") {
		t.Error("after a refresh:", got)
	}
	ended := make(chan error, 1)
	go func() {
		_, err := res.Body.Read(make([]byte, 1))
		ended <- err
	}()
	select {
	case err := <-ended:
		t.Error("a refresh ended a request:", err)
	case <-time.After(200 * time.Millisecond):
	}
	attach("2", "another")
	select {
	case err := <-ended:
		if err == nil || err == io.EOF {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("another account's request goes on")
	}
	// The earlier account's handle is nothing any more.
	if _, got := send("/api/x", "Bearer "+token, "", ""); !strings.HasPrefix(got, "Bearer "+token) {
		t.Error("the detached handle:", got)
	}
}

// TestCredentialsInClear: a program cannot have a secret sent unencrypted to
// the port of HTTPS.
func TestCredentialsInClear(t *testing.T) {
	creds, env := policy.BuildCredentialTable([]byte("key"), []policy.Attachment{{AttachmentID: "1", Provider: "corp", Secrets: map[string]string{"token": "secret"}, Profile: &policy.Profile{Credentials: []policy.ProfileCredential{{Name: "token", EnvVars: []string{"T"}}}}}})
	for port, want := range map[uint16]bool{443: false, 8080: true} {
		r, _ := http.NewRequest("GET", "http://a.example/", nil)
		r.Header.Set("Authorization", "Bearer "+env["T"])
		out, err := substitute(r, creds, policy.RequestDecision{Port: port, CredentialMode: policy.CredentialModeExplicit, BoundProvider: "corp"}, &url.URL{Scheme: "http"})
		if (err == nil) != want || want && out.Header.Get("Authorization") != "Bearer secret" || r.Header.Get("Authorization") != "Bearer "+env["T"] {
			t.Errorf("port %d: %v", port, err)
		}
	}
}

// TestInspectNeedsCA: without a CA nothing passes uninspected.
func TestInspectNeedsCA(t *testing.T) {
	s, ask, _ := start(t, stallWait)
	p, _ := policy.CompileSnapshot(map[string]policy.Rule{"r": {Binaries: []policy.Binary{{Path: "/**"}}, Endpoints: []policy.Endpoint{{Host: "db.example", Port: 5432, Protocol: "rest", Access: policy.AccessFull}}}}, policy.SnapshotOptions{})
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: p})
	var r *netproto.Reply
	if _, err := ask(request("db.example")); !errors.As(err, &r) || r.Code != netproto.CodeDenied {
		t.Error(err)
	}
}
