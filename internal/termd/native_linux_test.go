package termd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/pkg/sftp"

	"iwato/internal/rootsftp"
)

// The test binary is also the SFTP command.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "serve-sftp" {
		if rootsftp.Serve(os.Args[2], os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) == 3 && os.Args[1] == "ssh-connect" {
		os.Exit(sshConnect(os.Args[2]))
	}
	os.Exit(m.Run())
}

func TestServeListener(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	sock, envFile := filepath.Join(dir, "s"), filepath.Join(dir, "env.sh")
	start := func(peer int, reserved ...uint16) (stop func()) {
		ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- ServeListener(ctx, ln, Options{PeerUID: peer, SFTP: []string{os.Args[0], "serve-sftp", home}, EnvFile: envFile,
				Environ: []string{"PATH=" + os.Getenv("PATH"), "BASE=1"}, ReservedPorts: reserved})
		}()
		return func() {
			t.Helper()
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(10 * time.Second):
				t.Error("the daemon does not stop")
			}
		}
	}
	dial := func() *net.UnixConn {
		t.Helper()
		c, err := DialSocket(sock, os.Getuid())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		return c
	}
	code := func(err error) string {
		var e *Error
		if errors.As(err, &e) {
			return e.Code
		}
		return ""
	}

	// Any other user, the workload included, is cut off; so is a socket that
	// is not the owner's.
	stop := start(os.Getuid() + 1)
	c := dial()
	_ = WriteMessage(c, KindList, nil)
	if _, _, err := ReadMessage(c); err == nil {
		t.Error("served another user")
	}
	if c, err := DialSocket(sock, os.Getuid()+1); err == nil {
		c.Close()
		t.Error("reached another user's socket")
	}
	stop()

	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { // answers once the client has finished sending
				defer c.Close()
				b, _ := io.ReadAll(c)
				_, _ = c.Write([]byte("got " + string(b)))
			}()
		}
	}()
	port := uint16(echo.Addr().(*net.TCPAddr).Port)
	const reserved = 80
	stop = start(os.Getuid(), reserved)

	c = dial()
	if err := OpenStream(c, KindDial, Forward{Port: port}); err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte("ping"))
	_ = c.CloseWrite()
	if b, err := io.ReadAll(c); err != nil || string(b) != "got ping" {
		t.Errorf("forward: %q %v", b, err)
	}
	for _, p := range []uint16{0, reserved, 1} {
		if err := OpenStream(dial(), KindDial, Forward{Port: p}); code(err) != ErrRefused {
			t.Errorf("port %d: %v", p, err)
		}
	}

	run := func(o Run, in string) (out string, status int) {
		t.Helper()
		c := dial()
		_ = WriteJSON(c, KindRun, o)
		_, _ = c.Write([]byte(in))
		_ = c.CloseWrite()
		for {
			kind, p, err := ReadMessage(c)
			if err != nil {
				t.Fatalf("%v: %v after %q", o.Cmd, err, out)
			}
			switch kind {
			case KindOutput:
				out += string(p)
			case KindExit:
				var e Exit
				_ = json.Unmarshal(p, &e)
				return out, e.Status
			case KindError:
				return string(p), -1
			}
		}
	}
	if out, status := run(Run{Cmd: []string{"/bin/sh", "-c", `cat; echo "$BASE$X" >&2; exit 3`}, Env: []string{"X=2"}}, "in "); out != "in 12\n" || status != 3 {
		t.Errorf("run: %q %d", out, status)
	}
	if _, status := run(Run{Cmd: []string{"/bin/sh", "-c", "kill -9 $$"}}, ""); status != 137 {
		t.Error("killed:", status)
	}
	if out, status := run(Run{Cmd: []string{"/bin/sh", "-c", "sleep 60 & echo $!"}}, ""); status != 0 {
		t.Error("something left running:", out, status)
	} else if pid, _ := strconv.Atoi(strings.TrimSpace(out)); pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	if out, status := run(Run{Cmd: []string{"/nothing"}}, ""); status != -1 || !strings.Contains(out, ErrStart) {
		t.Error("nothing to run:", out, status)
	}
	// All of the output arrives, however late it is read.
	c = dial()
	_ = WriteJSON(c, KindRun, Run{Cmd: []string{"/bin/sh", "-c", "yes | head -c 1000000"}})
	time.Sleep(runGrace + 500*time.Millisecond)
	for got := 0; ; {
		kind, p, err := ReadMessage(c)
		if err != nil {
			t.Fatal(err)
		}
		if kind == KindExit {
			if got != 1000000 {
				t.Error("cut to", got)
			}
			break
		}
		got += len(p)
	}
	// What a program left running does not keep it from ending by writing on.
	for _, left := range []string{"while :; do echo x; sleep 0.1; done", "yes"} {
		c = dial()
		_ = c.SetReadDeadline(time.Now().Add(4 * runGrace))
		_ = WriteJSON(c, KindRun, Run{Cmd: []string{"/bin/sh", "-c", left + " & exit 3"}})
		for {
			kind, _, err := ReadMessage(c)
			if err != nil {
				t.Fatal(left, err)
			}
			if kind == KindExit {
				break
			}
		}
		c.Close()
	}
	// A program ends with its client.
	c = dial()
	pidFile := filepath.Join(dir, "pid")
	_ = WriteJSON(c, KindRun, Run{Cmd: []string{"/bin/sh", "-c", `echo $$ >"$1.new"; mv "$1.new" "$1"; exec sleep 60`, "sh", pidFile}})
	var pid int
	for deadline := time.Now().Add(10 * time.Second); pid == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	c.Close()
	for deadline := time.Now().Add(goneCheck + 5*time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a program outlives its client")
		}
	}

	c = dial()
	if err := OpenStream(c, KindSFTP, nil); err != nil {
		t.Fatal(err)
	}
	files, err := sftp.NewClientPipe(c, c)
	if err != nil {
		t.Fatal(err)
	}
	f, err := files.Create("/a")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("x"))
	f.Close()
	if b, err := os.ReadFile(filepath.Join(home, "a")); string(b) != "x" {
		t.Errorf("sftp: %q %v", b, err)
	}

	// The variables reach new terminals and the file; a bad set changes nothing.
	if err := OpenStream(dial(), KindEnv, Env{Vars: map[string]string{"TOKEN": "h1", "BASE": "2"}}); err != nil {
		t.Fatal(err)
	}
	if err := OpenStream(dial(), KindEnv, Env{Vars: map[string]string{"A;id": "x"}}); code(err) != ErrInvalid {
		t.Errorf("a bad name: %v", err)
	}
	if err := OpenStream(dial(), KindEnv, Env{Vars: map[string]string{"A": strings.Repeat("x", 128<<10)}}); code(err) != ErrInvalid {
		t.Errorf("a value no process can start with: %v", err)
	}
	if fi, err := os.Stat(envFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", fi, err)
	}
	c = dial()
	_ = WriteJSON(c, KindOpen, Open{Name: "main", Cmd: []string{"/bin/sh", "-c", `echo "$BASE-$TOKEN-$OWN-$TERM"; sleep 20`}, Env: []string{"OWN=o"}})
	r := bufio.NewReader(c)
	k, p, err := ReadMessage(r)
	var h Hello
	if err != nil || k != KindHello || json.Unmarshal(p, &h) != nil || !slices.Contains(h.Capabilities, CapForward) {
		t.Fatalf("hello: %c %s %v", k, p, err)
	}
	for out := ""; !strings.Contains(out, "1-h1-o-xterm-256color"); {
		k, p, err := ReadMessage(r)
		if err != nil {
			t.Fatalf("%v in %q", err, out)
		}
		if k == KindOutput {
			out += string(p)
		}
	}
	// Stopping ends the terminal and the SFTP process.
	stop()
	if _, err := files.Stat("/a"); err == nil {
		t.Error("SFTP outlived the daemon")
	}
}

