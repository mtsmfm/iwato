//go:build linux && !uitest

package netd

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iwato/internal/netproto"
	"iwato/internal/policy"
	"iwato/internal/sandboxinit"
)

// TestDocker carries a sandbox's connection to a server through iwato-init
// and iwato-netd in containers, and through an update of netd. It runs with
// IWATO_INIT_DOCKER=1 and in GitHub Actions.
func TestDocker(t *testing.T) {
	if os.Getenv("IWATO_INIT_DOCKER") == "" && os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("IWATO_INIT_DOCKER is not set")
	}
	docker := func(stdin []byte, args ...string) (string, error) {
		c := exec.Command("docker", args...)
		c.Stdin = bytes.NewReader(stdin)
		out, err := c.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := docker(nil, args...)
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return out
	}
	const image = "alpine:3.21"
	bin := t.TempDir()
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", bin, "iwato/cmd/iwato-init", "iwato/cmd/iwato-netd")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	prefix := fmt.Sprintf("iwato-netd-test-%d", os.Getpid())
	container := func(name string, args ...string) string {
		t.Helper()
		t.Cleanup(func() {
			if t.Failed() {
				out, _ := docker(nil, "logs", name)
				t.Logf("%s: %s", name, out)
			}
			_, _ = docker(nil, "rm", "-f", "-v", name)
		})
		must(append([]string{"create", "--name", name}, args...)...)
		return name
	}
	must("network", "create", prefix)
	t.Cleanup(func() { _, _ = docker(nil, "network", "rm", prefix) })
	for _, v := range []string{"-channel", "-state"} {
		must("volume", "create", prefix+v)
		t.Cleanup(func() { _, _ = docker(nil, "volume", "rm", "-f", prefix+v) })
	}
	server := container(prefix+"-server", "--network", prefix, "--network-alias", "db.example", "--network-alias", "other.example", image,
		"sh", "-c", `while true; do printf 'HTTP/1.0 200 OK\r\n\r\nhello\n' | nc -l -p 5432; done`)
	must("start", server)
	address := must("inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", server)

	admin := func(netd string, q Request) (string, error) {
		b, _ := json.Marshal(q)
		return docker(b, "exec", "-i", "--user", fmt.Sprintf("%d:%d", sandboxinit.NetdID, sandboxinit.NetdID), netd, "/iwato-netd", "admin")
	}
	startNetd := func(name string) string {
		must("start", container(name, "--network", prefix, "--user", "0:0", "-v", prefix+"-channel:"+netproto.Dir, "-v", prefix+"-state:"+stateDir,
			"-v", filepath.Join(bin, "iwato-netd")+":/iwato-netd:ro", "--entrypoint", "/iwato-netd", image))
		for range 50 {
			_, _ = admin(name, Request{Unlock: testKey})
			if out, _ := docker(nil, "logs", name); strings.Contains(out, "serving") {
				return name
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("netd does not serve")
		return ""
	}
	ca, caKey := testCA(t)
	set := func(netd string, host string, allowed ...string) {
		t.Helper()
		out, err := admin(netd, Request{Set: &State{
			Sandboxes: []SandboxState{{ID: "box", Secret: "sesame", CA: ca, CAKey: caKey, Rules: map[string]policy.Rule{"r": {
				Binaries: []policy.Binary{{Path: "/**"}}, Endpoints: []policy.Endpoint{{Host: host, Port: 5432, AllowedIPs: allowed},
					{Host: "api.example", Port: 443, Protocol: "rest", Access: policy.AccessReadOnly, Path: "/v1/**", Enforcement: policy.EnforcementEnforce}}}}}},
			Forbidden: []netip.AddrPort{netip.MustParseAddrPort("127.0.0.1:1")},
		}})
		if err != nil || strings.Contains(out, `"error"`) || strings.Contains(out, `"dropped"`) {
			t.Fatalf("%v %s", err, out)
		}
	}

	config, _ := json.Marshal(sandboxinit.Config{Sandbox: "box", Secret: "sesame", CA: ca})
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	_ = w.WriteHeader(&tar.Header{Name: strings.TrimPrefix(sandboxinit.ConfigPath, "/"), Mode: 0o400, Size: int64(len(config))})
	_, _ = w.Write(config)
	w.Close()

	netd1 := startNetd(prefix + "-1")
	box := container(prefix+"-box", "--network", "none", "--cap-add", "NET_ADMIN", "--cap-add", "SYS_ADMIN", "--user", "0:0", "--security-opt", "seccomp=unconfined", "--security-opt", "apparmor=unconfined",
		"-v", prefix+"-channel:"+netproto.Dir+":ro", "-v", filepath.Join(bin, "iwato-init")+":/iwato-init:ro", "--entrypoint", "/iwato-init", image, "boot", "-uid", "10001", "-gid", "10001")
	if out, err := docker(archive.Bytes(), "cp", "-", box+":/"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	must("start", box)
	get := func(host string) string {
		out, err := docker(nil, "exec", "--user", "10001:10001", box, "wget", "-T", "10", "-qO-", "http://"+host+":5432/")
		if err != nil {
			return "refused"
		}
		return out
	}
	eventually := func(what, host, want string) {
		t.Helper()
		got := ""
		for range 20 { // the sandbox boots; the server's nc starts again
			if got = get(host); got == want {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Errorf("%s: %q, want %q", what, got, want)
	}

	set(netd1, "db.example", address)
	eventually("an allowed host", "db.example", "hello")
	// The answer is netd's, so that the sandbox trusts its certificate.
	if out, _ := docker(nil, "exec", "--user", "10001:10001", box, "wget", "-T", "10", "-qO-", "https://api.example/admin"); !strings.Contains(out, "403") {
		t.Errorf("a path the policy does not allow, over HTTPS: %q", out)
	}
	if got := get("other.example"); got != "refused" {
		t.Errorf("a host the policy does not name: %q", got)
	}
	set(netd1, "db.example")
	if got := get("db.example"); got != "refused" {
		t.Errorf("a private address that was not granted: %q", got)
	}
	set(netd1, "db.example", address)

	netd2 := startNetd(prefix + "-2")
	must("stop", "--time", "20", netd1)
	if code := must("inspect", "--format", "{{.State.ExitCode}}", netd1); code != "0" {
		t.Errorf("the first netd ended with %s", code)
	}
	eventually("after an update, from the kept state", "db.example", "hello")
	if out := must("exec", netd2, "sh", "-c", "stat -c '%a %u:%g' "+netproto.Dir+" "+netproto.Dir+"/netd-*.sock "+stateDir+"/state.json; grep -E '^(Uid|CapEff)' /proc/1/status | tr -s '\\t\\n' ' '"); out !=
		"2710 64640:64641\n660 64640:64641\n600 64640:64640\nUid: 64640 64640 64640 64640 CapEff: 0000000000000000" {
		t.Errorf("netd's files and user:\n%s", out)
	}
}
