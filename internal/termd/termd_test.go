//go:build linux

package termd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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

// TestDaemon runs the real binary: a terminal outlives its attachment,
// comes back with its recent output, is listed, killed, and one daemon
// serves a key.
func TestDaemon(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "iwato-entrypoint")
	if out, err := exec.Command("go", "build", "-o", bin, "iwato/cmd/iwato-entrypoint").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	key := fmt.Sprintf("test-%d", os.Getpid())
	serve := exec.Command(bin, "serve", "-key", key)
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { serve.Process.Kill(); serve.Wait(); os.Remove(filepath.Join(Dir(), key+".lock")) })
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if c, err := Dial(key); err == nil {
			c.Close()
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the daemon does not listen:", err)
		}
	}
	// Another one leaves at once (attach -spawn starts such).
	if out, err := exec.Command(bin, "serve", "-key", key, "-detached").CombinedOutput(); err != nil {
		t.Fatalf("a second daemon: %v %s", err, out)
	}

	a := attach(t, bin, key, "main", "-cols", "80", "-rows", "24", "main", "--", "/bin/sh")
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
	b := attach(t, bin, key, "main", "main")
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
	if k, p := request(t, bin, "list", "-key", key); k != KindListed || json.Unmarshal(p, &l) != nil || len(l.Terminals) != 1 || l.Terminals[0].Name != "main" || l.Version != Version {
		t.Fatalf("list: %c %s", k, p)
	}
	if k, p := request(t, bin, "attach", "-key", key, "2"); k != KindError || !strings.Contains(string(p), ErrAbsent) {
		t.Fatalf("attaching a terminal that does not run: %c %s", k, p)
	}
	// Kill hangs up the shell, which tells its attachment.
	if k, p := request(t, bin, "kill", "-key", key, "main"); k != KindKilled {
		t.Fatalf("kill: %c %s", k, p)
	}
	if _, err := b.waitExit(); err != nil {
		t.Fatal("the attachment after a kill:", err)
	}
	if _, p := request(t, bin, "list", "-key", key); !strings.Contains(string(p), `"terminals":[]`) {
		t.Fatalf("list after the kill: %s", p)
	}

	// An exit ends only that terminal, also when what it left in the
	// background keeps the PTY open.
	c := attach(t, bin, key, "main", "main", "--", "/bin/sh")
	c.send(KindInput, []byte("sleep 20 & exit 3\n"))
	if st, err := c.waitExit(); err != nil || st != 3 {
		t.Fatal("exit status:", st, err)
	}

	// A program that reported leaving the foreground, ended or stopped, is
	// told after all its output; a job that did not report, or one taking
	// the foreground, is not.
	g := attach(t, bin, key, "3", "-cols", "80", "-rows", "24", "3", "--", "/bin/sh")
	g.send(KindInput, []byte("sh -c 'echo PLAIN-$((2+3)); sleep 0.2'; echo DONE-$((2+4))\n"))
	g.waitFor(t, "DONE-6")
	const report = `printf "\\033]7501;state=%s\\007"`
	g.send(KindInput, []byte("sh -c '"+report+" working; echo IN-$((3+3)); sleep 0.3; seq 8000; "+report+" idle'; echo AFTER-$((3+4))\n"))
	g.waitUntil(t, "the job's end", func(string) bool { return len(g.gone) == 1 })
	if seen := g.seen.String(); g.gone[0] < strings.LastIndex(seen, "state=idle") || !strings.Contains(seen, "IN-6") {
		t.Fatalf("gone at %d in %q", g.gone[0], seen)
	}
	g.send(KindInput, []byte("sh -c '"+report+" working; echo Z-$((5+5)); sleep 20'\n"))
	g.waitFor(t, "Z-10")
	g.send(KindInput, []byte("\x1a"))
	g.waitUntil(t, "the job's stop", func(string) bool { return len(g.gone) == 2 })
	// A topic alone counts as a report.
	g.send(KindInput, []byte("sh -c 'printf \"\\033]6464;topic;eA==\\033\\\\\"; echo T-$((6+6)); sleep 0.3'\n"))
	g.waitUntil(t, "the end of a job with a topic", func(string) bool { return len(g.gone) == 3 })
	g.close()
	if h := attach(t, bin, key, "3", "3").hello; !Has(h.Version, h.Capabilities, CapStatus) || h.Replay == 0 || h.Gone <= h.Offset || h.Gone > h.Offset+h.Replay {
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
	n := attach(t, bin, key, "5", "5", "--", "/bin/sh", "-i")
	n.send(KindInput, []byte(script+" "+agent+"\n"))
	n.waitUntil(t, "the script's name", func(string) bool { return n.program == "agent" })
	if h := attach(t, bin, key, "5", "5").hello; h.Program != "agent" {
		t.Fatalf("hello's program: %+v", h)
	}
	n.send(KindInput, []byte("\x03"))
	n.waitUntil(t, "the shell's name", func(string) bool { return n.program == "sh" })
	n.close()

	// The running program's topic is replayed after more output than is kept.
	const topic = "\x1b]6464;topic;eA==\x1b\\"
	p := attach(t, bin, key, "4", "4", "--", "/bin/sh")
	p.send(KindInput, []byte("sh -c 'printf \"\\033]6464;topic;eA==\\033\\\\\"; sleep 0.5; seq 300000; sleep 20'\n"))
	p.waitFor(t, topic)
	p.close()
	for i := 0; p.hello.Offset == 0 && i < 50; i++ {
		time.Sleep(100 * time.Millisecond)
		p = attach(t, bin, key, "4", "4")
		p.close()
	}
	p = attach(t, bin, key, "4", "4")
	p.waitUntil(t, "the replay", func(seen string) bool { return len(seen) > len(topic) })
	if !strings.HasPrefix(p.seen.String(), topic) || p.hello.Replay != RingSize+uint64(len(topic)) {
		t.Fatalf("replay of %d starts with %.40q", p.hello.Replay, p.seen.String())
	}
	p.close()

	// SIGTERM ends the daemon and its terminals.
	d := attach(t, bin, key, "2", "2", "--", "/bin/sh")
	d.send(KindInput, []byte("echo $$\n"))
	_ = serve.Process.Signal(syscall.SIGTERM)
	if _, err := d.waitExit(); err != nil {
		t.Fatal("the attachment when the daemon stopped:", err)
	}
	if err := serve.Wait(); err != nil {
		t.Fatal("the daemon's exit:", err)
	}
	if _, err := os.Stat(SocketPath(key)); !os.IsNotExist(err) {
		t.Fatal("the socket is left:", err)
	}
}

