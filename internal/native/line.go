package native

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"iwato/internal/netd"
	"iwato/internal/sandboxinit"
)

const (
	linesKept = 2               // unused ones per netd
	lineCheck = 5 * time.Second // for a kept one to answer again
	lineWait  = 2 * time.Minute // for an answer, whether or not the caller waits
)

// line is a lasting exec of `iwato-netd admin`: starting one takes much longer
// than a request. It carries one request at a time.
type line struct {
	io.ReadWriteCloser
	in *json.Decoder
}

func (l *line) ask(q netd.Request, wait time.Duration) (a netd.Answer, err error) {
	defer time.AfterFunc(wait, func() { l.Close() }).Stop()
	b, err := json.Marshal(q)
	if err != nil {
		return a, err
	}
	_, werr := l.Write(b)
	if err = l.in.Decode(&a); err != nil { // has the reason when the exec ended
		return a, errors.Join(err, werr)
	}
	return a, nil
}

// ask sends q once: without an answer it is not known whether it was carried
// out. Secrets go by standard input.
func (r *Runtime) ask(ctx context.Context, id string, q netd.Request) (a netd.Answer, err error) {
	if err := ctx.Err(); err != nil {
		return a, err
	}
	done := make(chan struct{})
	var got netd.Answer
	var failed error
	go func() { // a caller that leaves does not cost the line
		defer close(done)
		l, err := r.line(id)
		if err == nil {
			if got, err = l.ask(q, lineWait); err == nil {
				r.keep(id, l)
			} else {
				l.Close()
			}
		}
		if err != nil {
			failed = fmt.Errorf("asking iwato-netd: %w", err)
		}
	}()
	select {
	case <-done:
		return got, failed
	case <-ctx.Done():
		return a, ctx.Err()
	}
}

// line is a kept one that still answers, or a new one.
func (r *Runtime) line(id string) (*line, error) {
	for {
		r.mu.Lock()
		kept := r.lines[id]
		if len(kept) == 0 {
			r.mu.Unlock()
			rw, err := r.dial(id)
			if err != nil {
				return nil, err
			}
			return &line{rw, json.NewDecoder(rw)}, nil
		}
		l := kept[len(kept)-1]
		r.lines[id] = kept[:len(kept)-1]
		r.mu.Unlock()
		if _, err := l.ask(netd.Request{}, lineCheck); err == nil {
			return l, nil
		}
		l.Close()
	}
}

func (r *Runtime) keep(id string, l *line) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines[id]) >= linesKept {
		l.Close()
		return
	}
	r.lines[id] = append(r.lines[id], l)
}

// exec starts `iwato-netd admin`. Reading tells why it ended.
func (r *Runtime) exec(id string) (io.ReadWriteCloser, error) {
	cmd := r.Command("container", "exec", "-i", "--user", asUser(sandboxinit.NetdID), id, "/iwato-netd", "admin")
	stderr := &tail{max: 4 << 10}
	out, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		err := cmp.Or(cmd.Wait(), io.EOF)
		w.CloseWithError(fmt.Errorf("the exec ended: %w: %s", err, strings.TrimSpace(stderr.String())))
	}()
	return &adminExec{execPipe{in, out, cmd.Process.Kill}, out}, nil
}

type adminExec struct {
	execPipe
	out *io.PipeReader
}

func (e *adminExec) Close() error {
	e.out.Close() // a reader need not wait for the end
	return e.execPipe.Close()
}
