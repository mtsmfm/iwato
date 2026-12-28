package netproto

import (
	"io"
	"net"
	"testing"
	"time"
)

// TestTCP: a peer that resets amid its answer, or after its end, while this side
// writes.
func TestTCP(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for i := range 100 {
		ends := i%2 == 0
		a, err := net.Dial("tcp4", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		b, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		peer, c := b.(*net.TCPConn), NewTCP(a.(*net.TCPConn))
		wrote := make(chan struct{})
		go func() {
			defer close(wrote)
			for {
				if _, err := c.Write(make([]byte, 1000)); err != nil {
					return
				}
			}
		}()
		_, _ = peer.Write([]byte("half"))
		if ends {
			_ = peer.CloseWrite()
		}
		time.Sleep(time.Millisecond)
		_ = peer.SetLinger(0)
		peer.Close()
		// Read after the reset, so that the write may have taken its error.
		time.Sleep(time.Duration(i%4) * 100 * time.Microsecond)
		if _, err := io.ReadAll(c); (err == nil) != ends {
			t.Fatalf("round %d, ended %v: %v", i, ends, err)
		}
		<-wrote
		a.Close()
	}
}
