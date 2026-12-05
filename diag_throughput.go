package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"

	"iwato/internal/openshell/client"
)

// Diagnosis of WebDAV's upload speed (not for main): how fast bytes go
// through OpenShell's exec relay (stdin, stdout) and through SFTP over it
// (the daemon's server, as WebDAV uses it), to tell the relay from the
// SFTP server.
//
//	GET /api/sandboxes/NAME/diag-throughput[?mb=N]

type diagExecer interface {
	diagExec(ctx context.Context, w Sandbox, argv []string) (*client.Process, error)
}

func (o *OpenShell) diagExec(ctx context.Context, w Sandbox, argv []string) (*client.Process, error) {
	_, conn, err := o.clients(ctx)
	if err != nil {
		return nil, err
	}
	return client.Start(ctx, conn, openshellWorkspace, w.Name, argv, client.Options{})
}

func (s *Server) handleDiagThroughput(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	sb, ok := s.sandboxFor(w, parts, 2)
	if !ok || !s.require(w, r, false) {
		return
	}
	mb, _ := strconv.Atoi(r.URL.Query().Get("mb"))
	if mb <= 0 || mb > 8192 {
		mb = 1024
	}
	n := int64(mb) << 20
	// The server's ReadTimeout would end the request's context midway.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	ctx := r.Context()
	line := func(what string, start time.Time, bytes int64, err error) {
		el := time.Since(start)
		msg := fmt.Sprintf("%-34s %5d MiB in %6.2fs: %6.1f MB/s", what, bytes>>20, el.Seconds(), float64(bytes)/1e6/el.Seconds())
		if err != nil {
			msg += " (error: " + err.Error() + ")"
		}
		log.Printf("diag: throughput %s: %s", sb.Name, msg)
		fmt.Fprintln(w, msg)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	fmt.Fprintf(w, "%s, %d MiB each\n", sb.Name, mb)

	if ex, ok := s.rt.(diagExecer); ok {
		for _, chunk := range []int{32 << 10, 1 << 20} {
			start := time.Now()
			got, err := diagStdin(ctx, ex, sb, n, chunk)
			line(fmt.Sprintf("exec stdin, %d KiB writes", chunk>>10), start, got, err)
		}
		start := time.Now()
		got, err := diagStdout(ctx, ex, sb, n)
		line("exec stdout", start, got, err)
	} else {
		fmt.Fprintln(w, "exec: not available with this runtime")
	}

	if s.files == nil {
		fmt.Fprintln(w, "SFTP: not available")
		return
	}
	root, err := s.filesRoot(ctx, sb)
	if err != nil {
		fmt.Fprintln(w, "SFTP root:", err)
		return
	}
	rel, err := root.sftpPath(homeDir+"/.iwato-diag-throughput", false)
	if err != nil {
		fmt.Fprintln(w, "SFTP path:", err)
		return
	}
	_ = s.files.DoAt(ctx, sb.Name, root.Path, "diag throughput", func(c *sftp.Client) error {
		defer c.Remove(rel)
		start := time.Now()
		f, err := c.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
		var wrote int64
		if err == nil {
			wrote, err = f.ReadFromWithConcurrency(io.LimitReader(diagZero{}, n), 64)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
		line("SFTP write, 64 x 32 KiB in flight", start, wrote, err)
		if err != nil {
			return err
		}
		start = time.Now()
		f, err = c.Open(rel)
		var read int64
		if err == nil {
			read, err = f.WriteTo(io.Discard)
			f.Close()
		}
		line("SFTP read", start, read, err)
		return err
	})
}

// diagStdin sends n bytes to wc -c in writes of chunk bytes and returns the
// count wc read.
func diagStdin(ctx context.Context, ex diagExecer, sb Sandbox, n int64, chunk int) (int64, error) {
	p, err := ex.diagExec(ctx, sb, []string{"wc", "-c"})
	if err != nil {
		return 0, err
	}
	defer p.Close()
	out := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(p); out <- b }()
	b := make([]byte, chunk)
	for sent := int64(0); sent < n; sent += int64(len(b)) {
		if _, err := p.Write(b[:min(int64(len(b)), n-sent)]); err != nil {
			return sent, err
		}
	}
	_ = p.CloseWrite()
	got, err := strconv.ParseInt(strings.TrimSpace(string(<-out)), 10, 64)
	if err == nil && got != n {
		err = fmt.Errorf("wc read %d", got)
	}
	return got, err
}

// diagStdout reads n bytes a command prints.
func diagStdout(ctx context.Context, ex diagExecer, sb Sandbox, n int64) (int64, error) {
	p, err := ex.diagExec(ctx, sb, []string{"sh", "-c", "yes 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde | head -c " + strconv.FormatInt(n, 10)})
	if err != nil {
		return 0, err
	}
	defer p.Close()
	_ = p.CloseWrite()
	got, err := io.Copy(io.Discard, p)
	if err == nil && got != n {
		err = fmt.Errorf("got %d", got)
	}
	return got, err
}

type diagZero struct{}

func (diagZero) Read(b []byte) (int, error) { return len(b), nil }
