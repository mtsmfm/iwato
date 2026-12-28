//go:build linux && !uitest

package sandboxinit

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"

	"iwato/internal/mux"
	"iwato/internal/termd"
)

// TestDocker starts iwato-init as root in containers of a Docker engine, as
// Iwato will: the runtime volume, the users, the limits, the bridge, an update
// at a restart. It runs with IWATO_INIT_DOCKER=1 and in GitHub Actions, whose
// Linux machines have Docker.
func TestDocker(t *testing.T) {
	if os.Getenv("IWATO_INIT_DOCKER") == "" && os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("IWATO_INIT_DOCKER is not set")
	}
	docker := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := docker(args...)
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return out
	}
	bin := t.TempDir()
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "v1"), "iwato/cmd/iwato-init")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(bin, "v1"))
	if err != nil {
		t.Fatal(err)
	}
	// Another content that runs the same.
	if err := os.WriteFile(filepath.Join(bin, "v2"), append(b, "v2"...), 0o755); err != nil {
		t.Fatal(err)
	}
	prefix := fmt.Sprintf("iwato-init-test-%d", os.Getpid())
	volume := prefix + "-runtime"
	must("volume", "create", volume)
	t.Cleanup(func() { _, _ = docker("volume", "rm", "-f", volume) })
	installer := func(version string, args ...string) string {
		t.Helper()
		return must(append([]string{"run", "--rm", "--network", "none", "--user", "0:0", "-v", volume + ":/.iwato", "-v", filepath.Join(bin, version) + ":/i:ro",
			"--entrypoint", "/i", "ubuntu:24.04"}, args...)...)
	}
	installer("v1", "install", "/.iwato", "v1")

	for i, image := range []string{"ubuntu:24.04", "alpine:3.21"} {
		t.Run(image, func(t *testing.T) {
			name := fmt.Sprintf("%s-%d", prefix, i)
			uid := strconv.Itoa(10001 + i)
			must("volume", "create", name+"-home")
			t.Cleanup(func() { _, _ = docker("volume", "rm", "-f", name+"-home") })
			t.Cleanup(func() {
				if t.Failed() {
					out, _ := docker("logs", name)
					t.Log("container:", out)
				}
				_, _ = docker("rm", "-f", "-v", name)
			})
			// No engine filter: the limits must be Iwato's own.
			must("create", "--name", name, "--network", "none", "--no-healthcheck", "--user", "0:0", "--workdir", "/", "--stop-signal", "SIGTERM",
				"--security-opt", "seccomp=unconfined", "--security-opt", "apparmor=unconfined",
				"-v", volume+":/.iwato:ro", "-v", name+"-home:/home/dev", "-v", "/data",
				"--entrypoint", "/.iwato/current/iwato-init", image, "boot", "-uid", uid, "-gid", uid, "-writable", "/data", "-writable", "/etc/hostname", "-writable", "/absent")

			must("start", name)
			b := openBridge(t, name)
			if v := b.version(t); !strings.Contains(v, "/versions/v1/") {
				t.Errorf("serves %s", v)
			}
			for script, want := range map[string]string{
				`id -un; id -u; id -G; echo $HOME $USER; stat -c %u:%a /home/dev`:                                                           "dev\n" + uid + "\n" + uid + "\n/home/dev dev\n" + uid + ":700\n",
				`grep -E '^(CapEff|CapPrm|NoNewPrivs|Seccomp):' /proc/self/status | tr -d '\t\n'`:                                           "CapPrm:0000000000000000CapEff:0000000000000000NoNewPrivs:1Seccomp:2",
				`cat /proc/self/coredump_filter; ls /proc/self/fd | tr '\n' ' '`:                                                            "00000000\n0 1 2 3 ",
				`echo a >~/a && mv ~/a /tmp/a && cat /tmp/a; ls -d /home/dev | cat`:                                                         "a\n/home/dev\n",
				`for p in /etc/x /run/iwato/x /.iwato/x /proc/self/coredump_filter; do (echo 1 >$p) 2>/dev/null && echo $p; done; echo end`: "end\n",
				`echo a >/data/a && cat /data/a`:                                                   "a\n",
				`unshare -U true 2>/dev/null || echo refused`:                                      "refused\n",
				`grep -E '^(Uid|CapEff):' /proc/1/status | tr -s '\t\n' ' '`:                       "Uid: 64641 64641 64641 64641 CapEff: 0000000000000000 ",
				`kill 1 2>/dev/null || echo refused; tr '\0' ' ' </proc/1/cmdline | cut -d' ' -f2`: "refused\nrelay\n",
			} {
				if got := b.run(t, script); got != want {
					t.Errorf("%s\n got %q\nwant %q", script, got, want)
				}
			}
			b.files(t)
			// The workload's user can neither reach nor replace the socket.
			if out, err := docker("exec", "-i", "--user", uid+":"+uid, name, InitPath, "bridge"); err == nil {
				t.Errorf("the workload's user runs a bridge: %s", out)
			}

			// An update installed meanwhile is for the next start, which must
			// also find /run and /etc as the last one left them.
			installer("v2", "install", "/.iwato", "v2")
			if v := openBridge(t, name).version(t); !strings.Contains(v, "/versions/v1/") {
				t.Errorf("after an update, serves %s", v)
			}
			if out := installer("v2", "collect", "/.iwato", "v1"); out != "" {
				t.Errorf("collected %q", out)
			}
			began := time.Now()
			must("stop", name)
			if code := must("inspect", "-f", "{{.State.ExitCode}}", name); code != "0" || time.Since(began) > 6*time.Second {
				t.Errorf("the stop took %s, exit %s", time.Since(began), code)
			}
			must("start", name)
			b = openBridge(t, name)
			if v := b.version(t); !strings.Contains(v, "/versions/v2/") {
				t.Errorf("after a restart, serves %s", v)
			}
			if got := b.run(t, "id -un; grep -c '^dev:' /etc/passwd"); got != "dev\n1\n" {
				t.Errorf("after a restart: %q", got)
			}
			installer("v1", "install", "/.iwato", "v1") // for the next image
		})
	}
	if out := installer("v2", "collect", "/.iwato"); out != "v2" {
		t.Errorf("collected %q", out)
	}
}

