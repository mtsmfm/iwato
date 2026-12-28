package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"iwato/internal/dockercli"
	"iwato/internal/proc"
)

type hostConfig struct {
	engine      string
	linuxBin    string
	image       string
	transferMiB int
	containers  int
}

type engineCLI struct {
	exe    string
	docker bool
}

func (e engineCLI) args(a []string) []string {
	if e.docker {
		return dockercli.Args(a)
	}
	return a
}

func (e engineCLI) run(ctx context.Context, stdin []byte, a ...string) ([]byte, error) {
	a = e.args(a)
	cmd := exec.CommandContext(ctx, e.exe, a...)
	proc.Hide(cmd)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%s %s: %w: %s", e.exe, strings.Join(a, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

type execPipe struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *bytes.Buffer
}

func (e engineCLI) startExecPipe(ctx context.Context, container, user string, command ...string) (*execPipe, error) {
	a := []string{"container", "exec", "--interactive"}
	if user != "" {
		a = append(a, "--user", user)
	}
	a = append(a, container)
	a = append(a, command...)
	cmd := exec.CommandContext(ctx, e.exe, e.args(a)...)
	proc.Hide(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, fmt.Errorf("start exec %s: %w: %s", container, err, errBuf.String())
	}
	return &execPipe{cmd: cmd, stdin: in, stdout: out, stderr: &errBuf}, nil
}

func (p *execPipe) wait() error {
	err := p.cmd.Wait()
	if err != nil {
		return fmt.Errorf("%w (stderr: %s)", err, strings.TrimSpace(p.stderr.String()))
	}
	if p.stderr.Len() > 0 {
		return fmt.Errorf("unexpected stderr on binary pipe: %q", p.stderr.String())
	}
	return nil
}

