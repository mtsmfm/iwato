//go:build linux

package sandboxinit

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"iwato/internal/mux"
	"iwato/internal/termd"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "fake-netd" {
		println(fakeNetd().Error())
		os.Exit(1)
	}
	if len(os.Args) == 3 && os.Args[1] == "limited" {
		runtime.LockOSThread()
		if err := errors.Join(noNewPrivs(), restrictWrites(append([]string{os.Args[2]}, devices()...))); err != nil {
			println(err.Error())
			os.Exit(1)
		}
		calls := "calls"
		if restrictCalls() != nil { // an outer sandbox (OpenShell's) refuses a filter
			calls = "no-calls"
		}
		_ = unix.Exec("/proc/self/exe", []string{"test", "limited-child", os.Args[2], calls}, os.Environ())
		os.Exit(1)
	}
	if len(os.Args) == 4 && os.Args[1] == "limited-child" {
		if os.Args[3] == "no-calls" {
			println("the system call filter is not tested here")
		}
		if err := probe(os.Args[2], os.Args[3] == "calls"); err != nil {
			println(err.Error())
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// probe runs with the workload's limits; dir is writable, its parent not.
func probe(dir string, calls bool) error {
	var errs []error
	allowed := func(what string, err error) {
		if err != nil {
			errs = append(errs, errors.New(what+": "+err.Error()))
		}
	}
	refused := func(what string, err error) {
		if err == nil {
			errs = append(errs, errors.New(what+" was allowed"))
		}
	}
	write := func(p string) error { return os.WriteFile(p, []byte("x"), 0o600) }
	_, err := os.ReadDir("/usr")
	allowed("listing a folder", err)
	allowed("a file", write(dir+"/a"))
	allowed("folders", errors.Join(os.Mkdir(dir+"/1", 0o700), os.Mkdir(dir+"/2", 0o700), write(dir+"/1/f")))
	allowed("moving between folders", os.Rename(dir+"/1/f", dir+"/2/f"))
	allowed("/dev/null", write("/dev/null"))
	allowed("a program", exec.Command("/bin/sh", "-c", "echo hi | cat >/dev/null").Run())
	refused("a file outside", write(dir+"/../b"))
	refused("moving out", os.Rename(dir+"/a", dir+"/../a"))
	refused("truncating outside", os.Truncate(dir+"/../kept", 0))
	refused("the core dump filter", write("/proc/self/coredump_filter"))
	if !calls {
		return errors.Join(errs...)
	}
	socket := func(family int) error {
		fd, err := unix.Socket(family, unix.SOCK_STREAM, 0)
		if err == nil {
			unix.Close(fd)
		}
		return err
	}
	allowed("a TCP socket", socket(unix.AF_INET))
	allowed("a Unix socket", socket(unix.AF_UNIX))
	for what, err := range map[string]error{"vsock": socket(unix.AF_VSOCK), "a packet socket": socket(unix.AF_PACKET), "a user namespace": unix.Unshare(unix.CLONE_NEWUSER)} {
		if !errors.Is(err, unix.EPERM) {
			errs = append(errs, errors.New(what+": "+errString(err)))
		}
	}
	if _, _, e := unix.Syscall(unix.SYS_IO_URING_SETUP, 1, 0, 0); e != unix.ENOSYS {
		errs = append(errs, errors.New("io_uring: "+e.Error()))
	}
	if _, _, e := unix.Syscall(unix.SYS_BPF, 0, 0, 0); e != unix.EPERM {
		errs = append(errs, errors.New("bpf: "+e.Error()))
	}
	return errors.Join(errs...)
}

func errString(err error) string {
	if err == nil {
		return "allowed"
	}
	return err.Error()
}

func TestLimits(t *testing.T) {
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION); e != 0 {
		t.Skip("no Landlock here:", e)
	}
	dir := filepath.Join(t.TempDir(), "w")
	if err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(dir+"/../kept", []byte("kept"), 0o600)); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(os.Args[0], "limited", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Logf("%s", out)
	if b, _ := os.ReadFile(dir + "/../kept"); string(b) != "kept" {
		t.Errorf("changed outside: %q", b)
	}
	if err := checkSelf(os.Getuid(), os.Getgid()+1, false); err == nil {
		t.Error("another group passes for the boundary")
	}
}

func TestRuntimeVolume(t *testing.T) {
	dir := t.TempDir()
	current := func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "current", binaryName))
		return string(b)
	}
	for _, v := range []string{"v1", "v2", "v2", "v3"} {
		if err := Install(dir, v, []byte(v)); err != nil || current() != v {
			t.Fatalf("%s: %v, current %q", v, err, current())
		}
	}
	if err := Install(dir, "v1", []byte("other")); err == nil || current() != "v3" {
		t.Errorf("changed an installed version: %v", err)
	}
	for _, id := range []string{"", "..", "a/b", ".tmp-x"} {
		if Install(dir, id, nil) == nil {
			t.Errorf("installed %q", id)
		}
	}
	_ = os.Mkdir(filepath.Join(dir, "versions", tmpPrefix+"v4"), 0o755) // an install that stopped half way
	removed, err := Collect(dir, []string{"v1"})
	if err != nil || !slices.Equal(removed, []string{"v2"}) || current() != "v3" {
		t.Errorf("collected %q %v", removed, err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "versions", "*")); len(left) != 2 {
		t.Errorf("left: %q", left)
	}
}

