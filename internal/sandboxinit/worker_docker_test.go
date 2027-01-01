//go:build linux

package sandboxinit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"iwato/internal/mux"
	"iwato/internal/termd"
	wk "iwato/internal/worker"
)

// TestDockerWorker runs a worker in a container with Docker's defaults, as a
// rented one has: used over its tunnel, its programs reach nothing outside.
func TestDockerWorker(t *testing.T) {
	if os.Getenv("IWATO_INIT_DOCKER") == "" && os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("IWATO_INIT_DOCKER is not set")
	}
	docker := func(args ...string) (string, error) {
		out, err := exec.CommandContext(t.Context(), "docker", args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := docker(args...)
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", args[0], err, out)
		}
		return out
	}
	const image = "ubuntu:24.04"
	must("pull", "-q", image)
	host := must("network", "inspect", "bridge", "-f", "{{(index .IPAM.Config 0).Gateway}}")

	// What the host gets from a container, by its address.
	var mu sync.Mutex
	got := map[string]int{}
	heard := func(from net.Addr) {
		h, _, _ := net.SplitHostPort(from.String())
		mu.Lock()
		got[h]++
		mu.Unlock()
	}
	tcp, err := net.Listen("tcp", net.JoinHostPort(host, "9998"))
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	udp, err := net.ListenPacket("udp", net.JoinHostPort(host, "9999"))
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			heard(c.RemoteAddr())
			c.Close()
		}
	}()
	go func() {
		for b := make([]byte, 100); ; {
			_, from, err := udp.ReadFrom(b)
			if err != nil {
				return
			}
			heard(from)
		}
	}()

	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "iwato-init"), "iwato/cmd/iwato-init")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := exec.Command("gzip", "-n", filepath.Join(dir, "iwato-init")).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	init, err := os.ReadFile(filepath.Join(dir, "iwato-init.gz"))
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("testdata/escape.py")
	if err != nil {
		t.Fatal(err)
	}
	owner, config, err := wk.Pair(7000)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("iwato-worker-test-%d", os.Getpid())
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", name).CombinedOutput()
			t.Logf("%s", logs)
		}
		_ = exec.Command("docker", "rm", "-f", name).Run()
	})
	must(append([]string{"run", "-d", "--name", name, "-e", WorkerConfig + "=" + config.Text(), "-e", "RUNPOD_API_KEY=not-for-programs", "-v", dir + ":/w:ro", image}, wk.Boot(7000, init, owner.Worker)...)...)
	address := must("inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name)

	for deadline := time.Now().Add(12 * time.Minute); ; time.Sleep(time.Second) { // it installs the tools first
		err := wk.Send(t.Context(), netip.MustParseAddrPort(address+":7000"), init, owner.Worker)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}

	tunnel := func(o wk.Owner) (*mux.Session, error) {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(address, "7000"), 2*time.Second)
		if err != nil {
			return nil, err
		}
		return o.Client(t.Context(), c)
	}
	var client *ssh.Client
	connect := func() (err error) {
		client, err = intoWorker(t, owner, address)
		return err
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if err = connect(); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	defer client.Close()
	run := func(in []byte, command string) string {
		t.Helper()
		s, err := client.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.Stdin = bytes.NewReader(in)
		out, err := s.CombinedOutput(command)
		if err != nil {
			out = fmt.Appendf(out, "\n%v", err)
		}
		return strings.TrimSpace(string(out))
	}

	if got := run(nil, "id -u; pwd; grep -E '^(CapEff|CapBnd|NoNewPrivs|Seccomp):' /proc/self/status | tr -d '\\t'"); got !=
		"10001\n/home/dev\nCapEff:0000000000000000\nCapBnd:0000000000000000\nNoNewPrivs:1\nSeccomp:2" {
		t.Errorf("the programs run as: %s", got)
	}
	// Neither the tunnel's key nor Iwato's program is in their reach.
	if got := run(nil, "env; cat /proc/1/environ /proc/1/mem; ls /proc/1/fd; ps -eo uid=,pid= | while read u p; do [ $u = 10001 ] || kill -9 $p; done"); strings.Contains(got, WorkerConfig) || strings.Contains(got, "not-for-programs") {
		t.Errorf("the configuration can be read: %s", got)
	}
	other, _, err := wk.Pair(7000)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := tunnel(wk.Owner{Key: other.Key, Worker: owner.Worker}); err == nil {
		if st, err := wk.Daemon(s); err == nil && termd.OpenStream(st, termd.KindSSH, nil) == nil {
			t.Error("a stranger got in")
		}
		s.Close()
	}

	// outside runs the script and has the host look for its server.
	outside := func(run func() string) (out string, reached bool, received int) {
		mu.Lock()
		got[address] = 0
		mu.Unlock()
		done := make(chan string, 1)
		go func() { done <- run() }()
		for {
			select {
			case out = <-done:
				mu.Lock()
				defer mu.Unlock()
				return out, reached, got[address]
			case <-time.After(200 * time.Millisecond):
				if c, err := net.DialTimeout("tcp", net.JoinHostPort(address, "8123"), time.Second); err == nil {
					reached = true
					c.Close()
				}
			}
		}
	}
	out, reached, received := outside(func() string { return run(script, "python3 - "+host) })
	if !strings.Contains(out, "loopback works") || !strings.Contains(out, "serving") {
		t.Errorf("the script did not run: %s", out)
	}
	if reached || received != 0 || strings.Contains(out, "reached from outside") {
		t.Errorf("the isolation leaks: reached %v, received %d\n%s", reached, received, out)
	}
	// The same script without the isolation, so that the above says something.
	out, reached, received = outside(func() string {
		cmd := exec.CommandContext(t.Context(), "docker", "exec", "-i", name, "python3", "-", host)
		cmd.Stdin = bytes.NewReader(script)
		b, _ := cmd.CombinedOutput()
		return string(b)
	})
	if !reached || received < 5 {
		t.Errorf("the check finds no leak where there is one: reached %v, received %d\n%s", reached, received, out)
	}

	// A lease that is over ends the container.
	s, err := tunnel(owner)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := errors.Join(wk.Renew(s, time.Hour, 5*time.Second), wk.Renew(s, 0, 5*time.Second)); err != nil {
		t.Fatal(err)
	}
	waited, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(waited, "docker", "wait", name).CombinedOutput(); err != nil {
		t.Fatalf("the container goes on: %v %s", err, out)
	}
	if status := must("inspect", "-f", "{{.State.ExitCode}}", name); status != "0" {
		t.Errorf("ended with %s", status)
	}
}

