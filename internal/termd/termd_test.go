//go:build linux

package termd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRingKeepsTheLastBytes(t *testing.T) {
	r := NewRing(8)
	r.Write([]byte("abc"))
	if b, off := r.Bytes(); string(b) != "abc" || off != 0 {
		t.Fatalf("%q %d", b, off)
	}
	r.Write([]byte("defgh"))
	r.Write([]byte("ij"))
	if b, off := r.Bytes(); string(b) != "cdefghij" || off != 2 {
		t.Fatalf("wrapped: %q %d", b, off)
	}
	r.Write([]byte("0123456789xy"))
	if b, off := r.Bytes(); string(b) != "456789xy" || off != 14 || r.total != 22 {
		t.Fatalf("larger than the ring: %q %d %d", b, off, r.total)
	}
}

// TestDaemon: a terminal outlives its attachment, comes back with its recent
// output, is listed, killed, and ends with the daemon.
func TestDaemon(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	served := make(chan error, 1)
	go func() {
		served <- ServeListener(ctx, ln, Options{PeerUID: os.Getuid(), SFTP: []string{"/bin/false"}, EnvFile: filepath.Join(dir, "env.sh"), Environ: os.Environ()})
	}()

	a := attach(t, sock, Open{Name: "main", Cols: 80, Rows: 24, Cmd: []string{"/bin/sh"}})
	if !a.hello.Created || a.hello.Cols != 80 {
		t.Fatalf("hello: %+v", a.hello)
	}
	a.send(KindInput, []byte("echo MARK-$((40+2))\n"))
	a.waitFor(t, "MARK-42")
	a.send(KindInput, []byte("cd / && echo CD-$((1+1))\n"))
	a.waitFor(t, "CD-2")
	a.send(KindCwd, nil)
	if dir := a.waitCwd(t); dir != "/" {
		t.Fatalf("cwd: %q", dir)
	}
	// The foreground job's, not the shell's.
	a.send(KindInput, []byte("sh -c 'cd /usr && echo IN-$((2+2)) && sleep 3'\n"))
	a.waitFor(t, "IN-4")
	a.send(KindCwd, nil)
	if dir := a.waitCwd(t); dir != "/usr" {
		t.Fatalf("cwd of the foreground job: %q", dir)
	}
	a.close()

	// The shell is still there, with what it wrote.
	b := attach(t, sock, Open{Name: "main"})
	if b.hello.Created || b.hello.Cols != 80 || b.hello.Rows != 24 {
		t.Fatalf("hello of a reattach: %+v", b.hello)
	}
	b.waitFor(t, "MARK-42")
	// A resize during the reattach's repaint stays.
	b.send(KindResize, ResizePayload(80, 30))
	time.Sleep(2 * repaintDelay)
	b.send(KindInput, []byte("echo SIZE-$(stty size | tr ' ' x)-END\n"))
	b.waitFor(t, "SIZE-30x80-END")
	var l List
	if k, p := request(t, sock, KindList, nil); k != KindListed || json.Unmarshal(p, &l) != nil || len(l.Terminals) != 1 || l.Terminals[0].Name != "main" || l.Version != Version {
		t.Fatalf("list: %c %s", k, p)
	}
	if k, p := request(t, sock, KindOpen, Open{Name: "2"}); k != KindError || !strings.Contains(string(p), ErrAbsent) {
		t.Fatalf("attaching a terminal that does not run: %c %s", k, p)
	}
	// Kill hangs up the shell, which tells its attachment.
	if k, p := request(t, sock, KindKill, Kill{Name: "main"}); k != KindKilled {
		t.Fatalf("kill: %c %s", k, p)
	}
	if _, err := b.waitExit(); err != nil {
		t.Fatal("the attachment after a kill:", err)
	}
	if _, p := request(t, sock, KindList, nil); !strings.Contains(string(p), `"terminals":[]`) {
		t.Fatalf("list after the kill: %s", p)
	}

	// An exit ends only that terminal, also when what it left in the
	// background keeps the PTY open.
	c := attach(t, sock, Open{Name: "main", Cmd: []string{"/bin/sh"}})
	c.send(KindInput, []byte("sleep 20 & exit 3\n"))
	if st, err := c.waitExit(); err != nil || st != 3 {
		t.Fatal("exit status:", st, err)
	}

	// A program that reported leaving the foreground, ended or stopped, is
	// told after all its output; a job that did not report, or one taking
	// the foreground, is not.
	g := attach(t, sock, Open{Name: "3", Cols: 80, Rows: 24, Cmd: []string{"/bin/sh"}})
	g.send(KindInput, []byte("sh -c 'echo PLAIN-$((2+3)); sleep 0.2'; echo DONE-$((2+4))\n"))
	g.waitFor(t, "DONE-6")
	const report = `printf "\\033]7501;state=%s\\007"`
	g.send(KindInput, []byte("sh -c '"+report+" working; echo IN-$((3+3)); sleep 0.3; seq 8000; "+report+" idle'; echo AFTER-$((3+4))\n"))
	g.waitUntil(t, "the job's end", func(string) bool { return len(g.gone) == 1 })
	if seen := g.seen.String(); g.gone[0] < strings.LastIndex(seen, "state=idle") || !strings.Contains(seen, "IN-6") {
		t.Fatalf("gone at %d in %q", g.gone[0], seen)
	}
	// exec: a stop that arrives while sh is in vfork does not stop it.
	g.send(KindInput, []byte("sh -c '"+report+" working; echo Z-$((5+5)); exec sleep 20'\n"))
	g.waitFor(t, "Z-10")
	g.send(KindInput, []byte("\x1a"))
	g.waitUntil(t, "the job's stop", func(string) bool { return len(g.gone) == 2 })
	// A topic alone counts as a report.
	g.send(KindInput, []byte("sh -c 'printf \"\\033]6464;topic;eA==\\033\\\\\"; echo T-$((6+6)); sleep 0.3'\n"))
	g.waitUntil(t, "the end of a job with a topic", func(string) bool { return len(g.gone) == 3 })
	g.close()
	if h := attach(t, sock, Open{Name: "3"}).hello; !slices.Contains(h.Capabilities, CapStatus) || h.Replay == 0 || h.Gone <= h.Offset || h.Gone > h.Offset+h.Replay {
		t.Fatalf("hello of a reattach: %+v", h)
	}

	// The foreground's program is told by name, an interpreter's by its script's.
	script := filepath.Join(t.TempDir(), "python3")
	if err := os.Symlink("/bin/sh", script); err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(filepath.Dir(script), "agent.js")
	if err := os.WriteFile(agent, []byte("echo UP; sleep 20\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := attach(t, sock, Open{Name: "5", Cmd: []string{"/bin/sh", "-i"}})
	n.send(KindInput, []byte(script+" "+agent+"\n"))
	n.waitUntil(t, "the script's name", func(string) bool { return n.program == "agent" })
	if h := attach(t, sock, Open{Name: "5"}).hello; h.Program != "agent" {
		t.Fatalf("hello's program: %+v", h)
	}
	n.send(KindInput, []byte("\x03"))
	n.waitUntil(t, "the shell's name", func(string) bool { return n.program == "sh" })
	n.close()

	// The running program's topic is replayed after more output than is kept.
	const topic = "\x1b]6464;topic;eA==\x1b\\"
	p := attach(t, sock, Open{Name: "4", Cmd: []string{"/bin/sh"}})
	p.send(KindInput, []byte("sh -c 'printf \"\\033]6464;topic;eA==\\033\\\\\"; sleep 0.5; seq 300000; sleep 20'\n"))
	p.waitFor(t, topic)
	p.close()
	for i := 0; p.hello.Offset == 0 && i < 50; i++ {
		time.Sleep(100 * time.Millisecond)
		p = attach(t, sock, Open{Name: "4"})
		p.close()
	}
	p = attach(t, sock, Open{Name: "4"})
	p.waitUntil(t, "the replay", func(seen string) bool { return len(seen) > len(topic) })
	if !strings.HasPrefix(p.seen.String(), topic) || p.hello.Replay != RingSize+uint64(len(topic)) {
		t.Fatalf("replay of %d starts with %.40q", p.hello.Replay, p.seen.String())
	}
	p.close()

	d := attach(t, sock, Open{Name: "2", Cmd: []string{"/bin/sh"}})
	stop()
	if _, err := d.waitExit(); err != nil {
		t.Fatal("the attachment when the daemon stopped:", err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

type attached struct {
	c       *net.UnixConn
	r       *bufio.Reader
	hello   Hello
	seen    bytes.Buffer
	gone    []int // the output's length at each 'g'
	program string
}

func dialTest(t *testing.T, sock string) *net.UnixConn {
	t.Helper()
	c, err := DialSocket(sock, os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func attach(t *testing.T, sock string, o Open) *attached {
	t.Helper()
	c := dialTest(t, sock)
	_ = WriteJSON(c, KindOpen, o)
	a := &attached{c: c, r: bufio.NewReader(c)}
	k, p, err := ReadMessage(a.r)
	if err != nil || k != KindHello || json.Unmarshal(p, &a.hello) != nil {
		t.Fatalf("attach %s: %c %s %v", o.Name, k, p, err)
	}
	return a
}

func (a *attached) send(kind byte, p []byte) { _ = WriteMessage(a.c, kind, p) }

func (a *attached) close() { a.c.Close() }

func (a *attached) waitFor(t *testing.T, want string) {
	t.Helper()
	a.waitUntil(t, fmt.Sprintf("%q", want), func(seen string) bool { return strings.Contains(seen, want) })
}

func (a *attached) waitUntil(t *testing.T, what string, ok func(seen string) bool) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		for !ok(a.seen.String()) {
			k, p, err := ReadMessage(a.r)
			if err != nil {
				done <- err
				return
			}
			switch k {
			case KindOutput:
				a.seen.Write(p)
			case KindProgram:
				a.program = string(p)
			case KindGone:
				a.gone = append(a.gone, a.seen.Len())
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("waiting for %s: %v (%q)", what, err, a.seen.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no %s in %q", what, a.seen.String())
	}
}

// waitCwd reads until the cwd message.
func (a *attached) waitCwd(t *testing.T) string {
	t.Helper()
	timer := time.AfterFunc(10*time.Second, func() { a.c.Close() })
	defer timer.Stop()
	for {
		k, p, err := ReadMessage(a.r)
		if err != nil {
			t.Fatal("waiting for the cwd:", err)
		}
		if k == KindCwd {
			return string(p)
		}
	}
}

// waitExit reads until the exit message.
func (a *attached) waitExit() (int, error) {
	done := make(chan struct{})
	timer := time.AfterFunc(15*time.Second, func() { a.c.Close() })
	defer timer.Stop()
	defer close(done)
	for {
		k, p, err := ReadMessage(a.r)
		if err != nil {
			return 0, err
		}
		if k == KindExit {
			var e Exit
			err := json.Unmarshal(p, &e)
			return e.Status, err
		}
	}
}

func request(t *testing.T, sock string, kind byte, v any) (byte, []byte) {
	t.Helper()
	c := dialTest(t, sock)
	_ = WriteJSON(c, kind, v)
	k, p, err := ReadMessage(c)
	if err != nil {
		t.Fatalf("%c: %v", kind, err)
	}
	return k, p
}
