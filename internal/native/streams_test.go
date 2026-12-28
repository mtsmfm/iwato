//go:build linux && !uitest

package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"iwato/internal/dav"
	"iwato/internal/mux"
	"iwato/internal/rootsftp"
	"iwato/internal/termd"
)

// The test binary is also a sandbox's daemon behind a bridge, and its SFTP
// server.
func TestMain(m *testing.M) {
	switch os.Getenv("IWATO_TEST_AS") {
	case "bridge":
		_ = mux.Serve(stdio{}, func(st *mux.Stream) {
			c, err := net.Dial("unix", os.Getenv("IWATO_TEST_SOCKET"))
			if err != nil {
				return
			}
			go func() { <-st.Done(); c.Close() }()
			go func() { _, _ = io.Copy(c, st); _ = c.(*net.UnixConn).CloseWrite() }()
			_, _ = io.Copy(st, c)
			_ = st.CloseWrite()
			<-st.Done()
		})
		return
	case "sftp":
		_ = rootsftp.Serve("/", nil, os.Stdin, os.Stdout)
		return
	}
	os.Exit(m.Run())
}

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { return errors.Join(os.Stdin.Close(), os.Stdout.Close()) }

func TestStreams(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "s")
	var stops []func()
	e := newEngine()
	boot := func() {
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
		if err != nil {
			t.Error(err)
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := termd.ServeListener(ctx, ln, termd.Options{PeerUID: os.Getuid(), SFTP: []string{"/usr/bin/env", "IWATO_TEST_AS=sftp", os.Args[0]}, EnvFile: filepath.Join(dir, "env.sh"), Environ: []string{"PATH=" + os.Getenv("PATH")}}); err != nil {
				t.Error(err)
			}
		}()
		stops = append(stops, func() { cancel(); <-done })
	}
	r := New(Options{Run: e, Prefix: "iwato-test", Owner: "me", Image: "image", Docker: true, Command: func(args ...string) *exec.Cmd {
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "IWATO_TEST_AS=bridge", "IWATO_TEST_SOCKET="+socket)
		return c
	}})
	if os.Getuid() == 0 {
		t.Skip("the daemon serves no root")
	}
	if err := r.CreateBox(t.Context(), Box{Name: "a", Image: "image", UID: 10001, Home: "/home/dev"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Terminals(t.Context(), "a"); !errors.Is(err, ErrStopped) {
		t.Error(err)
	}
	if _, err := r.Files(t.Context(), "a"); !errors.Is(err, ErrStopped) {
		t.Error(err)
	}
	_, c := e.find(r.boxName("a"))
	start := func() {
		t.Helper()
		c.stop = make(chan struct{})
		close(c.stop)
		c.running = true
		boot()
		if _, err := r.Terminals(t.Context(), "a"); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		start()
		streams(t, r, "a")
		held, err := r.Attach(t.Context(), "a", termd.Open{Name: "left", Cmd: []string{"/bin/sh"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.StopBox(t.Context(), "a"); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, held); err == nil {
			t.Error("the sandbox's stop looks like the terminal's end")
		}
		if _, err := r.Terminals(t.Context(), "a"); !errors.Is(err, ErrStopped) {
			t.Error(err)
		}
		stops[len(stops)-1]()
	}
}

// TestCheck: a bridge that hangs is given up, one that answers is kept.
func TestCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, answers := range []bool{true, false} {
			a, b := net.Pipe()
			go func() {
				_ = mux.Serve(b, func(st *mux.Stream) {
					if answers {
						_ = termd.WriteJSON(st, termd.KindListed, termd.List{})
					}
					<-st.Done()
				})
			}()
			s := mux.Client(a)
			go check(s, time.Minute, time.Second)
			time.Sleep(time.Hour)
			select {
			case <-s.Done():
				if answers {
					t.Error("closed one that answers")
				}
			default:
				if !answers {
					t.Error("kept one that hangs")
				}
			}
			s.Close()
			time.Sleep(time.Hour)
		}
	})
}

