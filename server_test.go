package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	cws "github.com/coder/websocket"
	"github.com/gorilla/websocket"

	"iwato/internal/termsync"
)

func request(t *testing.T, s *Server, path, method, body string, cookie *http.Cookie, csrf string) (*http.Response, []byte) {
	t.Helper()
	r, _ := http.NewRequest(method, s.origin+path, strings.NewReader(body))
	r.Header.Set("Origin", s.origin)
	r.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	res, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, b
}
func login(t *testing.T, s *Server) (*http.Cookie, string) {
	t.Helper()
	res, b := request(t, s, "/api/session", "POST", `{"token":"`+s.bootstrap+`"}`, nil, "")
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode, string(b))
	}
	var a map[string]string
	json.Unmarshal(b, &a)
	if len(res.Cookies()) != 1 {
		t.Fatal("missing cookie")
	}
	c := res.Cookies()[0]
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Fatal("unsafe cookie")
	}
	return c, a["csrf"]
}

func dial(t *testing.T, s *Server, c *http.Cookie, csrf string) *websocket.Conn {
	t.Helper()
	h := http.Header{"Origin": {s.origin}, "Cookie": {c.String()}}
	ws, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(s.origin, "http")+"/ws/dev?csrf="+csrf, h)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { ws.Close() })
	return ws
}

// Without -listen Iwato serves on 17600, or the next free port after it.
func TestDefaultPortShiftsPastPortsInUse(t *testing.T) {
	first, err := listenLocal("")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := listenLocal("")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	a, b := first.Addr().(*net.TCPAddr), second.Addr().(*net.TCPAddr)
	if a.Port < defaultPort || b.Port <= a.Port || !a.IP.IsLoopback() || !b.IP.IsLoopback() {
		t.Fatal(a, b)
	}
}

func TestCloseReasonSendsCode(t *testing.T) {
	e := errCodeEn("daemon_unreachable", nil, strings.Repeat("あ", 60), "en", nil)
	got := closeReason(fmt.Errorf("attach: %w", e))
	if !strings.HasPrefix(got, "code=daemon_unreachable ") || len(got) > 120 || !utf8.ValidString(got) {
		t.Fatalf("closeReason = %q", got)
	}
}

type countingConn struct {
	net.Conn
	readBytes *atomic.Int64
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.readBytes.Add(int64(n))
	return n, err
}