func runHost(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	defEngine := "docker"
	if runtime.GOOS == "windows" {
		defEngine = "wslc"
	}
	var cfg hostConfig
	fs.StringVar(&cfg.engine, "engine", defEngine, "container CLI (wslc or docker)")
	fs.StringVar(&cfg.linuxBin, "linux-bin", "", "path to Linux wslc-spike binary (built automatically if empty)")
	fs.StringVar(&cfg.image, "image", "ghcr.io/mtsmfm/iwato-sandbox:edge", "Linux image to test against")
	fs.IntVar(&cfg.transferMiB, "transfer-mib", 1024, "MiB to stream over readonly Unix socket")
	fs.IntVar(&cfg.containers, "containers", 10, "concurrent containers for UID 1000 inotify test")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if cfg.containers < 1 {
		cfg.containers = 1
	}
	if cfg.transferMiB < 1 {
		cfg.transferMiB = 1
	}

	ctx := context.Background()
	eng := engineCLI{exe: cfg.engine, docker: !strings.Contains(strings.ToLower(cfg.engine), "wslc")}

	ver, err := eng.run(ctx, nil, "--version")
	if err != nil {
		return fmt.Errorf("engine check failed: %w", err)
	}
	fmt.Printf("== Engine: %s\n", strings.TrimSpace(string(ver)))

	linuxBinBytes, cleanupBin, err := loadOrBuildLinuxBinary(cfg.linuxBin)
	if err != nil {
		return err
	}
	defer cleanupBin()

	if _, err := eng.run(ctx, nil, "image", "inspect", "--format", "json", cfg.image); err != nil {
		fmt.Printf("== Pulling %s...\n", cfg.image)
		if _, err := eng.run(ctx, nil, "image", "pull", cfg.image); err != nil {
			return err
		}
	}

	prefix := fmt.Sprintf("iwato-spike-%d", time.Now().Unix()%100000)
	var createdContainers, createdVolumes []string
	defer func() {
		for _, c := range slices.Backward(createdContainers) {
			_, _ = eng.run(context.Background(), nil, "container", "remove", "--force", c)
		}
		for _, v := range slices.Backward(createdVolumes) {
			_, _ = eng.run(context.Background(), nil, "volume", "remove", "--force", v)
		}
	}()
	trackCtr := func(name string) string {
		createdContainers = append(createdContainers, name)
		return name
	}
	trackVol := func(name string) string {
		createdVolumes = append(createdVolumes, name)
		return name
	}

	binTar, err := singleFileTar("iwato-spike", 0o755, linuxBinBytes)
	if err != nil {
		return err
	}
	stageBin := func(ctr string) error {
		_, err := eng.run(ctx, binTar, "container", "cp", "-", ctr+":/")
		return err
	}

	var failures []string
	step := func(title string, fn func() error) {
		fmt.Printf("\n== %s\n", title)
		began := time.Now()
		if err := fn(); err != nil {
			fmt.Printf("[FAIL] %s (%s): %v\n", title, time.Since(began).Round(time.Millisecond), err)
			failures = append(failures, title+": "+err.Error())
			return
		}
		fmt.Printf("[PASS] %s (%s)\n", title, time.Since(began).Round(time.Millisecond))
	}

	vol := trackVol(prefix + "-channel")
	if _, err := eng.run(ctx, nil, "volume", "create", vol); err != nil {
		return err
	}

	netd1 := trackCtr(prefix + "-netd1")
	netd2 := trackCtr(prefix + "-netd2")
	work := trackCtr(prefix + "-work")

	step("1. Shared readonly Unix socket, bulk transfer & relative-symlink rollover", func() error {
		for i, name := range []string{netd1, netd2} {
			gen := strconv.Itoa(i + 1)
			if _, err := eng.run(ctx, nil, "container", "create", "--name", name, "--user", "1000:1000",
				"--network", "none", "--mount", "type=volume,source="+vol+",target=/channel",
				"--entrypoint", "/iwato-spike", cfg.image, "netd", "-dir", "/channel", "-gen", gen); err != nil {
				return err
			}
			if err := stageBin(name); err != nil {
				return err
			}
		}
		// Workload gets /channel readonly and --network none.
		if _, err := eng.run(ctx, nil, "container", "create", "--name", work, "--user", "1000:1000",
			"--network", "none", "--mount", "type=volume,source="+vol+",target=/channel,readonly",
			"--entrypoint", "/bin/sh", cfg.image, "-c", "trap 'exit 0' TERM INT; while :; do sleep 3600; done"); err != nil {
			return err
		}
		if err := stageBin(work); err != nil {
			return err
		}
		// Seed /channel ownership for UID 1000 via a one-shot root exec after netd1 starts, or init container.
		initCtr := trackCtr(prefix + "-volinit")
		if _, err := eng.run(ctx, nil, "container", "create", "--name", initCtr, "--user", "0:0",
			"--network", "none", "--mount", "type=volume,source="+vol+",target=/channel",
			"--entrypoint", "/bin/chown", cfg.image, "1000:1000", "/channel"); err != nil {
			return err
		}
		if _, err := eng.run(ctx, nil, "container", "start", initCtr); err != nil {
			return err
		}
		time.Sleep(300 * time.Millisecond)

		if _, err := eng.run(ctx, nil, "container", "start", netd1); err != nil {
			return err
		}
		if _, err := eng.run(ctx, nil, "container", "start", work); err != nil {
			return err
		}
		if err := waitPing(ctx, eng, work, "gen=1", 10*time.Second); err != nil {
			return err
		}

		// Verify readonly enforcement, --network none, bulk transfer, and 200 reconnects.
		out, err := eng.run(ctx, nil, "container", "exec", work, "/iwato-spike", "sock-client",
			"-sock", "/channel/current.sock", "-ro-dir", "/channel",
			"-transfer-mib", strconv.Itoa(cfg.transferMiB), "-reconnects", "200")
		if err != nil {
			return err
		}
		fmt.Printf("   %s\n", strings.TrimSpace(string(out)))

		// Start slow in-flight stream on gen=1, roll over to netd2 (gen=2), stop netd1, and confirm both succeed.
		var slowOut []byte
		var slowErr error
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			slowOut, slowErr = eng.run(ctx, nil, "container", "exec", work, "/iwato-spike", "sock-client",
				"-sock", "/channel/current.sock", "-transfer-mib", "16", "-chunk-delay-ms", "60", "-want-gen", "1")
		}()
		time.Sleep(300 * time.Millisecond)

		if _, err := eng.run(ctx, nil, "container", "start", netd2); err != nil {
			return err
		}
		if err := waitPing(ctx, eng, work, "gen=2", 5*time.Second); err != nil {
			return err
		}
		wg.Wait()
		if slowErr != nil {
			return fmt.Errorf("in-flight stream on draining gen=1 failed: %w", slowErr)
		}
		fmt.Printf("   draining gen=1 completed: %s\n", strings.TrimSpace(string(slowOut)))

		if _, err := eng.run(ctx, nil, "container", "stop", "--time", "2", netd1); err != nil {
			return err
		}
		// Ensure closing netd1 did NOT unlink current.sock or netd-2.sock.
		return waitPing(ctx, eng, work, "gen=2", 2*time.Second)
	})

	step("2. Bidirectional container exec -i binary framing & latency under load", func() error {
		pipe, err := eng.startExecPipe(ctx, work, "1000:1000", "/iwato-spike", "stdio-echo")
		if err != nil {
			return err
		}
		// Full 0x00..0xFF + CRLF payload integrity check and 100 RTT samples.
		payload := make([]byte, 4096)
		for i := range payload {
			payload[i] = byte(i)
		}
		if _, err := rand.Read(payload[256:]); err != nil {
			return err
		}
		rtts := make([]time.Duration, 100)
		buf := make([]byte, len(payload))
		var hdr [4]byte
		for i := range rtts {
			t0 := time.Now()
			binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
			if _, err := pipe.stdin.Write(hdr[:]); err != nil {
				return err
			}
			if _, err := pipe.stdin.Write(payload); err != nil {
				return err
			}
			if _, err := io.ReadFull(pipe.stdout, hdr[:]); err != nil {
				return err
			}
			if int(binary.BigEndian.Uint32(hdr[:])) != len(payload) {
				return errors.New("frame length mismatch on exec -i pipe")
			}
			if _, err := io.ReadFull(pipe.stdout, buf); err != nil {
				return err
			}
			for j, b := range buf {
				if b != (payload[j] ^ 0x5a) {
					return fmt.Errorf("byte corruption at offset %d", j)
				}
			}
			rtts[i] = time.Since(t0)
		}
		if err := pipe.stdin.Close(); err != nil {
			return err
		}
		if n, err := pipe.stdout.Read(hdr[:]); n != 0 || !errors.Is(err, io.EOF) {
			return fmt.Errorf("expected clean EOF after stdin close, got n=%d err=%v", n, err)
		}
		if err := pipe.wait(); err != nil {
			return err
		}
		slices.Sort(rtts)
		fmt.Printf("   100 binary 4KiB round-trips: median=%s p95=%s\n",
			rtts[len(rtts)/2].Round(10*time.Microsecond), rtts[len(rtts)*95/100].Round(10*time.Microsecond))
		return nil
	})

	step(fmt.Sprintf("3. Shared UID 1000 inotify pool across %d concurrent containers", cfg.containers), func() error {
		pipes := make([]*execPipe, 0, cfg.containers)
		defer func() {
			for _, p := range pipes {
				_ = p.stdin.Close()
				_ = p.cmd.Wait()
			}
		}()
		total := 0
		perCtr := make([]int, 0, cfg.containers)
		for i := range cfg.containers {
			name := trackCtr(fmt.Sprintf("%s-ino-%d", prefix, i))
			if _, err := eng.run(ctx, nil, "container", "create", "--name", name, "--user", "1000:1000",
				"--network", "none", "--entrypoint", "/bin/sh", cfg.image, "-c", "trap 'exit 0' TERM INT; sleep 3600"); err != nil {
				return err
			}
			if err := stageBin(name); err != nil {
				return err
			}
			if _, err := eng.run(ctx, nil, "container", "start", name); err != nil {
				return err
			}
			p, err := eng.startExecPipe(ctx, name, "1000:1000", "/iwato-spike", "inotify-hold", "-max", "64")
			if err != nil {
				return err
			}
			pipes = append(pipes, p)
			line, err := readLine(p.stdout)
			if err != nil {
				return fmt.Errorf("container %d: %w", i, err)
			}
			n := parseOpened(line)
			total += n
			perCtr = append(perCtr, n)
		}
		fmt.Printf("   opened per container (cap 64 each): %v (simultaneous total=%d)\n", perCtr, total)
		if perCtr[len(perCtr)-1] == 0 {
			fmt.Println("   NOTE: later containers hit 0 available inotify instances -> UID 1000 pool is shared & capped!")
		}
		return nil
	})

	step("4. Boundary init: 0.0.0.0:80/443 getsockname() dispatch, privilege drop, Landlock & static seccomp", func() error {
		bctr := trackCtr(prefix + "-boundary")
		if _, err := eng.run(ctx, nil, "container", "create", "--name", bctr, "--user", "0:0",
			"--network", "none", "--entrypoint", "/iwato-spike", cfg.image, "boundary-init"); err != nil {
			return err
		}
		if err := stageBin(bctr); err != nil {
			return err
		}
		if _, err := eng.run(ctx, nil, "container", "start", bctr); err != nil {
			return err
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			out, _ := eng.run(ctx, nil, "container", "logs", bctr)
			s := strings.TrimSpace(string(out))
			if strings.Contains(s, "BOUNDARY-OK") {
				fmt.Printf("   %s\n", strings.ReplaceAll(s, "\n", " | "))
				return nil
			}
			if strings.Contains(s, "BOUNDARY-FAIL") {
				return errors.New(s)
			}
			time.Sleep(150 * time.Millisecond)
		}
		out, _ := eng.run(ctx, nil, "container", "logs", bctr)
		return fmt.Errorf("timed out waiting for boundary-init: %s", strings.TrimSpace(string(out)))
	})

	step("5. Sandbox create & warm-restart latency to first socket handshake", func() error {
		const rounds = 5
		warm := make([]time.Duration, rounds)
		for i := range rounds {
			if _, err := eng.run(ctx, nil, "container", "stop", "--time", "1", work); err != nil {
				return err
			}
			t0 := time.Now()
			if _, err := eng.run(ctx, nil, "container", "start", work); err != nil {
				return err
			}
			if err := waitPing(ctx, eng, work, "gen=2", 10*time.Second); err != nil {
				return err
			}
			warm[i] = time.Since(t0)
		}
		tCreate0 := time.Now()
		fresh := trackCtr(prefix + "-fresh")
		if _, err := eng.run(ctx, nil, "container", "create", "--name", fresh, "--user", "1000:1000",
			"--network", "none", "--mount", "type=volume,source="+vol+",target=/channel,readonly",
			"--entrypoint", "/bin/sh", cfg.image, "-c", "trap 'exit 0' TERM INT; sleep 3600"); err != nil {
			return err
		}
		if err := stageBin(fresh); err != nil {
			return err
		}
		if _, err := eng.run(ctx, nil, "container", "start", fresh); err != nil {
			return err
		}
		if err := waitPing(ctx, eng, fresh, "gen=2", 10*time.Second); err != nil {
			return err
		}
		freshDur := time.Since(tCreate0)
		slices.Sort(warm)
		fmt.Printf("   warm start->socket-ready (%d rounds): median=%s p95=%s | fresh create+stage+start=%s\n",
			rounds, warm[len(warm)/2].Round(time.Millisecond), warm[len(warm)-1].Round(time.Millisecond), freshDur.Round(time.Millisecond))
		return nil
	})

	if len(failures) > 0 {
		return fmt.Errorf("%d check(s) failed:\n  - %s", len(failures), strings.Join(failures, "\n  - "))
	}
	fmt.Println("\nALL PHASE 0 CHECKS PASSED.")
	return nil
}

