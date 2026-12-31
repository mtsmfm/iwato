package worker

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"iwato/internal/mux"
)

const (
	kindDaemon = 'd'
	kindLease  = 'l' // with the seconds, big-endian uint32; answered with the byte
	kindSpeed  = 's' // answered with the byte, and again once all that follows was read
	kindHere   = 'h' // answered with the byte: keeps the session, not the lease

	// Lease is how long a worker goes on without hearing from its owner.
	Lease = 30 * time.Minute

	// quiet is how long the worker keeps a session without a renewal or kindHere.
	// One held back on the way is worth nothing later.
	quiet = 3 * time.Minute
)

// Daemon opens a stream to the worker's daemon.
func Daemon(s *mux.Session) (*mux.Stream, error) {
	st, err := s.Open()
	if err != nil {
		return nil, err
	}
	if _, err := st.Write([]byte{kindDaemon}); err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

// Renew tells the worker how long it may go on from now, at most Lease; 0 ends
// it. A session on which the worker does not answer in time is closed.
func Renew(s *mux.Session, left, wait time.Duration) error {
	return ask(s, binary.BigEndian.AppendUint32([]byte{kindLease}, uint32(min(max(left, 0), Lease)/time.Second)), wait)
}

// Here keeps a session beside the one that renews the lease: a renewal held
// back on it could undo a later one.
func Here(s *mux.Session, wait time.Duration) error { return ask(s, []byte{kindHere}, wait) }

func ask(s *mux.Session, q []byte, wait time.Duration) error {
	// Writing waits too, behind an upload that is stuck.
	defer time.AfterFunc(wait, func() { s.CloseWith(fmt.Errorf("the worker did not answer for %s", wait)) }).Stop()
	st, err := s.Open()
	if err != nil {
		return err
	}
	defer st.Close()
	if _, err := st.Write(q); err != nil {
		return err
	}
	b := make([]byte, 1)
	if _, err := io.ReadFull(st, b); err != nil {
		return err
	}
	if b[0] != q[0] {
		return errors.New("the worker does not answer as one")
	}
	return nil
}

// Speed is what sending to a worker is like.
type Speed struct {
	RoundTrip time.Duration
	Upload    float64 // bytes a second; 0: too slow to tell
}

const (
	speedSend = 3 * time.Second
	speedWait = 20 * time.Second
	speedMost = 64 << 20
)

// Measure sends zeros for some seconds, and gives up after speedWait.
func Measure(s *mux.Session) (sp Speed) {
	st, err := s.Open()
	if err != nil {
		return sp
	}
	defer st.Close()
	defer time.AfterFunc(speedWait, func() { st.Close() }).Stop()
	start, b := time.Now(), make([]byte, 1)
	if _, err := st.Write([]byte{kindSpeed}); err != nil {
		return sp
	}
	if _, err := io.ReadFull(st, b); err != nil {
		return sp
	}
	sp.RoundTrip = time.Since(start)
	start = time.Now()
	sent, zeros := 0, make([]byte, 32<<10)
	for sent < speedMost && time.Since(start) < speedSend {
		n, err := st.Write(zeros)
		if sent += n; err != nil {
			return sp
		}
	}
	if st.CloseWrite() != nil {
		return sp
	}
	if _, err := io.ReadFull(st, b); err == nil {
		sp.Upload = float64(sent) / time.Since(start).Seconds()
	}
	return sp
}

// Leased is the worker's side of the lease.
type Leased struct {
	mu    sync.Mutex
	timer *time.Timer
	Over  <-chan time.Time
}

func NewLeased() *Leased {
	t := time.NewTimer(Lease)
	return &Leased{timer: t, Over: t.C}
}

// Serve serves a session of the owner's, handing the streams to the daemon to daemon.
func (l *Leased) Serve(rw io.ReadWriteCloser, daemon func(*mux.Stream)) {
	heard := time.AfterFunc(quiet, func() { rw.Close() })
	defer heard.Stop()
	_ = mux.Serve(rw, func(st *mux.Stream) {
		b := make([]byte, 5)
		if _, err := io.ReadFull(st, b[:1]); err != nil {
			return
		}
		switch b[0] {
		case kindDaemon:
			daemon(st)
		case kindSpeed:
			if _, err := st.Write(b[:1]); err != nil {
				return
			}
			if _, err := io.Copy(io.Discard, st); err == nil {
				_, _ = st.Write(b[:1])
			}
		case kindHere:
			if heard.Reset(quiet) {
				_, _ = st.Write(b[:1])
			}
		case kindLease:
			if _, err := io.ReadFull(st, b[1:]); err != nil || !heard.Reset(quiet) {
				return
			}
			_, _ = st.Write(b[:1])
			l.mu.Lock()
			l.timer.Reset(min(time.Duration(binary.BigEndian.Uint32(b[1:]))*time.Second, Lease))
			l.mu.Unlock()
		}
	})
}