// A client that only finished sending still waits for its answer.
func TestHungUp(t *testing.T) {
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	client, err := net.DialUnix("unix", nil, ln.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	server, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	_, _ = client.Write([]byte("unread"))
	_ = client.CloseWrite()
	if hungUp(server) {
		t.Error("a half-closed client counts as gone")
	}
	client.Close()
	if !hungUp(server) {
		t.Error("a closed client does not count as gone")
	}
}

// A shell started before a change follows it; the owner's own values stay.
func TestEnvScript(t *testing.T) {
	quote := `it's "$HOME" \ x`
	v1 := Env{Vars: map[string]string{"KEPT": "1", "GONE": "1", "MINE": "1", "MINE_GONE": "1", "UNSET": "1", "BEFORE": "1"}}
	v2 := Env{Vars: map[string]string{"KEPT": quote, "NEW": "2", "MINE": "2", "UNSET": "2", "BEFORE": "2"}}
	dir := t.TempDir()
	for name, e := range map[string]Env{"v1": v1, "v2": v2} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(EnvScript(e)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := `set -eu; . "$1/v1"; export MINE=own MINE_GONE=own; unset UNSET
exec "$2" -c 'set -eu; . "$1/v2"; . "$1/v2"
for v in KEPT GONE MINE MINE_GONE UNSET BEFORE NEW; do eval "printf \"%s=%s\\n\" $v \"\${$v-unset}\""; done; env | grep -c GONE' sh "$1"`
	want := "KEPT=" + quote + "\nGONE=unset\nMINE=own\nMINE_GONE=own\nUNSET=unset\nBEFORE=own\nNEW=2\n1\n"
	for _, sh := range []string{"sh", "bash", "zsh"} {
		path, err := exec.LookPath(sh)
		if err != nil {
			continue
		}
		cmd := exec.Command(path, "-c", script, "sh", dir, path)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "BEFORE=own", "__iwato_vars=$(touch " + dir + "/pwned) x;id"}
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
			t.Errorf("%s: %v\n%s", sh, err, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Error("the index was run")
	}
}