func waitPing(ctx context.Context, eng engineCLI, ctr, want string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		out, err := eng.run(ctx, nil, "container", "exec", ctr, "/iwato-spike", "sock-client", "-sock", "/channel/current.sock", "-ping-only")
		if err == nil && strings.TrimSpace(string(out)) == want {
			return nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("got %q, want %q", strings.TrimSpace(string(out)), want)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("socket ping timeout: %w", lastErr)
}

func loadOrBuildLinuxBinary(path string) ([]byte, func(), error) {
	noop := func() {}
	if path != "" {
		b, err := os.ReadFile(path)
		return b, noop, err
	}
	if runtime.GOOS == "linux" {
		exe, err := os.Executable()
		if err == nil {
			b, err := os.ReadFile(exe)
			if err == nil {
				return b, noop, nil
			}
		}
	}
	tmp, err := os.CreateTemp("", "wslc-spike-linux-*")
	if err != nil {
		return nil, noop, err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	cleanup := func() { _ = os.Remove(tmpPath) }

	cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", tmpPath, "./cmd/wslc-spike")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+runtime.GOARCH)
	out, err := cmd.CombinedOutput()
	if err != nil {
		cleanup()
		return nil, noop, fmt.Errorf("cross-compile linux helper: %w: %s", err, strings.TrimSpace(string(out)))
	}
	b, err := os.ReadFile(tmpPath)
	if err != nil {
		cleanup()
		return nil, noop, err
	}
	return b, cleanup, nil
}

func singleFileTar(name string, mode int64, data []byte) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     mode,
		Size:     int64(len(data)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(data); err != nil {
		return nil, err
	}
	return buf.Bytes(), tw.Close()
}

func readLine(r io.Reader) (string, error) {
	var b []byte
	var one [1]byte
	for len(b) < 4096 {
		n, err := r.Read(one[:])
		if n > 0 {
			if one[0] == '\n' {
				return strings.TrimSpace(string(b)), nil
			}
			b = append(b, one[0])
		}
		if err != nil {
			if len(b) > 0 {
				return strings.TrimSpace(string(b)), nil
			}
			return "", err
		}
	}
	return strings.TrimSpace(string(b)), nil
}

func parseOpened(line string) int {
	for f := range strings.FieldsSeq(line) {
		if v, ok := strings.CutPrefix(f, "opened="); ok {
			n, _ := strconv.Atoi(v)
			return n
		}
	}
	return 0
}
