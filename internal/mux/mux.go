// Package mux carries many byte streams over one pipe: the exec into a
// sandbox that Iwato keeps open (`iwato-init bridge`, ADR 0052). Each stream
// has its own window, so one that is not read does not hold up the others.
//
// A frame is a type byte, the stream's number and the payload's length (both
// big-endian uint32), and the payload. A side ignores frame types it does not
// know and frames for streams it has closed.
package mux

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sync"
	"time"
)

const (
	frameOpen   byte = 'o' // from the client
	frameData   byte = 'd'
	frameEOF    byte = 'e' // the sender writes no more, but still reads
	frameClose  byte = 'c' // the sender neither writes nor reads
	frameWindow byte = 'w' // uint32: that many more bytes may be sent
	frameWiden  byte = 'g' // as frameWindow, and that many more may be in flight
)

const (
	headSize = 9
	maxData  = 32 << 10
	// window is what one stream may have in flight at first, and always with a
	// peer that does not know frameWiden.
	window = 256 << 10
	// wide is the most it is widened to: window alone would be 1 or 2 MB a second
	// to a machine far away.
	wide = 4 << 20
	// widenWithin is how soon a window's worth has to be read for the next to be
	// twice that. On a slow line more would only wait on the way, and what other
	// streams send behind it.
	widenWithin = time.Second
	// maxStreams bounds what a client may open at once.
	maxStreams = 1024
	// drainWait is how long what was received last has to go out once the pipe
	// ended.
	drainWait = 15 * time.Second
)

var (
	// ErrClosed is a closed stream's or session's error.
	ErrClosed   = errors.New("mux: closed")
	errProtocol = errors.New("mux: protocol error")
)

// Session is one side of a pipe.
type Session struct {
	rw       io.ReadWriteCloser
	handle   func(*Stream) // the server's
	handlers sync.WaitGroup
	wmu      sync.Mutex // one frame at a time
	mu       sync.Mutex
	next     uint32
	peers    map[uint32]*Stream
	err      error
	done     chan struct{}
}

// Client returns the side that opens streams.
func Client(rw io.ReadWriteCloser) *Session {
	s := newSession(rw)
	go s.read()
	return s
}

// Serve calls handle, in a goroutine of its own, for each stream the client
// opens, until the pipe ends and every handle has returned, or drainWait after
// it. The stream is closed when handle returns.
func Serve(rw io.ReadWriteCloser, handle func(*Stream)) error {
	s := newSession(rw)
	s.handle = handle
	s.read()
	drained := make(chan struct{})
	go func() { s.handlers.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-time.After(drainWait):
	}
	if errors.Is(s.err, io.EOF) {
		return nil
	}
	return s.err
}

func newSession(rw io.ReadWriteCloser) *Session {
	return &Session{rw: rw, peers: map[uint32]*Stream{}, done: make(chan struct{})}
}

