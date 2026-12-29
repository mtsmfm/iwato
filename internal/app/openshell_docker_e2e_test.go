package app

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"iwato/internal/native"
	"iwato/internal/openshell/client"
	"iwato/internal/openshell/gateway"
	"iwato/internal/policy"
)

// TestDockerE2E runs Iwato on a Docker engine as on macOS (docs/adr/0002):
// the gateway container with upstream's Docker driver, a sandbox whose home
// is a labelled volume with a 1 GiB /dev/shm, and the home outliving a stop
// and a delete. It needs a Docker engine (.github/workflows/e2e.yml) and
// is skipped unless IWATO_E2E_DOCKER=1. It uses the gateway's port and
// removes the gateway it made.
func TestDockerE2E(t *testing.T) {
	if os.Getenv("IWATO_E2E_DOCKER") == "" {
		t.Skip("set IWATO_E2E_DOCKER=1 with a Docker engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	dir := t.TempDir()
	c := defaultConfig()
	c.Namespace = "e2e"
	e, err := NewEngine(c)
	if err != nil || !e.docker {
		t.Fatal(err, e)
	}
	// A small image of the convention: a non-root user whose home is
	// /home/dev, and WORKDIR outside it.
	img := filepath.Join(dir, "image")
	if err := os.MkdirAll(img, 0o755); err != nil {
		t.Fatal(err)
	}
	dockerfile := "FROM ubuntu:24.04\nRUN useradd -m -d /home/dev -u 1001 -s /bin/bash dev && install -d -o dev -g dev /sandbox\nUSER dev\nWORKDIR /sandbox\n"
	if err := os.WriteFile(filepath.Join(img, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	const image = "iwato-e2e-docker:1"
	if out, err := exec.CommandContext(ctx, e.exe, "image", "build", "--tag", image, img).CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", image, err, out)
	}

	o := NewOpenShell(e, dir)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if t.Failed() {
			out, _ := exec.CommandContext(ctx, e.exe, "container", "logs", "--tail", "200", c.prefix()+"-gateway").CombinedOutput()
			t.Logf("gateway output:\n%s", out)
		}
		removed, err := gateway.Remove(ctx, o.gatewayCLI(), o.gatewayOptions(ctx))
		t.Log("removed", removed, err)
	})
	o.Prepare(ctx)
	if o.err != nil {
		log, _ := os.ReadFile(o.logPath())
		t.Fatalf("prepare: %v\n%s", o.err, tail(string(log), 4000))
	}
	w := newSandbox("e2e")
	w.Image = image
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		t.Log("delete:", o.Delete(ctx, w, true))
	})
	run := func(script string) string {
		t.Helper()
		_, conn, err := o.clients(ctx)
		if err != nil {
			t.Fatal(err)
		}
		p, err := client.Start(ctx, conn, openshellWorkspace, w.Name, []string{"/bin/sh", "-c", script}, client.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		p.CloseWrite()
		out, _ := io.ReadAll(p)
		if code, err := p.Wait(); code != 0 || err != nil {
			t.Fatalf("%s: exit %d %v\n%s", script, code, err, out)
		}
		return string(out)
	}
	start := func() {
		t.Helper()
		if err := o.Start(ctx, w); err != nil {
			t.Fatal("start:", err, o.Status(ctx, w))
		}
	}

	start()
	out := run(`id -un; echo kept >"$HOME/kept"; df -k /dev/shm | tail -1`)
	if !strings.HasPrefix(out, "dev\n") || !strings.Contains(out, "1048576") {
		t.Fatalf("user and /dev/shm:\n%s", out)
	}
	if err := o.Stop(ctx, w); err != nil {
		t.Fatal("stop:", err)
	}
	start()
	if out := run(`cat "$HOME/kept"`); out != "kept\n" {
		t.Fatalf("after a restart: %q", out)
	}
	// A recreate keeps the home's volume.
	if err := o.Delete(ctx, w, false); err != nil {
		t.Fatal("delete:", err)
	}
	start()
	if out := run(`cat "$HOME/kept"`); out != "kept\n" {
		t.Fatalf("after a delete: %q", out)
	}
	if err := o.CreateProvider(ctx, "gh", githubProfileID, map[string]string{"GITHUB_TOKEN": "e2e-SECRET"}, nil); err != nil {
		t.Fatal(err)
	}
	// Rules changed without Iwato are only in OpenShell.
	if out, err := exec.CommandContext(ctx, e.exe, "container", "exec", c.prefix()+"-gateway", "openshell", "policy", "update", w.Name,
		"--add-endpoint", "kept.example:443:read-only:rest:enforce", "--rule-name", "kept", "--binary", "/usr/bin/curl").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// The version before did not write the list of the providers, and its gateway
	// is stopped.
	if err := os.Remove(filepath.Join(dir, providerListFile)); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(ctx, e.exe, "container", "stop", c.prefix()+"-gateway").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	nativeAfterOpenShell(ctx, t, e, dir, w)
}

