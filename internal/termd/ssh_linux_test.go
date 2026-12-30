package termd

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sshConnect is ssh's ProxyCommand: the daemon's socket on stdin and stdout.
func sshConnect(sock string) int {
	c, err := DialSocket(sock, os.Getuid())
	if err != nil || OpenStream(c, KindSSH, nil) != nil {
		return 1
	}
	go func() {
		_, _ = io.Copy(c, os.Stdin)
		_ = c.CloseWrite()
	}()
	_, _ = io.Copy(os.Stdout, c)
	return 0
}

// The programs agents use, against the daemon.
func TestSSH(t *testing.T) {
	for _, p := range []string{"ssh", "scp", "rsync"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip(err)
		}
	}
	dir, home := t.TempDir(), t.TempDir()
	sock := filepath.Join(dir, "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ServeListener(ctx, ln, Options{PeerUID: os.Getuid(), SFTP: []string{os.Args[0], "serve-sftp", "/"}, EnvFile: filepath.Join(dir, "env.sh"),
			Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "SHELL=/bin/sh"}})
	}()
	defer func() { cancel(); <-done }()

	config := filepath.Join(dir, "config")
	if err := os.WriteFile(config, []byte("Host worker\n  ProxyCommand "+os.Args[0]+" ssh-connect "+sock+
		"\n  User dev\n  BatchMode yes\n  StrictHostKeyChecking no\n  UserKnownHostsFile /dev/null\n  LogLevel ERROR\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(in io.Reader, name string, args ...string) (stdout, stderr string, status int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var o, e bytes.Buffer
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = in, &o, &e
		cmd.WaitDelay = time.Second
		_ = cmd.Run()
		return o.String(), e.String(), cmd.ProcessState.ExitCode()
	}
	sh := func(in, command string, more ...string) (string, string, int) {
		t.Helper()
		return run(strings.NewReader(in), "ssh", append(append([]string{"-F", config}, more...), "worker", command)...)
	}

	if o, e, status := sh("in", `cat; pwd; echo err >&2; exit 7`); o != "in"+home+"\n" || e != "err\n" || status != 7 {
		t.Errorf("exec: %q %q %d", o, e, status)
	}
	if o, _, status := sh("", `stty size; test -t 0 && echo $TERM; exit 3`, "-tt"); !strings.Contains(o, "\r\n") || status != 3 {
		t.Errorf("with a terminal: %q %d", o, status)
	}
	if o, _, _ := run(strings.NewReader("echo $((40+2))\nexit\n"), "ssh", "-F", config, "worker"); !strings.Contains(o, "42") {
		t.Errorf("shell: %q", o)
	}

	// Copies are whole, whatever the size, and start at the home.
	data := make([]byte, 20<<20)
	_, _ = rand.Read(data)
	src := filepath.Join(dir, "tree", "a")
	if err := os.MkdirAll(filepath.Join(home, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	same := func(what, file string) {
		t.Helper()
		if b, err := os.ReadFile(file); err != nil || !bytes.Equal(b, data) {
			t.Errorf("%s: %d bytes, %v", what, len(b), err)
		}
	}
	copied := func(what, file, name string, args ...string) {
		t.Helper()
		if _, e, status := run(nil, name, args...); status != 0 {
			t.Errorf("%s: %s (%d)", what, e, status)
		}
		same(what, file)
	}
	copied("scp there", filepath.Join(home, "sub", "a"), "scp", "-F", config, src, "worker:sub/")
	copied("scp back", filepath.Join(dir, "back"), "scp", "-F", config, "worker:sub/a", filepath.Join(dir, "back"))
	copied("rsync there", filepath.Join(home, "tree", "a"), "rsync", "-a", "-e", "ssh -F "+config, filepath.Dir(src), "worker:")
	copied("rsync back", filepath.Join(dir, "again", "a"), "rsync", "-a", "-e", "ssh -F "+config, "worker:tree/", filepath.Join(dir, "again"))
	if o, _, _ := sh("", "cat sub/a"); o != string(data) {
		t.Errorf("a program's output: %d bytes", len(o))
	}

	// A program outlives a connection that breaks, unless it had a terminal.
	alive := func(tty string) bool {
		pid := filepath.Join(home, "pid"+tty)
		ctx, cancel := context.WithCancel(ctx)
		cmd := exec.CommandContext(ctx, "ssh", "-F", config, tty, "worker", "echo $$ >"+pid+"; exec sleep 30")
		in, _ := cmd.StdinPipe()
		defer in.Close()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		var id string
		for i := 0; i < 100 && id == ""; i++ {
			time.Sleep(50 * time.Millisecond)
			b, _ := os.ReadFile(pid)
			id = strings.TrimSpace(string(b))
		}
		cancel()
		_ = cmd.Wait()
		time.Sleep(time.Second)
		b, err := os.ReadFile("/proc/" + id + "/stat")
		return err == nil && !strings.Contains(string(b), ") Z ")
	}
	if !alive("-T") {
		t.Error("a program without a terminal ended with its connection")
	}
	if alive("-tt") {
		t.Error("a program with a terminal goes on after its connection")
	}
}