func TestWebSocketCompressionContextTakeover(t *testing.T) {
	rt := &reviewRuntime{}
	ts := httptest.NewUnstartedServer(nil)
	s := newServer(testConfig(), rt, false, ts.Listener.Addr().String())
	ts.Config.Handler = s.Handler()
	ts.Start()
	defer ts.Close()

	cookie, csrf := reviewLogin(t, s)
	var wireRead atomic.Int64
	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				nc, err := (&net.Dialer{}).DialContext(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				return &countingConn{Conn: nc, readBytes: &wireRead}, nil
			},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, resp, err := cws.Dial(ctx, "ws://"+s.host+"/ws/dev?csrf="+csrf, &cws.DialOptions{
		HTTPClient: httpClient,
		HTTPHeader: http.Header{
			"Origin": {s.origin},
			"Cookie": {cookie.String()},
		},
		CompressionMode: cws.CompressionContextTakeover,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	ext := resp.Header.Get("Sec-WebSocket-Extensions")
	if !strings.Contains(ext, "permessage-deflate") ||
		strings.Contains(ext, "server_no_context_takeover") ||
		strings.Contains(ext, "client_no_context_takeover") {
		t.Fatalf("expected permessage-deflate with context takeover, got %q", ext)
	}

	hello := append([]byte{termsync.KindHello}, termsync.Hello(80, 24)...)
	if err := conn.Write(ctx, cws.MessageBinary, hello); err != nil {
		t.Fatal(err)
	}

	// Wait for attach to complete by sending a KindPing and reading KindPong.
	if err := conn.Write(ctx, cws.MessageBinary, []byte{termsync.KindPing, 0x42}); err != nil {
		t.Fatal(err)
	}
	kind, pong, err := conn.Read(ctx)
	if err != nil || kind != cws.MessageBinary || !bytes.Equal(pong, []byte{termsync.KindPong, 0x42}) {
		t.Fatalf("pong: kind=%v data=%x err=%v", kind, pong, err)
	}

	rt.mu.Lock()
	term := rt.terms[0]
	rt.mu.Unlock()

	// Build a ~4 KiB high-entropy payload with little intra-frame repetition:
	// frame 1 warms the 32 KiB sliding window; frame 2 (identical) should shrink
	// drastically only when context takeover is active.
	var payloadBuf bytes.Buffer
	var x uint64 = 0x9e3779b97f4a7c15
	for i := 0; i < 4096; i++ {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		payloadBuf.WriteByte(byte(32 + x%95))
	}
	payload := payloadBuf.Bytes()

	go func() {
		_ = termsync.WriteMessage(term.writer, termsync.KindFrame, payload)
		_ = termsync.WriteMessage(term.writer, termsync.KindFrame, payload)
		// Tiny message (< 128 B) should bypass compression and arrive intact.
		_ = termsync.WriteMessage(term.writer, termsync.KindFrame, []byte("tiny-frame"))
	}()

	before1 := wireRead.Load()
	kind, got1, err := conn.Read(ctx)
	after1 := wireRead.Load()
	if err != nil || kind != cws.MessageBinary || len(got1) == 0 || got1[0] != termsync.KindFrame || !bytes.Equal(got1[1:], payload) {
		t.Fatalf("frame 1: kind=%v len=%d err=%v", kind, len(got1), err)
	}
	wire1 := after1 - before1

	kind, got2, err := conn.Read(ctx)
	after2 := wireRead.Load()
	if err != nil || kind != cws.MessageBinary || len(got2) == 0 || got2[0] != termsync.KindFrame || !bytes.Equal(got2[1:], payload) {
		t.Fatalf("frame 2: kind=%v len=%d err=%v", kind, len(got2), err)
	}
	wire2 := after2 - after1

	kind, got3, err := conn.Read(ctx)
	if err != nil || kind != cws.MessageBinary || !bytes.Equal(got3, append([]byte{termsync.KindFrame}, []byte("tiny-frame")...)) {
		t.Fatalf("frame 3: kind=%v data=%q err=%v", kind, got3, err)
	}

	// Note: frame 1 and frame 2 may arrive in a single TCP Read, so verify total
	// wire bytes for both 4 KiB frames is far below 2x frame 1 (which would be
	// ~8 KiB without context takeover, vs ~3-4 KiB total with context takeover).
	totalWire := after2 - before1
	t.Logf("ws context-takeover: raw=%d (%d x2), wire_total=%d (split=%d+%d)", 2*len(got1), len(got1), totalWire, wire1, wire2)
	if totalWire >= int64(len(got1)*130/100) {
		t.Fatalf("expected context takeover across frames: wire_total=%d for 2x%d byte frames", totalWire, len(got1))
	}
}

// A client that sends a large frame header and stalls mid-payload without
// echoing Close must not pin the connection slot or terminal attach forever.
func TestWebSocketCloseBoundedOnStalledFrame(t *testing.T) {
	rt := &reviewRuntime{}
	ts := httptest.NewUnstartedServer(nil)
	s := newServer(testConfig(), rt, false, ts.Listener.Addr().String())
	ts.Config.Handler = s.Handler()
	ts.Start()
	defer ts.Close()

	cookie, csrf := reviewLogin(t, s)
	nc, err := net.DialTimeout("tcp", s.host, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()

	req := fmt.Sprintf(
		"GET /ws/dev?csrf=%s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nCookie: %s\r\n"+
			"Connection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\n"+
			"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n",
		csrf, s.host, s.origin, cookie.String(),
	)
	if _, err := io.WriteString(nc, req); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(nc)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("handshake failed: %q err=%v", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}

	// Send a valid masked binary KindHello frame (mask key 0x00000000).
	hello := append([]byte{termsync.KindHello}, termsync.Hello(80, 24)...)
	frame := append([]byte{0x82, 0x80 | byte(len(hello)), 0, 0, 0, 0}, hello...)
	if _, err := nc.Write(frame); err != nil {
		t.Fatal(err)
	}

	// Wait until attach completes.
	deadline := time.Now().Add(5 * time.Second)
	var term *reviewTerminal
	for {
		rt.mu.Lock()
		if len(rt.terms) == 1 {
			term = rt.terms[0]
		}
		rt.mu.Unlock()
		if term != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for attach")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Send a 10 MiB masked binary frame header followed by MaxMessage+2 bytes,
	// then stall. The read-limit error releases readMu with ~9 MiB of payload
	// still unread, so waitCloseHandshake enters its ReadByte drain loop and
	// would hang forever without the hard net.Conn deadline in closeWith.
	var stalled [14]byte
	stalled[0] = 0x82
	stalled[1] = 0x80 | 127
	binary.BigEndian.PutUint64(stalled[2:10], 10<<20)
	if _, err := nc.Write(stalled[:]); err != nil {
		t.Fatal(err)
	}
	partial := make([]byte, termsync.MaxMessage+2)
	partial[0] = termsync.KindInput
	if _, err := nc.Write(partial); err != nil {
		t.Fatal(err)
	}

	select {
	case <-term.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("terminal stayed attached with stalled oversized client frame")
	}

	slotDeadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		n := s.connections["dev"]
		s.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(slotDeadline) {
			t.Fatalf("connection slot leaked: %d", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