// nativeAfterOpenShell has the native runtime (ADR 0052) replace OpenShell with
// its sandbox running, and runs a sandbox of the real image too.
func nativeAfterOpenShell(ctx context.Context, t *testing.T, e *Engine, dir string, w Sandbox) {
	real := newSandbox("real")
	real.Providers = []string{"gh"}
	own := newSandbox("own") // its image has a home with files
	own.Image = w.Image
	if err := e.EnsureImage(ctx, dir, func(ImageState) {}); err != nil {
		t.Fatal(err)
	}
	n := NewNative(e, dir, func() []Sandbox { return []Sandbox{w, real, own} }, nil)
	bin := t.TempDir()
	build := exec.CommandContext(ctx, "go", "build", "-o", bin+"/", "iwato/cmd/iwato-init", "iwato/cmd/iwato-netd")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rt := n.rt.(*native.Runtime)
	for name, to := range map[string]*[]byte{"iwato-init": &rt.InitBinary, "iwato-netd": &rt.NetdBinary} {
		b, err := os.ReadFile(filepath.Join(bin, name))
		if err != nil {
			t.Fatal(err)
		}
		*to = b
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if t.Failed() {
			out, _ := exec.CommandContext(ctx, e.exe, "container", "ls", "--all").CombinedOutput()
			t.Logf("%s", out)
			ids, _ := exec.CommandContext(ctx, e.exe, "container", "ls", "--all", "--quiet", "--filter", "label="+native.RoleLabel).Output()
			for _, id := range strings.Fields(string(ids)) {
				out, _ := exec.CommandContext(ctx, e.exe, "container", "logs", "--tail", "100", id).CombinedOutput()
				t.Logf("%s:\n%s", id, out)
			}
		}
		for _, warning := range n.Reset(ctx, []Sandbox{w, real, own}, func(string, map[string]any, string) {}) {
			t.Error("reset:", warning)
		}
	})
	n.Prepare(ctx)
	if err := n.prepared(ctx); !errors.Is(err, errTakeOver) {
		t.Fatal("not asked:", err)
	}
	if out, err := exec.CommandContext(ctx, e.exe, "container", "ls", "--all", "--quiet", "--filter", "label=openshell.ai/managed-by").Output(); err != nil || len(out) == 0 {
		t.Errorf("OpenShell's containers went before the owner agreed: %s %v", out, err)
	}
	if !n.ConfirmTakeOver(ctx) {
		t.Fatal("not confirmed")
	}
	if err := n.prepared(ctx); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(ctx, e.exe, "container", "ls", "--all", "--quiet", "--filter", "label=openshell.ai/managed-by").Output(); err != nil || len(out) > 0 {
		t.Errorf("OpenShell's containers are left: %s %v", out, err)
	}
	if list, _, err := n.ListProviders(ctx); err != nil || len(list) != 1 || list[0].Name != "gh" || list[0].Profile != githubProfileID || len(list[0].Keys) != 0 {
		t.Errorf("providers: %+v %v", list, err)
	}
	if err := n.UpdateProvider(ctx, "gh", map[string]string{"GITHUB_TOKEN": "e2e-SECRET"}, nil); err != nil {
		t.Fatal(err)
	}
	run := func(w Sandbox, want string, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		out, _, status, err := n.output(ctx, w.Name, 64<<10, args...)
		if got := strings.TrimSpace(string(out)); got != want || err != nil {
			t.Errorf("%q: %q, want %q (exit %d, %v)", args, got, want, status, err)
		}
	}
	if rules, err := n.PolicyRules(ctx, w); err != nil || len(rules["kept"].Endpoints) != 1 || rules["kept"].Endpoints[0].Access != policy.AccessReadOnly {
		t.Errorf("the policy: %+v %v", rules, err)
	}
	for _, sb := range []Sandbox{w, real, own} {
		if err := n.Start(ctx, sb); err != nil {
			t.Fatal(sb.Name, err)
		}
	}
	run(w, "dev kept dev", "/bin/sh", "-c", `echo $(id -un) $(cat "$HOME/kept") $(stat -c %U "$HOME/kept"); [ "$(id -u)" -gt 10000 ]`)

	run(own, "dev dev", "/bin/sh", "-c", `echo $(stat -c %U "$HOME" "$HOME/.bashrc")`)

	fetch := []string{"/usr/bin/curl", "-sS", "-o", "/dev/null", "-w", "%{http_code}", "https://example.com/"}
	run(real, "ready", "/bin/sh", "-c", `test -r /etc/iwato/agents/network.md && touch ~/x /tmp/x && ! touch /etc/x 2>/dev/null && echo ready`)
	run(real, "handle", "/bin/sh", "-c", `exec /bin/bash -ic "$0" 2>/dev/null`, `[ -n "$GH_TOKEN" ] && [ "$GH_TOKEN" != e2e-SECRET ] && echo handle`)
	run(real, "blocked", "/bin/sh", "-c", `test "$(`+strings.Join(fetch, " ")+` 2>/dev/null)" = 200 || echo blocked`)
	run(real, "told", "/bin/sh", "-c", `curl -sS http://policy.local/v1/denials | grep -q example.com && echo told`)
	if v, err := n.Proposals(ctx, real); err != nil || !slices.ContainsFunc(v.Blocked, func(b BlockedRequest) bool { return b.Host == "example.com" }) {
		t.Errorf("blocked: %+v %v", v.Blocked, err)
	}
	if _, err := n.EditPolicy(ctx, real, PolicyEdit{Op: "add", Host: "example.com", Ports: []uint32{443}, Access: "read-only", AnyBinary: true}); err != nil {
		t.Fatal(err)
	}
	run(real, "200", fetch...)
	run(real, "403", "/usr/bin/curl", "-sS", "-o", "/dev/null", "-w", "%{http_code}", "-X", "POST", "https://example.com/")
	run(real, "up", "/bin/bash", "-lc", `iwato-desktop >/tmp/desktop.log 2>&1; for i in $(seq 30); do curl -s -o /dev/null http://127.0.0.1:6080/ && echo up && exit; sleep 1; done; cat /tmp/desktop.log ~/.cache/iwato-desktop.log`)
}

func tail(s string, n int) string { return s[max(0, len(s)-n):] }
