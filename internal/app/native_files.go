package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"time"

	"iwato/internal/dav"
	"iwato/internal/ingress"
	"iwato/internal/native"
	"iwato/internal/termd"
)

// DialFiles opens the sandbox's files, from /.
func (n *Native) DialFiles(ctx context.Context, w Sandbox) (dav.Transport, error) {
	if err := n.prepared(ctx); err != nil {
		return nil, err
	}
	f, err := n.rt.Files(ctx, w.Name)
	if errors.Is(err, native.ErrStopped) {
		return nil, dav.ErrStopped
	}
	if err != nil {
		return nil, err
	}
	return dav.WithRoot(f, "/"), nil
}

// output runs a program in the sandbox as its user, and returns at most limit
// bytes of what it prints, and its status. cut: there was more, and it was ended.
func (n *Native) output(ctx context.Context, name string, limit int, cmd ...string) (out []byte, cut bool, status int, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p, err := n.rt.RunIn(ctx, name, termd.Run{Cmd: cmd})
	if err != nil {
		return nil, false, 0, err
	}
	defer p.Close()
	_ = p.CloseWrite()
	if out, err = io.ReadAll(io.LimitReader(p, int64(limit))); err == nil && len(out) < limit {
		status, err = p.Wait()
	}
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return out, len(out) == limit, status, err
}

func (n *Native) IndexFiles(ctx context.Context, w Sandbox, root string, limit int) ([]indexEntry, bool, error) {
	return indexFiles(root, limit, func(argv []string) ([]byte, bool, int, error) {
		out, cut, status, err := n.output(ctx, w.Name, maxIndexBytes, argv...)
		if cut { // the last name too
			out = out[:bytes.LastIndexByte(out, 0)+1]
		}
		return out, cut, status, err
	})
}

// DialPort connects to a port of the sandbox's loopback, of either family.
func (n *Native) DialPort(ctx context.Context, sandbox, _ string, port uint16) (net.Conn, error) {
	if err := n.prepared(ctx); err != nil {
		return nil, err
	}
	c, err := n.rt.DialPort(ctx, sandbox, port)
	switch {
	case errors.Is(err, native.ErrPortClosed):
		return nil, fmt.Errorf("%w: %v", ingress.ErrRefused, err)
	case errors.Is(err, native.ErrStopped):
		return nil, fmt.Errorf("%w: %v", ingress.ErrStopped, err)
	}
	return c, err
}

func (n *Native) ForgetPorts(string) {}

func (n *Native) ListeningPorts(ctx context.Context, w Sandbox) ([]ingress.ListenPort, error) {
	out, _, _, err := n.output(ctx, w.Name, 4<<20, "sh", "-c", ingress.ListenScript)
	if err != nil {
		return nil, err
	}
	return ingress.ParseProcNetTCP(string(out)), nil
}

func (n *Native) RunScript(ctx context.Context, w Sandbox, script string) ([]byte, error) {
	out, _, _, err := n.output(ctx, w.Name, 64<<10, "sh", "-c", script)
	return out, err
}

func (n *Native) ResourceStats(ctx context.Context, w Sandbox) (string, error) {
	arg := ""
	if w.GPU {
		arg = "gpu"
	}
	out, _, _, err := n.output(ctx, w.Name, 64<<10, "/bin/sh", "-c", statsScript, "iwato-stats", arg)
	return string(out), err
}

func (n *Native) HomeUsage(ctx context.Context, w Sandbox) (string, error) {
	out, _, _, err := n.output(ctx, w.Name, 1<<20, "/bin/sh", "-c", duScript, "iwato-du", homeDir)
	return string(out), err
}

func (n *Native) WriteURLs(ctx context.Context, name, section string) error {
	out, _, status, err := n.output(ctx, name, 64<<10, "/bin/sh", "-c", urlsScript, "iwato-agents-md", section)
	if err == nil && status != 0 {
		err = fmt.Errorf("exit %d: %s", status, strings.TrimSpace(string(out)))
	}
	return err
}

// place runs a script that writes files in a started sandbox. It only logs what
// goes wrong: a sandbox without a shell or a home still starts.
func (n *Native) place(ctx context.Context, name, what, script, arg string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, _, status, err := n.output(ctx, name, 64<<10, "/bin/sh", "-c", script, "iwato-place", arg)
	if s := strings.TrimSpace(string(out)); s != "" || status != 0 || err != nil {
		log.Printf("%s %s: exit %d %v %s", what, name, status, english(err), s)
	}
}

func (n *Native) placeAgentFiles(ctx context.Context, name string) {
	n.place(ctx, name, "agent files", agentFilesScript, "/AGENTS.md")
}

func (n *Native) writeTermEnv(ctx context.Context, name string) {
	list, attached, err := n.ListProviders(ctx)
	if err != nil { // the file still gets the lines that need no provider
		log.Printf("terminal env %s: %v", name, english(err))
	}
	n.tzMu.Lock()
	tz := n.timezone
	n.tzMu.Unlock()
	n.place(ctx, name, "terminal env", termEnvScript, termEnvContent(hasClaudeSignIn(list, attached[name]), codexAccountOf(list, attached[name]), sandboxTimezone(tz)))
}

// SetTimezone changes the sandboxes' time zone (Config.Timezone).
func (n *Native) SetTimezone(setting string) {
	n.tzMu.Lock()
	defer n.tzMu.Unlock()
	n.timezone = setting
}

// RewriteTermEnv writes the file again in those of names that run.
func (n *Native) RewriteTermEnv(ctx context.Context, names []string) {
	if n.prepared(ctx) != nil {
		return
	}
	for _, name := range names {
		if box, err := n.rt.Box(ctx, name); err == nil && box.Running {
			n.writeTermEnv(ctx, name)
		}
	}
}