// Open starts a stream.
func (s *Session) Open() (*Stream, error) {
	s.mu.Lock()
	if s.err != nil || s.next == 1<<32-1 {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	s.next++
	st := s.add(s.next)
	s.mu.Unlock()
	if err := s.write(frameOpen, st.id, nil); err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

// Close ends the session and its streams.
func (s *Session) Close() error {
	s.fail(ErrClosed)
	return nil
}

// CloseWith is Close with the reason for Err.
func (s *Session) CloseWith(err error) { s.fail(err) }

// Err is why the session has ended: ErrClosed after Close, nil before the end.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Done is closed when the session has ended.
func (s *Session) Done() <-chan struct{} { return s.done }

// add registers a stream; s.mu is held.
func (s *Session) add(id uint32) *Stream {
	st := &Stream{s: s, id: id, credit: window, inFlight: window, takes: window, done: make(chan struct{})}
	st.cond.L = &st.mu
	s.peers[id] = st
	return st
}

func (s *Session) fail(err error) {
	s.mu.Lock()
	if s.err != nil {
		s.mu.Unlock()
		return
	}
	s.err = err
	peers := s.peers
	s.peers = map[uint32]*Stream{}
	close(s.done)
	s.mu.Unlock()
	s.rw.Close()
	for _, st := range peers {
		st.peerClosed()
	}
}

func (s *Session) write(kind byte, id uint32, p []byte) error {
	b := append(make([]byte, headSize), p...)
	b[0] = kind
	binary.BigEndian.PutUint32(b[1:], id)
	binary.BigEndian.PutUint32(b[5:], uint32(len(p)))
	s.wmu.Lock()
	_, err := s.rw.Write(b)
	s.wmu.Unlock()
	if err != nil {
		s.fail(err)
		return ErrClosed
	}
	return nil
}

// read takes frames until the pipe ends. It never writes or waits for a
// stream: both sides could otherwise wait for each other.
func (s *Session) read() {
	var head [headSize]byte
	buf := make([]byte, maxData)
	for {
		if _, err := io.ReadFull(s.rw, head[:]); err != nil {
			s.fail(err)
			return
		}
		id, n := binary.BigEndian.Uint32(head[1:]), binary.BigEndian.Uint32(head[5:])
		if n > maxData {
			s.fail(errProtocol)
			return
		}
		p := buf[:n]
		if _, err := io.ReadFull(s.rw, p); err != nil {
			s.fail(err)
			return
		}
		if !s.take(head[0], id, p) {
			s.fail(errProtocol)
			return
		}
	}
}

func (s *Session) take(kind byte, id uint32, p []byte) bool {
	s.mu.Lock()
	st := s.peers[id]
	if kind == frameOpen {
		defer s.mu.Unlock()
		if s.handle == nil || st != nil {
			return false
		}
		if len(s.peers) >= maxStreams {
			go s.write(frameClose, id, nil)
			return true
		}
		st = s.add(id)
		s.handlers.Go(func() {
			defer st.Close()
			s.handle(st)
		})
		return true
	}
	s.mu.Unlock()
	if st == nil {
		return true
	}
	switch kind {
	case frameData:
		return st.receive(p)
	case frameEOF:
		st.mu.Lock()
		st.eof = true
		st.cond.Broadcast()
		st.mu.Unlock()
	case frameClose:
		s.forget(id)
		st.peerClosed()
	case frameWindow, frameWiden:
		if len(p) != 4 {
			return false
		}
		n := int(binary.BigEndian.Uint32(p))
		st.mu.Lock()
		if kind == frameWiden {
			st.inFlight += n
		}
		st.credit += n
		ok := st.credit <= st.inFlight && st.inFlight <= wide
		st.cond.Broadcast()
		st.mu.Unlock()
		return ok
	}
	return true
}

func (s *Session) forget(id uint32) {
	s.mu.Lock()
	delete(s.peers, id)
	s.mu.Unlock()
}

// Stream is one connection. Read and Write may run at the same time, but not
// two Reads or two Writes.
type Stream struct {
	s    *Session
	id   uint32
	send sync.Mutex // data and the EOF after it; taken before mu
	mu   sync.Mutex
	cond sync.Cond // on mu: any change below

	buf      []byte // received, not read
	unacked  int    // read, not given back to the peer's credit
	takes    int    // what the peer may have in flight
	read     int    // since
	since    time.Time
	credit   int  // what may be sent
	inFlight int  // the most credit there can be
	eof      bool // the peer writes no more
	gone     bool // the peer closed, or the session ended
	finished bool // CloseWrite
	closed   bool // Close
	done     chan struct{}
	until    time.Time // reads end then, unless zero
	timer    *time.Timer
}

// Done is closed when the peer has closed the stream (not only finished
// writing) or the session has ended.
func (st *Stream) Done() <-chan struct{} { return st.done }

func (st *Stream) peerClosed() {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.gone {
		st.gone = true
		close(st.done)
		st.cond.Broadcast()
	}
}

func (st *Stream) receive(p []byte) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return true
	}
	if st.eof || len(st.buf)+st.unacked+len(p) > st.takes {
		return false
	}
	st.buf = append(st.buf, p...)
	st.cond.Broadcast()
	return true
}