// streamConn is a mux stream as ssh's connection.
type streamConn struct{ *mux.Stream }

func (streamConn) LocalAddr() net.Addr                { return &net.TCPAddr{} }
func (streamConn) RemoteAddr() net.Addr               { return &net.TCPAddr{} }
func (c streamConn) SetDeadline(t time.Time) error    { return c.SetReadDeadline(t) }
func (streamConn) SetWriteDeadline(_ time.Time) error { return nil }

// TestDockerWorkerNeighbour: on a network of the user's, Docker's name server
// listens on the container's loopback and asks the internet. The worker's
// programs do not reach it.
func TestDockerWorkerNeighbour(t *testing.T) {
	if os.Getenv("IWATO_INIT_DOCKER") == "" && os.Getenv("GITHUB_ACTIONS") == "" {
		t.Skip("IWATO_INIT_DOCKER is not set")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "iwato-init"), "iwato/cmd/iwato-init")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	owner, config, err := wk.Pair(7000)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("iwato-worker-neighbour-%d", os.Getpid())
	if out, err := exec.Command("docker", "network", "create", name).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", name).Run()
		_ = exec.Command("docker", "network", "rm", name).Run()
	})
	docker := func(in []byte, args ...string) string {
		cmd := exec.CommandContext(t.Context(), "docker", args...)
		cmd.Stdin = bytes.NewReader(in)
		out, err := cmd.CombinedOutput()
		if err != nil {
			out = fmt.Appendf(out, "\n%v", err)
		}
		return strings.TrimSpace(string(out))
	}
	docker(nil, "run", "-d", "--name", name, "--network", name, "-e", WorkerConfig+"="+config.Text(), "-v", dir+":/w:ro",
		"ubuntu:24.04", "/w/iwato-init", "worker", "-uid", "10001", "-gid", "10001")
	address := docker(nil, "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name)
	var client *ssh.Client
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if client, err = intoWorker(t, owner, address); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%v\n%s", err, docker(nil, "logs", name))
		}
	}
	defer client.Close()
	script, err := os.ReadFile("testdata/neighbour.pl")
	if err != nil {
		t.Fatal(err)
	}
	s, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Stdin = bytes.NewReader(script)
	out, err := s.CombinedOutput("perl -")
	if got := string(out); err != nil || !strings.Contains(got, "listens on") || !strings.Contains(got, "loopback works") || strings.Contains(got, "reached") {
		t.Errorf("%v\n%s", err, got)
	}
	// Without the isolation each way works, so that the above says something.
	got := docker(script, "exec", "-i", name, "perl", "-")
	for _, way := range []string{"connect", "fastopen", "fastopen_connect", "udp", "TCP_ULP"} {
		if !strings.Contains(got, "reached "+way) {
			t.Errorf("the check does not find %s:\n%s", way, got)
		}
	}

	// A name server on another port, which Landlock does not know, ends the worker.
	docker(nil, "exec", "-d", name, "perl", "-MIO::Socket::INET", "-e", `my $l = IO::Socket::INET->new(LocalAddr => "127.0.0.11:45678", Listen => 1) or die; sleep 60`)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "docker", "wait", name).CombinedOutput(); err != nil || !strings.Contains(docker(nil, "logs", name), "a new name server") {
		t.Errorf("the worker goes on beside a new name server: %v %s", err, out)
	}
}

// intoWorker is an SSH connection to a worker's programs, through the tunnel.
func intoWorker(t *testing.T, owner wk.Owner, address string) (*ssh.Client, error) {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(address, "7000"), 2*time.Second)
	if err != nil {
		return nil, err
	}
	s, err := owner.Client(t.Context(), c)
	if err != nil {
		return nil, err
	}
	st, err := wk.Daemon(s)
	if err != nil {
		return nil, err
	}
	if err := termd.OpenStream(st, termd.KindSSH, nil); err != nil {
		return nil, err
	}
	conn, chans, reqs, err := ssh.NewClientConn(streamConn{st}, "worker", &ssh.ClientConfig{User: "dev", HostKeyCallback: ssh.InsecureIgnoreHostKey()})
	if err != nil {
		return nil, err
	}
	return ssh.NewClient(conn, chans, reqs), nil
}
