package mux

import (
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

// far are the ends of a pipe on which each frame takes oneWay. old: the peers
// do not know frameWiden.
func far(oneWay time.Duration, old bool) (net.Conn, net.Conn) {
	type frame struct {
		b  []byte
		at time.Time
	}
	link := func(from, to net.Conn) {
		way := make(chan frame, 1<<12)
		go func() {
			defer close(way)
			for {
				b := make([]byte, headSize+maxData)
				n, err := from.Read(b) // a frame is one Write
				if err != nil {
					return
				}
				if !old || b[0] != frameWiden {
					way <- frame{b[:n], time.Now().Add(oneWay)}
				}
			}
		}()
		go func() {
			defer to.Close()
			for f := range way {
				time.Sleep(time.Until(f.at))
				if _, err := to.Write(f.b); err != nil {
					return
				}
			}
		}()
	}
	a, a2 := net.Pipe()
	b, b2 := net.Pipe()
	link(a2, b2)
	link(b2, a2)
	return a, b
}

// TestFar: a stream to a machine far away is not held to window per round trip,
// but with a peer of an earlier version.
func TestFar(t *testing.T) {
	const size, trip = 32 << 20, 200 * time.Millisecond
	send := func(old bool) (trips int) {
		synctest.Test(t, func(t *testing.T) {
			a, b := far(trip/2, old)
			got := make(chan int64, 1)
			go func() {
				_ = Serve(b, func(st *Stream) { n, _ := io.Copy(io.Discard, st); got <- n })
			}()
			c := Client(a)
			defer func() { c.Close(); time.Sleep(trip) }()
			st, err := c.Open()
			if err != nil {
				t.Fatal(err)
			}
			began := time.Now()
			if _, err := st.Write(make([]byte, size)); err != nil {
				t.Fatal(err)
			}
			_ = st.CloseWrite()
			if n := <-got; n != size {
				t.Errorf("old %v: %d bytes came", old, n)
			}
			trips = int(time.Since(began) / trip)
		})
		return trips
	}
	if n := send(false); n > 2*size/wide {
		t.Errorf("%d round trips", n)
	}
	if n := send(true); n < size/window/2 {
		t.Errorf("more than an old peer takes: %d round trips", n)
	}
}