// streams uses all that the running sandbox name serves.
func streams(t *testing.T, r *Runtime, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func(in string, o termd.Run) (string, int) {
		t.Helper()
		p, err := r.RunIn(ctx, name, o)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		_, _ = p.Write([]byte(in))
		_ = p.CloseWrite()
		out, err := io.ReadAll(p)
		if err != nil {
			t.Errorf("%v: %q %v", o.Cmd, out, err)
		}
		status, err := p.Wait()
		if err != nil {
			t.Error(err)
		}
		return string(out), status
	}
	sh := func(script string) termd.Run { return termd.Run{Cmd: []string{"/bin/sh", "-c", script}} }

	// A terminal goes on without its attachment, and ends when killed.
	held, err := r.Attach(ctx, name, termd.Open{Name: "t", Cols: 80, Rows: 24, Cmd: []string{"/bin/sh", "-c", "read x; echo got $x; read x"}})
	if err != nil {
		t.Fatal(err)
	}
	held.Close()
	if held, err = r.Attach(ctx, name, termd.Open{Name: "t"}); err != nil {
		t.Fatal(err)
	}
	_, _ = held.Write([]byte("it\n"))
	var out []byte
	for buf := make([]byte, 1024); !bytes.Contains(out, []byte("got it")); {
		n, err := held.Read(buf)
		if out = append(out, buf[:n]...); err != nil {
			t.Fatalf("%q %v", out, err)
		}
	}
	if l, err := r.Terminals(ctx, name); err != nil || len(l.Terminals) != 1 || l.Terminals[0].Name != "t" {
		t.Error(l, err)
	}
	if err := errors.Join(r.KillTerminal(ctx, name, "t"), r.KillTerminal(ctx, name, "t")); err != nil {
		t.Error(err)
	}
	if _, err := io.Copy(io.Discard, held); err != nil {
		t.Error("its end:", err)
	}
	if _, err := r.Attach(ctx, name, termd.Open{Name: "t"}); !hasCode(err, termd.ErrAbsent) {
		t.Error(err)
	}

	// Programs, with the variables Iwato sets.
	if err := r.SetEnv(ctx, name, map[string]string{"IWATO_TEST_VAR": "set"}); err != nil {
		t.Error(err)
	}
	if out, status := run("in ", sh(`cat; echo "$IWATO_TEST_VAR"; exit 3`)); out != "in set\n" || status != 3 {
		t.Errorf("%q %d", out, status)
	}
	if out, _ := run("", sh("yes | head -c 3000000")); len(out) != 3000000 {
		t.Error(len(out))
	}
	if p, err := r.RunIn(ctx, name, termd.Run{Cmd: []string{"/nothing"}}); err != nil {
		t.Error(err)
	} else if _, err := p.Wait(); !hasCode(err, termd.ErrStart) {
		t.Error(err)
	}
	short, end := context.WithCancel(ctx)
	p, err := r.RunIn(short, name, sh("sleep 60"))
	if err != nil {
		t.Fatal(err)
	}
	end()
	if _, err := p.Wait(); err == nil {
		t.Error("runs on without its caller")
	}

	// Files, over several channels.
	files, err := r.Files(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	var transport dav.Transport = files
	for i := range 2 {
		c, err := dav.NewClient(transport)
		if err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("/tmp/iwato-native-test-%d-%d", os.Getpid(), i)
		data := bytes.Repeat([]byte("0123456789"), 100_000)
		f, err := c.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.ReadFrom(bytes.NewReader(data)); err != nil {
			t.Error(err)
		}
		_, _ = f.Seek(0, io.SeekStart)
		if got, err := io.ReadAll(f); err != nil || !bytes.Equal(got, data) {
			t.Error(len(got), err)
		}
		f.Close()
		if err := c.Remove(path); err != nil {
			t.Error(err)
		}
	}
	files.Close()
	if _, err := dav.NewClient(files); err == nil {
		t.Error("a channel after the end")
	}

	// Ports.
	if _, err := r.DialPort(ctx, name, 1); !errors.Is(err, ErrPortClosed) {
		t.Error(err)
	}
	web, err := r.RunIn(ctx, name, sh(`command -v python3 >/dev/null && exec python3 -m http.server --bind 127.0.0.1 48123 --directory /usr; while :; do printf 'HTTP/1.0 200 OK\r\n\r\n' | nc -l -s 127.0.0.1 -p 48123; done`))
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	client := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return r.DialPort(ctx, name, 48123) }, DisableKeepAlives: true}}
	for {
		resp, err := client.Get("http://sandbox/")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Error(resp.Status)
			}
			break
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