func TestRegister(t *testing.T) {
	id := Identity{User: "dev", UID: 10001, GID: 10002, Home: "/home/dev"}
	has := func(shells ...string) func(string) bool {
		return func(s string) bool { return slices.Contains(shells, s) }
	}
	for _, c := range []struct{ name, passwd, group, wantPasswd, wantGroup, shell string }{
		{"the image's user", "root:x:0:0:root:/root:/bin/sh\ndev:x:1000:1000:Dev:/home/x:/bin/zsh\nz:x:9:9::/:\n", "root:x:0:\ndev:x:1000:a\n",
			"root:x:0:0:root:/root:/bin/sh\ndev:x:10001:10002::/home/dev:/bin/zsh\nz:x:9:9::/:\n", "root:x:0:\ndev:x:10002:\n", "/bin/zsh"},
		{"another of the id", "a:x:10001:5::/a:/bin/sh\ndev:x:1::/x\n", "g:x:10002:\n",
			"dev:x:10001:10002::/home/dev:/bin/bash\na:x:10001:5::/a:/bin/sh\n", "dev:x:10002:\ng:x:10002:\n", "/bin/bash"},
		{"no login", "dev:x:1::::/sbin/nologin\n", "", "dev:x:10001:10002::/home/dev:/bin/bash\n", "dev:x:10002:\n", "/bin/bash"},
		{"no files", "", "", "dev:x:10001:10002::/home/dev:/bin/bash\n", "dev:x:10002:\n", "/bin/bash"},
	} {
		etc := t.TempDir()
		if c.passwd != "" {
			_ = os.WriteFile(etc+"/passwd", []byte(c.passwd), 0o644)
			_ = os.WriteFile(etc+"/group", []byte(c.group), 0o644)
		}
		for range 2 { // every start does it again
			shell, err := id.register(etc, has("/sbin/nologin", "/bin/zsh", "/bin/bash", "/bin/sh"))
			p, _ := os.ReadFile(etc + "/passwd")
			g, _ := os.ReadFile(etc + "/group")
			if err != nil || shell != c.shell || string(p) != c.wantPasswd || string(g) != c.wantGroup {
				t.Errorf("%s: %q %v\n%s%s", c.name, shell, err, p, g)
			}
		}
	}
	etc := t.TempDir()
	_ = os.Symlink("/etc/passwd", etc+"/passwd")
	if _, err := id.register(etc, has()); err == nil {
		t.Error("followed a link")
	}
	for _, bad := range []Identity{{"dev", 0, 1, "/h"}, {"dev", RelayID, 1, "/h"}, {"dev", 1, BridgeID, "/h"}, {"root", 1, 1, "/h"}, {"a:b", 1, 1, "/h"}, {"dev", 1, 1, "/"}, {"dev", 1, 1, "/a/../b"}} {
		if bad.check() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestBridge(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "s")
	a, b := net.Pipe()
	go serveBridge(b, socket, os.Getuid())
	client := mux.Client(a)
	defer client.Close()
	request := func() (byte, error) {
		st, err := client.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		_ = termd.WriteMessage(st, termd.KindList, nil)
		kind, _, err := termd.ReadMessage(st)
		return kind, err
	}
	if k, err := request(); k != termd.KindError || err != nil {
		t.Errorf("without a daemon: %c %v", k, err)
	}

	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- termd.ServeListener(ctx, ln, termd.Options{PeerUID: os.Getuid(), SFTP: []string{"/bin/false"}, EnvFile: dir + "/env"})
	}()
	if k, err := request(); k != termd.KindListed || err != nil {
		t.Errorf("list: %c %v", k, err)
	}
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestSupervise(t *testing.T) {
	run := func(script string, stops int) error {
		r, w, _ := os.Pipe()
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Stdin = r
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		r.Close()
		stopped, ch := make(chan os.Signal, stops), make(chan os.Signal, 1)
		for range stops {
			stopped <- unix.SIGTERM
		}
		go func() { // the kernel's SIGCHLD, for a process that is not PID 1
			for range 50 {
				time.Sleep(20 * time.Millisecond)
				select {
				case ch <- unix.SIGCHLD:
				default:
				}
			}
		}()
		return supervise(cmd.Process.Pid, w, stopped, ch)
	}
	if err := run("cat; exit 0", 2); err != nil {
		t.Errorf("a stop: %v", err)
	}
	for script, stops := range map[string]int{"exit 0": 0, "cat; exit 3": 1} {
		if err := run(script, stops); err == nil || !strings.Contains(err.Error(), "ended") {
			t.Errorf("%q: %v", script, err)
		}
	}
}
