//go:build linux

package sandboxinit

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"iwato/internal/netproto"
)

func testCA(t *testing.T) (cert, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Iwato test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalPKCS8PrivateKey(k)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}))
}

// fakeNetd answers every HTTP request with what it was asked for, for the
// sandbox "box" with the secret "sesame"; hosts called denied.* it refuses.
func fakeNetd() error {
	sock := filepath.Join(netproto.Dir, "netd-1.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		return err
	}
	if err := errors.Join(os.Chmod(sock, 0o660), os.Symlink("netd-1.sock", netproto.SocketPath)); err != nil {
		return err
	}
	ca, err := tls.X509KeyPair([]byte(os.Getenv("CA")), []byte(os.Getenv("KEY")))
	if err != nil {
		return err
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go serveFakeNetd(c, &ca)
	}
}

func serveFakeNetd(c net.Conn, ca *tls.Certificate) {
	defer c.Close()
	var q netproto.Request
	if netproto.Read(c, &q) != nil {
		return
	}
	switch {
	case q.Sandbox != "box" || q.Secret != "sesame" || q.Run == "":
		_ = netproto.Write(c, netproto.Reply{Code: netproto.CodeInvalid})
		return
	case strings.HasPrefix(q.Host, "denied."):
		_ = netproto.Write(c, netproto.Reply{Code: netproto.CodeDenied, Message: "not allowed"})
		return
	}
	_ = netproto.Write(c, netproto.Reply{})
	if q.Port == 443 {
		root, _ := x509.ParseCertificate(ca.Certificate[0])
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: root.NotBefore, NotAfter: root.NotAfter, DNSNames: []string{q.Host}}
		der, _ := x509.CreateCertificate(rand.Reader, leaf, root, &k.PublicKey, ca.PrivateKey)
		c = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: k}}})
	}
	r, err := http.ReadRequest(bufio.NewReader(c))
	if err != nil {
		return
	}
	body := fmt.Sprintf("%s %d %s %s\n", q.Kind, q.Port, q.Host, r.URL)
	fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
	if t, ok := c.(*tls.Conn); ok {
		_ = t.CloseWrite()
	}
}

func TestNames(t *testing.T) {
	n := newNames(2)
	ask := func(name string, typ dnsmessage.Type) (netip.Addr, dnsmessage.RCode) {
		t.Helper()
		q := dnsmessage.Message{Header: dnsmessage.Header{ID: 7}, Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name), Type: typ, Class: dnsmessage.ClassINET}}}
		b, _ := q.Pack()
		var r dnsmessage.Message
		if err := r.Unpack(n.answer(b)); err != nil || r.ID != 7 || !r.Response {
			t.Fatalf("%s: %+v %v", name, r, err)
		}
		if len(r.Answers) == 0 {
			return netip.Addr{}, r.RCode
		}
		return netip.AddrFrom4(r.Answers[0].Body.(*dnsmessage.AResource).A), r.RCode
	}
	a, _ := ask("A.example.", dnsmessage.TypeA)
	if again, _ := ask("a.example.", dnsmessage.TypeA); !pool.Contains(a) || again != a {
		t.Errorf("a.example is %s, then %s", a, again)
	}
	if h, _ := n.host(a); h != "a.example" {
		t.Errorf("%s is %q", a, h)
	}
	for name, want := range map[string]struct {
		typ  dnsmessage.Type
		addr netip.Addr
		code dnsmessage.RCode
	}{
		"localhost.":              {dnsmessage.TypeA, loopback, 0},
		"policy.local.":           {dnsmessage.TypeA, policyLocal, 0},
		"a.example.":              {dnsmessage.TypeAAAA, netip.Addr{}, 0},
		"db.":                     {dnsmessage.TypeA, netip.Addr{}, dnsmessage.RCodeNameError},
		"1.0.0.127.in-addr.arpa.": {dnsmessage.TypePTR, netip.Addr{}, dnsmessage.RCodeNameError},
	} {
		if addr, code := ask(name, want.typ); addr != want.addr || code != want.code {
			t.Errorf("%s: %s %s", name, addr, code)
		}
	}
	b, _ := ask("b.example.", dnsmessage.TypeA)
	n.host(a) // a is used, b is not
	c, _ := ask("c.example.", dnsmessage.TypeA)
	if _, ok := n.host(b); ok || c == b {
		t.Error("the least used name is still there")
	}
	if h, _ := n.host(a); h != "a.example" {
		t.Error("a used name was dropped")
	}
	if home, _ := ask("nas.home.arpa.", dnsmessage.TypeA); !pool.Contains(home) {
		t.Error("home.arpa does not resolve")
	}
	if n.answer([]byte("junk")) != nil {
		t.Error("answered junk")
	}
}

