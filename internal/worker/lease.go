package worker

import (
	"encoding/binary"
	"errors"
	"io"
	"sync"
	"time"

	"iwato/internal/mux"
)

const (
	kindDaemon = 'd'
	kindLease  = 'l' // with the seconds, big-endian uint32; answered with the byte

	// Lease is how long a worker goes on without hearing from its owner.
	Lease = 30 * time.Minute

	// quiet is how long the worker keeps a session without a renewal. One held
	// back on the way is worth nothing later.
	quiet = 90 * time.Second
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
// it. A session on which nothing comes from the worker for wait is closed: behind
// transfers on a slow line, the answer may take longer.
func Renew(s *mux.Session, left, wait time.Duration) error {
	// Writing waits too, behind an upload that is stuck.
	done := make(chan struct{})
	defer close(done)
	go func() {
		for left := wait; left > 0; left = wait - s.Quiet() {
			select {
			case <-done:
				return
			case <-time.After(left):
			}
		}
		s.Close()
	}()
	st, err := s.Open()
	if err != nil {
		return err
	}
	defer st.Close()
	q := binary.BigEndian.AppendUint32([]byte{kindLease}, uint32(min(max(left, 0), Lease)/time.Second))
	if _, err := st.Write(q); err != nil {
		return err
	}
	b := make([]byte, 1)
	if _, err := io.ReadFull(st, b); err != nil {
		return err
	}
	if b[0] != kindLease {
		return errors.New("the worker does not answer as one")
	}
	return nil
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
