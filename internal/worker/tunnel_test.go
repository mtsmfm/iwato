package worker

import (
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"iwato/internal/mux"
)

func TestTunnelKnowsItsPeer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	owner, config, err := Pair(1)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = config.Serve(ln, func(rw io.ReadWriteCloser) {
			_ = mux.Serve(rw, func(st *mux.Stream) { _, _ = io.Copy(st, st); _ = st.CloseWrite() })
		})
	}()
	echo := func(o Owner) (string, error) {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		s, err := o.Client(t.Context(), c)
		if err != nil {
			return "", err
		}
		defer s.Close()
		st, err := s.Open()
		if err != nil {
			return "", err
		}
		_ = st.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, _ = st.Write([]byte("hi"))
		_ = st.CloseWrite()
		b, err := io.ReadAll(st)
		return string(b), err
	}
	// Strangers that say nothing do not keep the owner out.
	for range maxConns + 10 {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	if got, err := echo(owner); got != "hi" || err != nil {
		t.Fatalf("%q %v", got, err)
	}
	other, _, err := Pair(1)
	if err != nil {
		t.Fatal(err)
	}
	// The worker refuses another rental's owner, and the owner another worker.
	if got, err := echo(Owner{Key: other.Key, Worker: owner.Worker}); err == nil {
		t.Errorf("a stranger was served: %q", got)
	}
	if got, err := echo(Owner{Key: owner.Key, Worker: other.Worker}); err == nil {
		t.Errorf("another worker was believed: %q", got)
	}
}

// A worker that takes nothing any more: the lease does not wait behind an upload.
func TestRenewStuck(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	s := mux.Client(a)
	go func() { _, _ = s.Open() }() // holds the pipe
	done := make(chan error, 1)
	go func() { done <- Renew(s, Lease, 100*time.Millisecond) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("renewed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it waits on")
	}
}

// TestRenewBehind: an answer that waits behind a transfer is waited for as long as
// that goes on.
func TestRenewBehind(t *testing.T) {
	for _, moves := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			go func() {
				_ = mux.Serve(b, func(st *mux.Stream) {
					kind := make([]byte, 1)
					_, _ = io.ReadFull(st, kind)
					for i := 0; kind[0] == kindDaemon && moves && i < 60; i++ {
						time.Sleep(time.Second)
						_, _ = st.Write(kind)
					}
					if kind[0] == kindLease {
						time.Sleep(50 * time.Second)
						_, _ = st.Write(kind)
					}
				})
			}()
			s := mux.Client(a)
			defer func() { s.Close(); time.Sleep(time.Hour) }()
			if _, err := Daemon(s); err != nil {
				t.Fatal(err)
			}
			began := time.Now()
			err := Renew(s, Lease, 20*time.Second)
			if took := time.Since(began); moves != (err == nil) || !moves && took > 21*time.Second {
				t.Errorf("moves %v: %v after %s", moves, err, took)
			}
		})
	}
}

// A stranger that keeps opening connections pushes out its own, not the owner's.
func TestTunnelCrowd(t *testing.T) {
	owner, config, err := Pair(0)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { _ = config.Serve(ln, func(rw io.ReadWriteCloser) { _, _ = rw.Write([]byte("hi")) }) }()
	slow, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	stranger := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2)}}
	for range maxConns + 50 {
		c, err := stranger.Dial("tcp4", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	time.Sleep(100 * time.Millisecond)
	s, err := owner.Client(t.Context(), slow)
	if err != nil {
		t.Fatal("the owner was pushed out: ", err)
	}
	s.Close()
}