type attached struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	r       *bufio.Reader
	hello   Hello
	seen    bytes.Buffer
	gone    []int // the output's length at each 'g'
	program string
}

func attach(t *testing.T, bin, key, name string, args ...string) *attached {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"attach", "-key", key}, args...)...)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	a := &attached{cmd: cmd, in: in, r: bufio.NewReader(out)}
	t.Cleanup(a.close)
	k, p, err := ReadMessage(a.r)
	if err != nil || k != KindHello || json.Unmarshal(p, &a.hello) != nil {
		t.Fatalf("attach %s: %c %s %v", name, k, p, err)
	}
	return a
}

func (a *attached) send(kind byte, p []byte) { _ = WriteMessage(a.in, kind, p) }

func (a *attached) close() { a.in.Close(); a.cmd.Process.Kill(); a.cmd.Wait() }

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
	timer := time.AfterFunc(10*time.Second, func() { a.cmd.Process.Kill() })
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
	timer := time.AfterFunc(15*time.Second, func() { a.cmd.Process.Kill() })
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

func request(t *testing.T, bin string, args ...string) (byte, []byte) {
	t.Helper()
	out, err := exec.Command(bin, args...).Output()
	k, p, rerr := ReadMessage(bytes.NewReader(out))
	if rerr != nil {
		t.Fatalf("%v: %v %v %q", args, err, rerr, out)
	}
	return k, p
}
