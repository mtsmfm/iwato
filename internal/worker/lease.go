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
	// Writing waits too, behind an upload that is stuck.
	defer time.AfterFunc(wait, func() { s.Close() }).Stop()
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

// Handle serves a stream, handing one to the daemon to daemon.
func (l *Leased) Handle(st *mux.Stream, daemon func(*mux.Stream)) {
	b := make([]byte, 5)
	if _, err := io.ReadFull(st, b[:1]); err != nil {
		return
	}
	switch b[0] {
	case kindDaemon:
		daemon(st)
	case kindLease:
		if _, err := io.ReadFull(st, b[1:]); err != nil {
			return
		}
		_, _ = st.Write(b[:1])
		l.mu.Lock()
		l.timer.Reset(min(time.Duration(binary.BigEndian.Uint32(b[1:]))*time.Second, Lease))
		l.mu.Unlock()
	}
}
