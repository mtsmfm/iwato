//go:build linux && !uitest

package runtimeinstall

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"iwato/internal/dockercli"
	"iwato/internal/sandboxinit"
)

// TestDocker installs in a volume of a Docker engine. It runs with
// IWATO_INIT_DOCKER=1 and in GitHub Actions.
func TestDocker(t *testing.T) {
	if os.Getenv("IWATO_INIT_DOCKER") == "" && os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("IWATO_INIT_DOCKER is not set")
	}
	const image = "ubuntu:24.04"
	engine := dockercli.Runner{Exe: "docker"}
	must := func(args ...string) string {
		t.Helper()
		out, err := engine.Run(t.Context(), nil, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	bin := filepath.Join(t.TempDir(), "iwato-init")
	build := exec.Command("go", "build", "-o", bin, "iwato/cmd/iwato-init")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	volume := fmt.Sprintf("iwato-install-test-%d", os.Getpid())
	must("image", "pull", "--quiet", image)
	must("volume", "create", volume)
	t.Cleanup(func() { _ = exec.Command("docker", "volume", "rm", "-f", volume).Run() })
	versions := func() string {
		t.Helper()
		return must("run", "--rm", "-v", volume+":/v:ro", image, "sh", "-c", "readlink /v/current; ls /v/versions")
	}

	v1 := Runtime{Volume: volume, Image: image, Binary: b}
	v2 := Runtime{Volume: volume, Image: image, Binary: append(b[:len(b):len(b)], "v2"...)} // runs the same
	for _, r := range []Runtime{v1, v1, v2} {
		if err := r.Install(t.Context(), engine); err != nil {
			t.Fatal(err)
		}
	}
	if got := versions(); !strings.HasPrefix(got, "versions/"+v2.ID()+"\n") || !strings.Contains(got, "\n"+v1.ID()) {
		t.Errorf("after two versions: %q", got)
	}
	if err := v2.Collect(t.Context(), engine, []string{v1.ID()}); err != nil || !strings.Contains(versions(), "\n"+v1.ID()) {
		t.Error("collected a version in use:", err)
	}
	if err := v2.Collect(t.Context(), engine, nil); err != nil || versions() != "versions/"+v2.ID()+"\n"+v2.ID() {
		t.Errorf("collected: %q %v", versions(), err)
	}

	broken := Runtime{Volume: volume, Image: image, Binary: []byte("#!/bin/sh\necho broken >&2; exit 3\n")}
	if err := broken.Install(t.Context(), engine); err == nil || !strings.Contains(err.Error(), "exit code 3: broken") {
		t.Error("a failed install:", err)
	}
	if left := must("container", "ls", "--all", "--quiet", "--filter", "name="+volume); left != "" {
		t.Errorf("containers left: %s", left)
	}

	home := volume + "-home"
	t.Cleanup(func() { _ = exec.Command("docker", "volume", "rm", "-f", home).Run() })
	inHome := func(script string) string {
		return must("container", "run", "--rm", "--mount", "type=volume,source="+home+",target=/h", image, "sh", "-c", "cd /h; "+script)
	}
	inHome("mkdir -p a/b; echo x > a/b/f; ln -s /etc/passwd a/link; echo r > root; chown -R 1000:1000 .; chown 0:0 root; chown 1000:7 a/b/f")
	if err := v2.Adopt(t.Context(), engine, home, 10001); err != nil {
		t.Fatal(err)
	}
	if got, want := inHome("stat -c '%n %u:%g' . a a/b a/b/f a/link root /etc/passwd"), ". 10001:10001\na 10001:10001\na/b 10001:10001\na/b/f 10001:7\na/link 10001:10001\nroot 0:0\n/etc/passwd 0:0"; got != want {
		t.Errorf("adopted: %q, want %q", got, want)
	}

	sandbox := volume + "-sandbox"
	must("container", "create", "--name", sandbox, image, "sh", "-c", "stat -c '%a %u:%g' "+sandboxinit.ConfigPath+"; cat "+sandboxinit.ConfigPath)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", sandbox).Run() })
	for _, secret := range []string{"one", "two"} { // at each start
		if err := PutConfig(t.Context(), engine, sandbox, sandboxinit.Config{Sandbox: "box", Secret: secret, CA: "ca"}); err != nil {
			t.Fatal(err)
		}
		if got, want := must("container", "start", "--attach", sandbox), "400 0:0\n"+`{"sandbox":"box","secret":"`+secret+`","ca":"ca"}`; got != want {
			t.Errorf("config: %q, want %q", got, want)
		}
	}
}
