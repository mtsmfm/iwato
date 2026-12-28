package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"iwato/internal/mux"
	"iwato/internal/sandboxinit"
	"iwato/internal/termd"
)

// ErrStopped is the error for a sandbox that does not run.
var ErrStopped = errors.New("the sandbox does not run")

// A sandbox has an exec of `iwato-init bridge` for each use, opened when first
// needed, so that a large download holds up no terminal.
const (
	useTerminals = "terminals"
	useFiles     = "files"
	usePorts     = "ports"
)

const (
	bridgeWait = 20 * time.Second // for a new one to answer
	bridgeEnd  = 2 * time.Second  // for the exec of a closed one to end
	// Each one is asked every bridgeCheck: an exec can hang without an end.
	bridgeCheck = 30 * time.Second
)

type bridgeKey struct{ box, use string }

type bridge struct {
	ready chan struct{} // closed once s or err is set
	s     *mux.Session
	err   error
}

func (b *bridge) over() bool {
	select {
	case <-b.ready:
	default:
		return false
	}
	if b.err != nil {
		return true
	}
	select {
	case <-b.s.Done():
		return true
	default:
		return false
	}
}

// open starts a stream to the sandbox's daemon.
func (r *Runtime) open(ctx context.Context, name, use string) (*mux.Stream, error) {
	key := bridgeKey{name, use}
	for {
		r.mu.Lock()
		b, had := r.bridges[key]
		if !had || b.over() {
			had = false
			b = &bridge{ready: make(chan struct{})}
			r.bridges[key] = b
			go func() {
				defer close(b.ready)
				ctx, cancel := context.WithTimeout(context.Background(), bridgeWait)
				defer cancel()
				b.s, b.err = r.connect(ctx, name)
			}()
		}
		r.mu.Unlock()
		select {
		case <-b.ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if b.err != nil {
			return nil, b.err
		}
		st, err := b.s.Open()
		if err != nil && had { // it ended just now
			continue
		}
		return st, err
	}
}

func (r *Runtime) closeBridges(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, b := range r.bridges {
		if key.box == name {
			delete(r.bridges, key)
			go func() {
				if <-b.ready; b.err == nil {
					b.s.Close()
				}
			}()
		}
	}
}

// connect starts an exec of the bridge and has the daemon answer over it.
func (r *Runtime) connect(ctx context.Context, name string) (*mux.Session, error) {
	box, err := r.Box(ctx, name)
	if err != nil {
		return nil, err
	}
	if !box.Running {
		return nil, ErrStopped
	}
	cmd := r.Command("container", "exec", "-i", "--user", asUser(sandboxinit.BridgeID), box.ID, sandboxinit.InitPath, "bridge")
	stderr := &tail{max: 4 << 10}
	cmd.Stderr = stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := mux.Client(&execPipe{in, out, cmd.Process.Kill})
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		<-s.Done()
		_ = cmd.Wait()
	}()
	st, err := s.Open()
	if err == nil {
		_, _, err = request(ctx, st, termd.KindList, nil)
	}
	if err != nil {
		s.Close()
		<-ended
		return nil, fmt.Errorf("reaching into the sandbox: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	go check(s, bridgeCheck, bridgeWait)
	return s, nil
}

// check closes s, and with it what waits on it, once it does not answer.
func check(s *mux.Session, every, wait time.Duration) {
	for {
		select {
		case <-s.Done():
			return
		case <-time.After(every):
		}
		silent := time.AfterFunc(wait, func() { s.Close() })
		if st, err := s.Open(); err == nil {
			_, _, _ = request(context.Background(), st, termd.KindList, nil)
		}
		silent.Stop()
	}
}

type execPipe struct {
	io.WriteCloser
	io.Reader
	kill func() error
}

// Close ends the exec's input, on which it ends itself, and else kills it.
func (p *execPipe) Close() error {
	time.AfterFunc(bridgeEnd, func() { _ = p.kill() })
	go p.WriteCloser.Close() // may wait for a write that hangs
	return nil
}

// tail keeps the last bytes written.
type tail struct {
	bytes.Buffer
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	n := len(p)
	t.Buffer.Write(p)
	if over := t.Len() - t.max; over > 0 {
		t.Next(over)
	}
	return n, nil
}

// request sends one message on a new stream and returns the answer, a
// *termd.Error when that is one. The stream is closed.
func request(ctx context.Context, st *mux.Stream, kind byte, v any) (byte, []byte, error) {
	defer st.Close()
	defer context.AfterFunc(ctx, func() { st.Close() })()
	if err := termd.WriteJSON(st, kind, v); err != nil {
		return 0, nil, orCause(ctx, err)
	}
	return answer(ctx, st)
}

func answer(ctx context.Context, r io.Reader) (byte, []byte, error) {
	kind, p, err := termd.ReadMessage(r)
	if err != nil {
		return 0, nil, orCause(ctx, err)
	}
	if kind == termd.KindError {
		return 0, nil, refusal(p)
	}
	return kind, p, nil
}

func orCause(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (r *Runtime) request(ctx context.Context, name, use string, kind byte, v any) (byte, []byte, error) {
	st, err := r.open(ctx, name, use)
	if err != nil {
		return 0, nil, err
	}
	return request(ctx, st, kind, v)
}