// Read returns io.EOF once the peer finished writing, and ErrClosed when it
// closed the stream without that; what came before is read first.
func (st *Stream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	st.mu.Lock()
	for len(st.buf) == 0 && !st.eof && !st.gone && !st.closed && !st.late() {
		st.cond.Wait()
	}
	if st.late() && !st.closed {
		defer st.mu.Unlock()
		return 0, os.ErrDeadlineExceeded
	}
	if st.closed || len(st.buf) == 0 {
		defer st.mu.Unlock()
		if st.eof && !st.closed {
			return 0, io.EOF
		}
		return 0, ErrClosed
	}
	n := copy(p, st.buf)
	if st.buf = st.buf[n:]; len(st.buf) == 0 {
		st.buf = nil
	}
	st.unacked += n
	give, more := 0, 0
	if st.unacked >= window/2 && !st.eof && !st.gone {
		give, st.unacked = st.unacked, 0
		if st.read += give; st.read >= st.takes && st.takes < wide {
			if time.Since(st.since) < widenWithin {
				more = st.takes
				st.takes += more
			}
			st.read, st.since = 0, time.Now()
		}
	}
	st.mu.Unlock()
	if more > 0 {
		_ = st.s.write(frameWiden, st.id, binary.BigEndian.AppendUint32(nil, uint32(more)))
	}
	if give > 0 {
		_ = st.s.write(frameWindow, st.id, binary.BigEndian.AppendUint32(nil, uint32(give)))
	}
	return n, nil
}

func (st *Stream) late() bool { return !st.until.IsZero() && !time.Now().Before(st.until) }

// SetReadDeadline is net.Conn's.
func (st *Stream) SetReadDeadline(t time.Time) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	if st.until = t; !t.IsZero() && !st.closed {
		st.timer = time.AfterFunc(time.Until(t), func() {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.cond.Broadcast()
		})
	}
	st.cond.Broadcast()
	return nil
}

func (st *Stream) Write(p []byte) (int, error) {
	sent := 0
	for sent < len(p) {
		st.mu.Lock()
		for st.credit == 0 && !st.gone && !st.closed && !st.finished {
			st.cond.Wait()
		}
		st.mu.Unlock()
		n, err := st.sendData(p[sent:])
		sent += n
		if err != nil {
			return sent, err
		}
	}
	return sent, nil
}

// sendData sends what there is credit for.
func (st *Stream) sendData(p []byte) (int, error) {
	st.send.Lock()
	defer st.send.Unlock()
	st.mu.Lock()
	if st.gone || st.closed || st.finished {
		st.mu.Unlock()
		return 0, ErrClosed
	}
	n := min(len(p), st.credit, maxData)
	st.credit -= n
	st.mu.Unlock()
	return n, st.s.write(frameData, st.id, p[:n])
}

// CloseWrite tells the peer that no more is written; reading goes on.
func (st *Stream) CloseWrite() error {
	st.mu.Lock()
	skip := st.finished || st.closed || st.gone
	st.finished = true
	st.cond.Broadcast()
	st.mu.Unlock()
	if skip {
		return nil
	}
	st.send.Lock()
	defer st.send.Unlock()
	return st.s.write(frameEOF, st.id, nil)
}

// Close gives the stream up: what the peer still sends is dropped.
func (st *Stream) Close() error {
	st.mu.Lock()
	tell := !st.closed && !st.gone
	st.closed, st.buf = true, nil
	st.cond.Broadcast()
	st.mu.Unlock()
	st.s.forget(st.id)
	if tell {
		_ = st.s.write(frameClose, st.id, nil)
	}
	return nil
}
