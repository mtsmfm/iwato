package worker

import (
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"iwato/internal/mux"
)

// slowly passes on some bytes a second.
type slowly struct {
	net.Conn
	rate int
}

func (c slowly) Write(p []byte) (int, error) {
	time.Sleep(time.Duration(len(p)) * time.Second / time.Duration(c.rate))
	return c.Conn.Write(p)
}

func TestMeasure(t *testing.T) {
	for _, c := range []struct {
		rate       int
		old, stuck bool
		from, to   float64
	}{
		{rate: 10 << 20, from: 8 << 20, to: 11 << 20},
		{rate: 50 << 10, from: 40 << 10, to: 55 << 10},
		{rate: 10 << 20, stuck: true},
		{rate: 10 << 20, old: true},
	} {
		synctest.Test(t, func(t *testing.T) {
			a, b := net.Pipe()
			s := mux.Client(slowly{a, c.rate})
			if c.old {
				go mux.Serve(b, func(st *mux.Stream) { _, _ = io.ReadFull(st, make([]byte, 1)) })
			} else if c.stuck {
				go mux.Serve(b, func(st *mux.Stream) { _, _ = st.Write([]byte{kindSpeed}); <-st.Done() })
			} else {
				l := NewLeased()
				go l.Serve(b, func(*mux.Stream) {})
			}
			start := time.Now()
			got := Measure(s)
			if got.Upload < c.from || got.Upload > c.to || time.Since(start) > speedWait+time.Second {
				t.Errorf("%+v: %.0f in %s", c, got.Upload, time.Since(start))
			}
			s.Close()
			b.Close()
			time.Sleep(time.Minute) // what still writes ends
		})
	}
}
