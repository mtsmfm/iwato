package mux

import (
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

// far are the ends of a pipe that takes rate bytes a second, each oneWay later.
// old: the peers do not know frameWiden.
func far(oneWay time.Duration, rate int, old bool) (net.Conn, net.Conn) {
	type frame struct {
		b  []byte
		at time.Time
	}
	link := func(from, to net.Conn) {
		way := make(chan frame, 1<<12)
		go func() {
			defer close(way)
			free := time.Now()
			for {
				b := make([]byte, headSize+maxData)
				n, err := from.Read(b) // a frame is one Write
				if err != nil {
					return
				}
				if !old || b[0] != frameWiden {
					if now := time.Now(); free.Before(now) {
						free = now
					}
					free = free.Add(time.Duration(n) * time.Second / time.Duration(rate))
					way <- frame{b[:n], free.Add(oneWay)}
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
// but with a peer of an earlier version, and does not hold up others on a slow
// line.
func TestFar(t *testing.T) {
	const trip = 200 * time.Millisecond
	for _, c := range []struct {
		name          string
		rate, size    int
		old           bool
		atLeast, most time.Duration // for the size
		others        time.Duration // for a byte there and back meanwhile, at most
	}{
		{"fast", 100 << 20, 64 << 20, false, 0, 6 * time.Second, time.Second},
		{"old", 100 << 20, 64 << 20, true, 64 << 20 / window * trip / 2, time.Hour, time.Second},
		{"slow", 180 << 10, 8 << 20, false, 0, time.Minute, 3 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, b := far(trip/2, c.rate, c.old)
				got := make(chan int64, 1)
				go func() {
					_ = Serve(b, func(st *Stream) {
						kind := make([]byte, 1)
						if _, _ = io.ReadFull(st, kind); kind[0] == 'e' {
							_, _ = st.Write(kind)
							return
						}
						n, _ := io.Copy(io.Discard, st)
						got <- n
					})
				}()
				s := Client(a)
				defer func() { s.Close(); time.Sleep(time.Minute) }()
				st, err := s.Open()
				if err != nil {
					t.Fatal(err)
				}
				began := time.Now()
				go func() {
					_, _ = st.Write(append([]byte("d"), make([]byte, c.size)...))
					_ = st.CloseWrite()
				}()
				time.Sleep(c.most / 2 % time.Minute)
				if other, err := s.Open(); err != nil {
					t.Error(err)
				} else {
					at := time.Now()
					_, _ = other.Write([]byte("e"))
					if _, err := io.ReadFull(other, make([]byte, 1)); err != nil || time.Since(at) > c.others {
						t.Errorf("another stream waits %s: %v", time.Since(at), err)
					}
					other.Close()
				}
				if n := <-got; n != int64(c.size) {
					t.Errorf("%d bytes came", n)
				}
				if took := time.Since(began); took < c.atLeast || took > c.most {
					t.Errorf("took %s", took)
				}
			})
		})
	}
}