func TestOutbound(t *testing.T) {
	n := newNetwork(func(_ context.Context, q netproto.Request) (net.Conn, error) {
		a, b := net.Pipe()
		q.Sandbox, q.Secret, q.Run = "box", "sesame", "r"
		go serveFakeNetd(b, nil)
		if err := netproto.Start(a, q); err != nil {
			return nil, err
		}
		return a, nil
	})
	dest := make(chan netip.AddrPort, 1)
	n.dest = func(*net.TCPConn) (netip.AddrPort, error) { return <-dest, nil }
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go n.accept(ln, n.outbound)
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 10 * time.Second}
	for _, c := range []struct {
		addr netip.Addr
		port uint16
		want string
	}{
		{n.names.addr("a.example"), 80, "connect 80 a.example /x\n"},
		{n.names.addr("a.example"), 5432, "connect 5432 a.example /x\n"},
		{policyLocal, 80, "policy 0  /x\n"},
		{policyLocal, 81, ""},
		{netip.MustParseAddr("192.0.2.1"), 22, "connect 22 192.0.2.1 /x\n"},
		{relayAddr, relayPort, ""},
		{n.names.addr("denied.example"), 80, ""},
		{netip.MustParseAddr("127.200.0.1"), 80, ""}, // no name's
	} {
		to := netip.AddrPortFrom(c.addr, c.port)
		dest <- to
		got := ""
		if res, err := client.Get("http://" + ln.Addr().String() + "/x"); err == nil {
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			got = string(b)
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", to, got, c.want)
		}
	}
}

// TestJoinAfterServer: an upload goes on after the server finished sending,
// and a program that leaves the connection open does not keep it.
func TestJoinAfterServer(t *testing.T) {
	pair := func() (a, b *net.TCPConn) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		c, err := net.Dial("tcp4", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		s, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close(); s.Close() })
		return c.(*net.TCPConn), s.(*net.TCPConn)
	}
	program, c := pair()
	up, server := pair()
	const idle = 500 * time.Millisecond
	done := make(chan struct{})
	go func() { defer close(done); join(c, up, idle) }()
	_ = server.CloseWrite()
	if _, err := io.ReadAll(program); err != nil {
		t.Fatal(err)
	}
	for range 8 { // longer than idle in all
		time.Sleep(idle / 5)
		if _, err := program.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still open")
	}
	if b, _ := io.ReadAll(server); string(b) != "xxxxxxxx" {
		t.Errorf("the server got %q", b)
	}
}

func TestOpenNetd(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s")
	open := openNetd(sock, os.Getuid(), relayConfig{Sandbox: "box", Secret: "sesame", Run: "r"})
	go func() { // netd comes back meanwhile
		time.Sleep(300 * time.Millisecond)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			return
		}
		defer ln.Close()
		for range 2 {
			if c, err := ln.Accept(); err == nil {
				go serveFakeNetd(c, nil)
			}
		}
	}()
	c, err := open(t.Context(), netproto.Request{Kind: netproto.KindConnect, Host: "a.example", Port: 80})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	var r *netproto.Reply
	if _, err := open(t.Context(), netproto.Request{Kind: netproto.KindConnect, Host: "denied.example", Port: 80}); !errors.As(err, &r) || r.Code != netproto.CodeDenied {
		t.Error(err)
	}
	if _, err := openNetd("/", 0, relayConfig{})(t.Context(), netproto.Request{}); err == nil {
		t.Error("connected to a folder")
	}
}

func TestInstallCA(t *testing.T) {
	dir := t.TempDir()
	image, link, absent := dir+"/image.crt", dir+"/link.crt", dir+"/absent.crt"
	if err := errors.Join(os.WriteFile(image, []byte("image's\n"), 0o644), os.Symlink(image, link)); err != nil {
		t.Fatal(err)
	}
	for _, ca := range []string{"one", "two"} { // a start each
		if err := installCA(ca, []string{link, image, absent}, dir+"/ca", dir+"/bundle"); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]string{image: "image's\n" + caBegin + ca + "\n" + caEnd, dir + "/ca": ca + "\n", dir + "/bundle": "image's\n" + ca + "\n"} {
			if b, _ := os.ReadFile(path); string(b) != want {
				t.Errorf("%s: %q", path, b)
			}
		}
	}
	if err := installCA("one", []string{absent}, dir+"/ca", dir+"/bundle"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dir + "/bundle"); strings.Count(string(b), "BEGIN CERTIFICATE") < 50 || !strings.HasSuffix(string(b), "one\n") {
		t.Errorf("without a bundle in the image: %d bytes", len(b))
	}
	if _, err := os.Stat(absent); err == nil {
		t.Error("made a bundle the image does not have")
	}
}

func TestReadConfig(t *testing.T) {
	ca, key := testCA(t)
	path := t.TempDir() + "/c"
	write := func(s string, mode os.FileMode) {
		_ = os.Remove(path)
		if err := os.WriteFile(path, []byte(s), mode); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := readConfig(path, os.Getuid()); c != nil || err != nil {
		t.Error("no file:", c, err)
	}
	good := fmt.Sprintf(`{"sandbox":"a","secret":"b","ca":%q}`, ca)
	write(good, 0o400)
	if c, err := readConfig(path, os.Getuid()); err != nil || c.Secret != "b" {
		t.Error(c, err)
	}
	if _, err := readConfig(path, os.Getuid()+1); err == nil {
		t.Error("another user's file")
	}
	write(good, 0o644)
	if _, err := readConfig(path, os.Getuid()); err == nil {
		t.Error("a file others can read")
	}
	for _, s := range []string{`{}`, `{"sandbox":"a","secret":"b"}`, fmt.Sprintf(`{"sandbox":"a","secret":"b","ca":%q}`, ca+key)} {
		write(s, 0o400)
		if _, err := readConfig(path, os.Getuid()); err == nil {
			t.Errorf("accepted %.40s", s)
		}
	}
}
