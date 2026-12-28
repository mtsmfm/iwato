//go:build linux && !uitest

package native

import (
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iwato/internal/dockercli"
	"iwato/internal/netd"
	"iwato/internal/policy"
	"iwato/internal/sandboxinit"
)

// TestDocker runs netd and a sandbox on a Docker engine as Iwato will. It runs
// with IWATO_INIT_DOCKER=1 and in GitHub Actions.
func TestDocker(t *testing.T) {
	if os.Getenv("IWATO_INIT_DOCKER") == "" && os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("IWATO_INIT_DOCKER is not set")
	}
	const image = "alpine:3.21"
	docker := dockercli.Runner{Exe: "docker"}
	must := func(args ...string) string {
		t.Helper()
		out, err := docker.Run(t.Context(), nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	bin := t.TempDir()
	build := exec.Command("go", "build", "-o", bin+"/", "iwato/cmd/iwato-init", "iwato/cmd/iwato-netd")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(bin, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	must("image", "pull", "--quiet", image)
	o := Options{Run: docker, Command: func(args ...string) *exec.Cmd { return exec.Command("docker", args...) }, Docker: true, Prefix: fmt.Sprintf("iwato-native-test-%d", os.Getpid()), Owner: fmt.Sprintf("test-%d", os.Getpid()), Image: image, Dir: t.TempDir(),
		InitBinary: read("iwato-init"), NetdBinary: read("iwato-netd")}
	r := New(o)
	home, server := o.Prefix+"-home", o.Prefix+"-server"
	t.Cleanup(func() {
		rm := func(args ...string) { _ = exec.Command("docker", args...).Run() }
		out, _ := exec.Command("docker", "ps", "-aq", "--filter", "name="+o.Prefix).Output()
		for _, id := range strings.Fields(string(out)) {
			if t.Failed() {
				logs, _ := exec.Command("docker", "logs", id).CombinedOutput()
				t.Logf("%s: %s", id, logs)
			}
			rm("rm", "-f", "-v", id)
		}
		for _, v := range []string{home, r.runtimeVolume(), r.channelVolume(), r.stateVolume()} {
			rm("volume", "rm", "-f", v)
		}
		rm("network", "rm", r.network())
	})

	if err := r.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r.EnsureNetd(t.Context()); err != nil {
		t.Fatal(err)
	}
	must("container", "create", "--name", server, "--network", r.network(), "--network-alias", "db.example", image,
		"sh", "-c", `while true; do printf 'HTTP/1.0 200 OK\r\n\r\nhello\n' | nc -l -p 5432; done`)
	must("container", "start", server)
	address := must("container", "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", server)

	ca, caKey, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	set := func(r *Runtime) {
		t.Helper()
		a, err := r.Ask(t.Context(), netd.Request{Set: &netd.State{Sandboxes: []netd.SandboxState{{ID: "box-id", Secret: "sesame", CA: ca, CAKey: caKey, Rules: map[string]policy.Rule{"r": {
			Binaries: []policy.Binary{{Path: "/**"}}, Endpoints: []policy.Endpoint{{Host: "db.example", Port: 5432, AllowedIPs: []string{address}}}}}}},
			Forbidden: []netip.AddrPort{netip.MustParseAddrPort("127.0.0.1:1")}}})
		if err != nil || len(a.Dropped) > 0 {
			t.Fatalf("%v %+v", err, a)
		}
	}
	set(r)

	must("volume", "create", home)
	box := Box{Name: "a", Image: image, UID: 10001, Home: "/home/dev", Volumes: []Volume{{home, "/home/dev"}}, Env: map[string]string{"IWATO_TEST": "x"}, CPUs: 1, MemoryGiB: 1}
	if err := r.CreateBox(t.Context(), box); err != nil {
		t.Fatal(err)
	}
	config := sandboxinit.Config{Sandbox: "box-id", Secret: "sesame", CA: ca}
	get := func(when string) {
		t.Helper()
		got := ""
		for range 30 {
			out, err := docker.Run(t.Context(), nil, "container", "exec", "--user", "10001:10001", r.boxName("a"), "wget", "-T", "5", "-qO-", "http://db.example:5432/")
			if got = fmt.Sprint(string(out), err); string(out) == "hello\n" {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Errorf("%s: %s", when, got)
	}
	for _, when := range []string{"the first start", "a restart"} {
		if err := r.StartBox(t.Context(), "a", config); err != nil {
			t.Fatal(err)
		}
		get(when)
		streams(t, r, "a")
		if s, err := r.Box(t.Context(), "a"); err != nil || !s.Running || s.ImageID == "" {
			t.Error(s, err)
		}
		if err := r.StopBox(t.Context(), "a"); err != nil {
			t.Fatal(err)
		}
		if s, err := r.Box(t.Context(), "a"); err != nil || s.Running || s.ExitCode != 0 {
			t.Error("stopped:", s, err)
		}
	}
	if err := r.StartBox(t.Context(), "a", config); err != nil {
		t.Fatal(err)
	}

	// Another version, as an update of Iwato brings, takes over with the state.
	o.NetdBinary = append(o.NetdBinary[:len(o.NetdBinary):len(o.NetdBinary)], "v2"...)
	two := New(o)
	if err := two.EnsureNetd(t.Context()); err != nil {
		t.Fatal(err)
	}
	get("after an update")
	set(two)

	// A lost key: netd starts anew and gets the state again.
	o.Dir = t.TempDir()
	must("container", "restart", "--time", "1", two.netd)
	lost := New(o)
	if err := lost.EnsureNetd(t.Context()); err != nil {
		t.Fatal(err)
	}
	set(lost)
	get("after a lost key")

	if err := lost.Collect(t.Context()); err != nil {
		t.Error(err)
	}
	if err := r.StopBox(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	if err := r.StartBox(t.Context(), "a", config); err != nil {
		t.Fatal("the current iwato-init was collected:", err)
	}
	if err := r.RemoveBox(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	if s, err := r.Box(t.Context(), "a"); err != nil || s.ID != "" {
		t.Error(s, err)
	}
	must("container", "remove", "--force", server) // the test's own, in netd's network
	if err := lost.RemoveAll(t.Context()); err != nil {
		t.Error(err)
	}
	for _, kind := range [][]string{{"container", "list", "--all"}, {"volume", "list"}} {
		if left := must(append(kind, "--quiet", "--filter", "label="+ownerLabel+"="+o.Owner)...); left != "" {
			t.Error("left:", kind[0], left)
		}
	}
}
