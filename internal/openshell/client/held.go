package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"google.golang.org/grpc"

	"iwato/internal/hostterm"
	"iwato/internal/termd"
)

// ErrNoDaemon is the error when the sandbox has no usable daemon (an image
// without iwato-entrypoint, or a sandbox made before the WSLc driver placed
// iwato-term): what the exec printed is not the daemon's.
var ErrNoDaemon = errors.New("the sandbox has no terminal daemon (iwato-entrypoint)")

// termCommand runs bin with args, or exits quietly when the sandbox has no
// bin (the exec would fail as one that cannot start). bin may be several
// paths separated by ':', the first one there running (the daemon's path
// in the image, then where the WSLc driver placed it in older sandboxes).
func termCommand(bin string, args ...string) []string {
	return append([]string{"/bin/sh", "-c", `IFS=:; for b in $0; do if test -x "$b"; then exec "$b" "$@"; fi; done; exit 111`, bin}, args...)
}

// AttachHeld attaches the terminal name of the daemon with key, which
// starts it with cmd (and the exec's environment, env added) when it does
// not run and cmd is given. A size of 0×0 keeps the terminal's. ctx bounds
// the wait for the daemon's hello, not the attachment.
func AttachHeld(ctx context.Context, conn grpc.ClientConnInterface, workspace, sandbox, bin, key, name string, cols, rows int, cmd []string, env map[string]string) (*hostterm.Held, error) {
	args := []string{"attach", "-spawn", "-key", key, "-cols", strconv.Itoa(cols), "-rows", strconv.Itoa(rows), name}
	if len(cmd) > 0 {
		args = append(append(args, "--"), cmd...)
	}
	p, err := Start(context.Background(), conn, workspace, sandbox, termCommand(bin, args...), Options{Env: env})
	if err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(p, 64<<10)
	kind, payload, err := first(ctx, p, r)
	if err == nil {
		switch kind {
		case termd.KindHello:
			var hello termd.Hello
			if json.Unmarshal(payload, &hello) == nil {
				return hostterm.NewHeld(p, r, hello), nil
			}
			err = ErrNoDaemon
		case termd.KindError:
			err = daemonError(payload)
		default:
			err = ErrNoDaemon
		}
	}
	p.Close()
	return nil, err
}

// first reads the exec's first message within ctx. What is not this
// protocol (a missing binary's shell error, nothing at all) is ErrNoDaemon;
// a failed exec is its error.
func first(ctx context.Context, p *Process, r *bufio.Reader) (byte, []byte, error) {
	type msg struct {
		kind    byte
		payload []byte
		err     error
	}
	got := make(chan msg, 1)
	go func() {
		k, b, err := termd.ReadMessage(r)
		got <- msg{k, b, err}
	}()
	select {
	case m := <-got:
		if m.err == nil {
			return m.kind, m.payload, nil
		}
		// A failed exec (the gateway, the connection) is not the daemon's
		// absence: it says nothing about the sandbox.
		select {
		case <-p.done:
			if p.err != nil {
				return 0, nil, p.err
			}
		case <-time.After(2 * time.Second):
		}
		return 0, nil, ErrNoDaemon
	case <-ctx.Done():
		p.Close()
		return 0, nil, fmt.Errorf("no answer from the terminal daemon: %w", ctx.Err())
	}
}

// daemonError is an error message's error: a *termd.Error, or ErrNoDaemon
// when the CLI could not reach (or start) the daemon.
func daemonError(payload []byte) error {
	var e termd.Error
	if json.Unmarshal(payload, &e) != nil {
		return ErrNoDaemon
	}
	if e.Code == termd.ErrUnavailable {
		return fmt.Errorf("%w: %s", ErrNoDaemon, e.Message)
	}
	return &e
}

// request runs a list or kill of the daemon with key and returns its answer.
func request(ctx context.Context, conn grpc.ClientConnInterface, workspace, sandbox string, args []string) (byte, []byte, error) {
	p, err := Start(ctx, conn, workspace, sandbox, args, Options{})
	if err != nil {
		return 0, nil, err
	}
	defer p.Close()
	kind, payload, err := first(ctx, p, bufio.NewReader(p))
	if err == nil && kind == termd.KindError {
		err = daemonError(payload)
	}
	return kind, payload, err
}

// ListHeld lists the terminals of the daemon with key, starting it when it
// does not run (in a sandbox whose main process it is not).
func ListHeld(ctx context.Context, conn grpc.ClientConnInterface, workspace, sandbox, bin, key string) (*termd.List, error) {
	kind, payload, err := request(ctx, conn, workspace, sandbox, termCommand(bin, "list", "-spawn", "-key", key))
	if err != nil {
		return nil, err
	}
	var l termd.List
	if kind != termd.KindListed || json.Unmarshal(payload, &l) != nil {
		return nil, ErrNoDaemon
	}
	return &l, nil
}

// KillHeld ends the terminal name of the daemon with key and returns once
// it ended (or it was not running).
func KillHeld(ctx context.Context, conn grpc.ClientConnInterface, workspace, sandbox, bin, key, name string) error {
	kind, _, err := request(ctx, conn, workspace, sandbox, termCommand(bin, "kill", "-key", key, name))
	var e *termd.Error
	if errors.As(err, &e) && e.Code == termd.ErrAbsent {
		return nil
	}
	if err == nil && kind != termd.KindKilled {
		err = ErrNoDaemon
	}
	return err
}