type testBridge struct{ *mux.Session }

type pipes struct {
	io.Reader
	io.WriteCloser
}

func openBridge(t *testing.T, container string) testBridge {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		cmd := exec.Command("docker", "exec", "-i", "--user", fmt.Sprintf("%d:%d", BridgeID, BridgeID), container, InitPath, "bridge")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		in, _ := cmd.StdinPipe()
		out, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		b := testBridge{mux.Client(pipes{out, in})}
		kind, _, err := b.list(t)
		if err == nil && kind == termd.KindListed {
			t.Cleanup(func() { b.Close(); _ = cmd.Wait() })
			return b
		}
		b.Close()
		_ = cmd.Wait()
		if time.Now().After(deadline) {
			t.Fatalf("no bridge: %c %v %s", kind, err, &stderr)
		}
	}
}

func (b testBridge) open(t *testing.T) *mux.Stream {
	t.Helper()
	st, err := b.Open()
	if err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(20*time.Second, func() { st.Close() })
	t.Cleanup(func() { timer.Stop(); st.Close() })
	return st
}

func (b testBridge) list(t *testing.T) (byte, []byte, error) {
	st, err := b.Open()
	if err != nil {
		return 0, nil, err
	}
	defer st.Close()
	_ = termd.WriteMessage(st, termd.KindList, nil)
	return termd.ReadMessage(st)
}

func (b testBridge) version(t *testing.T) string {
	t.Helper()
	_, p, err := b.list(t)
	if err != nil {
		t.Fatal(err)
	}
	return string(p)
}

// run returns what script writes in a terminal of its own.
func (b testBridge) run(t *testing.T, script string) string {
	t.Helper()
	st := b.open(t)
	defer st.Close()
	_ = termd.WriteJSON(st, termd.KindOpen, termd.Open{Name: "t", Cmd: []string{"/bin/sh", "-c", script}, Dir: "/"})
	var out []byte
	for {
		kind, p, err := termd.ReadMessage(st)
		if err != nil {
			t.Fatalf("%s: %v after %q", script, err, out)
		}
		switch kind {
		case termd.KindOutput:
			out = append(out, p...)
		case termd.KindError:
			t.Fatalf("%s: %s", script, p)
		case termd.KindExit:
			return strings.ReplaceAll(string(out), "\r\n", "\n")
		}
	}
}

func (b testBridge) files(t *testing.T) {
	t.Helper()
	st := b.open(t)
	if err := termd.OpenStream(st, termd.KindSFTP, nil); err != nil {
		t.Fatal(err)
	}
	c, err := sftp.NewClientPipe(st, st)
	if err != nil {
		t.Fatal(err)
	}
	list, err := c.ReadDir("/")
	if err != nil || len(list) == 0 {
		t.Errorf("listing /: %v", err)
	}
	for _, fi := range list {
		if fi.Name() == ".iwato" || fi.Name() == "proc" {
			t.Errorf("/ lists %s", fi.Name())
		}
	}
	if f, err := c.Create("/etc/iwato-test"); err == nil {
		f.Close()
		t.Error("SFTP writes outside the user's folders")
	}
	if err := c.Mkdir("/home/dev/made"); err != nil {
		t.Error(err)
	}
}
