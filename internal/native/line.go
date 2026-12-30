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
	lineWait  = 2 * time.Minute // for an answer
)

// line is a lasting exec of `iwato-netd admin`: starting one takes much longer
// than a request. It carries one request at a time.
type line struct {
	io.ReadWriteCloser
	in *json.Decoder
}

// ask closes the line when ctx ends: a change its caller gave up must not
// arrive after a newer one.
func (l *line) ask(ctx context.Context, q netd.Request) (a netd.Answer, err error) {
	b, err := json.Marshal(q)
	if err != nil {
		return a, err
	}
	stop := context.AfterFunc(ctx, func() { l.Close() })
	_, werr := l.Write(b)
	err = l.in.Decode(&a) // has the reason when the exec ended
	if !stop() {
		return a, ctx.Err()
	}
	if err != nil {
		l.Close()
		return a, errors.Join(err, werr)
	}
	return a, nil
}

// ask sends q once: without an answer it is not known whether it was carried
// out. Secrets go by standard input.
func (r *Runtime) ask(ctx context.Context, id string, q netd.Request) (a netd.Answer, err error) {
	ctx, cancel := context.WithTimeout(ctx, lineWait)
	defer cancel()
	l, err := r.line(ctx, id)
	if err == nil {
		a, err = l.ask(ctx, q)
	}
	if err != nil {
		return a, fmt.Errorf("asking iwato-netd: %w", err)
	}
	r.keep(id, l)
	return a, nil
}

// line is a kept one that still answers, or a new one.
func (r *Runtime) line(ctx context.Context, id string) (*line, error) {
	r.mu.Lock()
	kept := r.lines[id]
	if n := len(kept); n > 0 {
		l := kept[n-1]
		r.lines[id] = kept[:n-1]
		r.mu.Unlock()
		check, cancel := context.WithTimeout(ctx, lineCheck)
		defer cancel()
		if _, err := l.ask(check, netd.Request{}); err == nil {
			return l, nil
		}
		r.mu.Lock()
		kept = r.lines[id]
		delete(r.lines, id) // the others are likely as broken
		for _, l := range kept {
			l.Close()
		}
	}
	r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rw, err := r.dial(id)
	if err != nil {
		return nil, err
	}
	return &line{rw, json.NewDecoder(rw)}, nil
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
	return &adminExec{in, out, cmd.Process.Kill}, nil
}

type adminExec struct {
	io.WriteCloser
	*io.PipeReader
	kill func() error
}

func (e *adminExec) Close() error {
	_ = e.kill() // before it passes on what it was given
	return e.PipeReader.Close()
}
