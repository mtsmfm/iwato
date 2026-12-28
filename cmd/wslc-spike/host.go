package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	engine        string
	linuxBin      string
	image         string
	transferMiB   int
	containers    int
	pauseForSleep bool
	only          string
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

func (e engineCLI) logs(ctx context.Context, ctr string) string {
	a := e.args([]string{"container", "logs", ctr})
	cmd := exec.CommandContext(ctx, e.exe, a...)
	proc.Hide(cmd)
	out, _ := cmd.CombinedOutput()
	return strings.TrimSpace(string(out))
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
	fs.IntVar(&cfg.containers, "containers", 10, "concurrent containers for UID 1000 inotify & exec load test")
	fs.BoolVar(&cfg.pauseForSleep, "pause-for-sleep", false, "pause with 50 open exec -i pipes so you can test Windows sleep/wake")
	fs.StringVar(&cfg.only, "only", "", "optional comma-separated step numbers to run (e.g. 7,8)")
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

	installerTar, err := singleFileTar("iwato-installer", 0o755, linuxBinBytes)
	if err != nil {
		return err
	}

	runtimeVol := trackVol(prefix + "-runtime")
	if _, err := eng.run(ctx, nil, "volume", "create", runtimeVol); err != nil {
		return err
	}
	channelVol := trackVol(prefix + "-channel")
	if _, err := eng.run(ctx, nil, "volume", "create", channelVol); err != nil {
		return err
	}

	installSeq := 0
	runInstaller := func(initChannel bool, extraArgs ...string) (string, error) {
		installSeq++
		name := fmt.Sprintf("%s-installer-%d", prefix, installSeq)
		createArgs := []string{
			"container", "create", "--name", name, "--user", "0:0",
			"--network", "none", "--workdir", "/", "--no-healthcheck",
			"--mount", "type=volume,source=" + runtimeVol + ",target=/.iwato",
		}
		if initChannel {
			createArgs = append(createArgs, "--mount", "type=volume,source="+channelVol+",target=/channel")
		}
		createArgs = append(createArgs, "--entrypoint", "/iwato-installer", cfg.image)
		createArgs = append(createArgs, extraArgs...)
		if _, err := eng.run(ctx, nil, createArgs...); err != nil {
			return "", err
		}
		defer func() {
			_, _ = eng.run(context.Background(), nil, "container", "remove", "--force", name)
		}()
		if _, err := eng.run(ctx, installerTar, "container", "cp", "-", name+":/"); err != nil {
			return "", err
		}
		if _, err := eng.run(ctx, nil, "container", "start", name); err != nil {
			return "", err
		}
		code, err := waitContainerExit(ctx, eng, name, 15*time.Second)
		logs := eng.logs(ctx, name)
		if err != nil {
			return logs, err
		}
		if code != 0 {
			return logs, fmt.Errorf("installer exited %d: %s", code, logs)
		}
		return logs, nil
	}

	type sandboxSpec struct {
		image       string
		uid         int
		withChannel bool
		homeVol     string
		gpusAll     bool
		shmSize     string
		injectCA    bool
	}
	createSandboxWith := func(name string, sp sandboxSpec) error {
		img := sp.image
		if img == "" {
			img = cfg.image
		}
		a := []string{
			"container", "create", "--name", name,
			"--user", "0:0", "--workdir", "/", "--network", "none",
			"--no-healthcheck", "--stop-signal", "SIGTERM",
		}
		if sp.shmSize != "" {
			a = append(a, "--shm-size", sp.shmSize)
		}
		if sp.gpusAll {
			a = append(a, "--gpus", "all")
		}
		a = append(a, "--mount", "type=volume,source="+runtimeVol+",target=/.iwato,readonly")
		if sp.withChannel {
			a = append(a, "--mount", "type=volume,source="+channelVol+",target=/channel,readonly")
		}
		if sp.homeVol != "" {
			a = append(a, "--mount", "type=volume,source="+sp.homeVol+",target=/home/dev")
		}
		a = append(a, "--entrypoint", "/.iwato/current/iwato-init", img, "sandbox-init")
		if sp.uid > 0 {
			a = append(a, "-uid", strconv.Itoa(sp.uid))
		}
		if sp.injectCA {
			a = append(a, "-inject-ca")
		}
		_, err := eng.run(ctx, nil, a...)
		return err
	}
	createSandbox := func(name string, withChannel bool) error {
		return createSandboxWith(name, sandboxSpec{withChannel: withChannel})
	}

	netdUser := fmt.Sprintf("%d:%d", netdUID, netdGID)
	relayUser := fmt.Sprintf("%d:%d", relayUID, relayGID)
	bridgeUser := fmt.Sprintf("%d:%d", bridgeUID, bridgeGID)
	devUser := fmt.Sprintf("%d:%d", devUID, devGID)

	onlySet := map[string]bool{}
	if cfg.only != "" {
		for tok := range strings.SplitSeq(cfg.only, ",") {
			tok = strings.TrimSpace(tok)
			if tok != "" {
				onlySet[tok] = true
			}
		}
	}

	var failures []string
	step := func(title string, fn func() error) {
		num, _, _ := strings.Cut(title, ".")
		if len(onlySet) > 0 && !onlySet[strings.TrimSpace(num)] {
			return
		}
		fmt.Printf("\n== %s\n", title)
		began := time.Now()
		if err := fn(); err != nil {
			fmt.Printf("[FAIL] %s (%s): %v\n", title, time.Since(began).Round(time.Millisecond), err)
			failures = append(failures, title+": "+err.Error())
			return
		}
		fmt.Printf("[PASS] %s (%s)\n", title, time.Since(began).Round(time.Millisecond))
	}

	if len(onlySet) > 0 && !onlySet["1"] {
		if _, err := runInstaller(true, "runtime-install", "-dir", "/.iwato", "-build", "v2", "-channel-init", "/channel"); err != nil {
			return err
		}
	}

	rtA := trackCtr(prefix + "-sb-a")
	rtB := trackCtr(prefix + "-sb-b")

	step("1. /.iwato readonly volume --entrypoint, /run/iwato/init pinning, v1->v2 stop/start upgrade & SIGTERM pipe", func() error {
		if _, err := runInstaller(true, "runtime-install", "-dir", "/.iwato", "-build", "v1", "-channel-init", "/channel"); err != nil {
			return err
		}
		for _, c := range []string{rtA, rtB} {
			if err := createSandbox(c, true); err != nil {
				return err
			}
			if _, err := eng.run(ctx, nil, "container", "start", c); err != nil {
				return err
			}
		}
		if err := waitBridgeBuild(ctx, eng, rtA, bridgeUser, "v1", 10*time.Second); err != nil {
			return fmt.Errorf("sb-a v1 boot: %w (logs: %s)", err, eng.logs(ctx, rtA))
		}
		if err := waitBridgeBuild(ctx, eng, rtB, bridgeUser, "v1", 10*time.Second); err != nil {
			return fmt.Errorf("sb-b v1 boot: %w (logs: %s)", err, eng.logs(ctx, rtB))
		}

		// Install v2 while both sb-a and sb-b are running.
		if _, err := runInstaller(false, "runtime-install", "-dir", "/.iwato", "-build", "v2"); err != nil {
			return err
		}
		// Running sandboxes must stay pinned to v1 via /run/iwato/init without version mixing.
		if err := waitBridgeBuild(ctx, eng, rtA, bridgeUser, "v1", 2*time.Second); err != nil {
			return fmt.Errorf("sb-a drifted after v2 install: %w", err)
		}
		if err := waitBridgeBuild(ctx, eng, rtB, bridgeUser, "v1", 2*time.Second); err != nil {
			return fmt.Errorf("sb-b drifted after v2 install: %w", err)
		}
		// Active-ref GC while sb-a is on v1 must NOT prune v1.
		gcOut1, err := runInstaller(false, "runtime-gc", "-dir", "/.iwato", "-active", "v1")
		if err != nil {
			return err
		}
		if strings.Contains(gcOut1, "removed=v1") {
			return fmt.Errorf("GC removed active v1: %s", gcOut1)
		}

		// Stop/start ONLY sb-b (same container, no Recreate): verifies fast SIGTERM via CLOEXEC control pipe (exit 0) and upgrade to v2.
		tStop := time.Now()
		if _, err := eng.run(ctx, nil, "container", "stop", "--time", "10", rtB); err != nil {
			return err
		}
		stopDur := time.Since(tStop)
		exitCode, err := waitContainerExit(ctx, eng, rtB, 2*time.Second)
		if err != nil {
			return err
		}
		if exitCode != 0 || stopDur > 5*time.Second {
			return fmt.Errorf("SIGTERM control-pipe shutdown exit=%d dur=%s (logs: %s)", exitCode, stopDur, eng.logs(ctx, rtB))
		}
		if _, err := eng.run(ctx, nil, "container", "start", rtB); err != nil {
			return err
		}
		if err := waitBridgeBuild(ctx, eng, rtB, bridgeUser, "v2", 10*time.Second); err != nil {
			return fmt.Errorf("sb-b did not upgrade to v2 on stop/start: %w (logs: %s)", err, eng.logs(ctx, rtB))
		}
		// sb-a must STILL be pinned to v1 while sb-b runs v2.
		if err := waitBridgeBuild(ctx, eng, rtA, bridgeUser, "v1", 2*time.Second); err != nil {
			return fmt.Errorf("sb-a lost v1 while sb-b upgraded: %w", err)
		}

		// Upgrade sb-a via stop/start, then verify GC cleanly prunes v1.
		if _, err := eng.run(ctx, nil, "container", "stop", "--time", "10", rtA); err != nil {
			return err
		}
		if _, err := eng.run(ctx, nil, "container", "start", rtA); err != nil {
			return err
		}
		if err := waitBridgeBuild(ctx, eng, rtA, bridgeUser, "v2", 10*time.Second); err != nil {
			return err
		}
		gcOut2, err := runInstaller(false, "runtime-gc", "-dir", "/.iwato", "-active", "v2")
		if err != nil {
			return err
		}
		if !strings.Contains(gcOut2, "removed=v1") {
			return fmt.Errorf("expected GC to prune unreferenced v1, got %q", gcOut2)
		}
		fmt.Printf("   SIGTERM stop=%s (exit=0), stop/start upgraded v1->v2 without Recreate, %s\n",
			stopDur.Round(time.Millisecond), gcOut2)
		return nil
	})

	netd1 := trackCtr(prefix + "-netd1")
	netd2 := trackCtr(prefix + "-netd2")

	step("2. 3-UID /channel (2710 64640:64641) readonly socket, bulk stream, rollover & DAC lockout", func() error {
		// Note: in production iwato-netd carries its own binary in its image and never mounts /.iwato.
		// For the single-binary spike harness we copy the helper into netd1/netd2 so netd also leaves /.iwato unmounted.
		for i, name := range []string{netd1, netd2} {
			gen := strconv.Itoa(i + 1)
			if _, err := eng.run(ctx, nil, "container", "create", "--name", name, "--user", netdUser,
				"--network", "none", "--no-healthcheck",
				"--mount", "type=volume,source="+channelVol+",target=/channel",
				"--entrypoint", "/iwato-installer", cfg.image, "netd", "-dir", "/channel", "-gen", gen); err != nil {
				return err
			}
			if _, err := eng.run(ctx, installerTar, "container", "cp", "-", name+":/"); err != nil {
				return err
			}
		}
		if _, err := eng.run(ctx, nil, "container", "start", netd1); err != nil {
			return err
		}
		if err := waitChannelPing(ctx, eng, rtA, relayUser, "gen=1", 10*time.Second); err != nil {
			return err
		}

		// Workload dev (1000) and bridge (64642) MUST be blocked from /channel; dev (1000) MUST be blocked from termd.sock.
		for _, deniedUser := range []string{devUser, bridgeUser} {
			if _, err := eng.run(ctx, nil, "container", "exec", "--user", deniedUser, rtA,
				"/run/iwato/init", "sock-client", "-sock", "/channel/current.sock", "-ping-only"); err == nil {
				return fmt.Errorf("user %s unexpectedly reached /channel/current.sock", deniedUser)
			}
		}
		if _, err := eng.run(ctx, []byte("hello\n"), "container", "exec", "--interactive", "--user", devUser, rtA,
			"/run/iwato/init", "bridge"); err == nil {
			return errors.New("workload dev UID 1000 unexpectedly connected to pre-bound /run/iwato/termd.sock")
		}

		// Verify readonly enforcement, --network none, bulk transfer, and 200 reconnects as relay (64641).
		out, err := eng.run(ctx, nil, "container", "exec", "--user", relayUser, rtA,
			"/run/iwato/init", "sock-client",
			"-sock", "/channel/current.sock", "-ro-dir", "/channel",
			"-transfer-mib", strconv.Itoa(cfg.transferMiB), "-reconnects", "200")
		if err != nil {
			return err
		}
		fmt.Printf("   %s (dev/bridge /channel & termd.sock lockout verified)\n", strings.TrimSpace(string(out)))

		// Start slow in-flight stream on gen=1, roll over to netd2 (gen=2), stop netd1, and confirm both succeed.
		var slowOut []byte
		var slowErr error
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			slowOut, slowErr = eng.run(ctx, nil, "container", "exec", "--user", relayUser, rtA,
				"/run/iwato/init", "sock-client",
				"-sock", "/channel/current.sock", "-transfer-mib", "16", "-chunk-delay-ms", "60", "-want-gen", "1")
		}()
		time.Sleep(300 * time.Millisecond)

		if _, err := eng.run(ctx, nil, "container", "start", netd2); err != nil {
			return err
		}
		if err := waitChannelPing(ctx, eng, rtA, relayUser, "gen=2", 5*time.Second); err != nil {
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
		return waitChannelPing(ctx, eng, rtA, relayUser, "gen=2", 2*time.Second)
	})

	step("3. Production boundary: Landlock (Write-allowlist + REFER + /proc ro), seccomp, PID 1 relay threads & exec non-inheritance", func() error {
		// Prove raw container exec does NOT inherit termd's Landlock/seccomp, while bridge->termd DOES enforce them.
		rawOut, err := eng.run(ctx, nil, "container", "exec", "--user", devUser, rtA, "/run/iwato/init", "probe-exec-env")
		if err != nil {
			return err
		}
		boundOut, err := eng.run(ctx, []byte("verify-boundary\n"), "container", "exec", "--interactive", "--user", bridgeUser, rtA,
			"/run/iwato/init", "bridge")
		if err != nil {
			return err
		}
		s := strings.TrimSpace(string(boundOut))
		if !strings.HasPrefix(s, "BOUNDARY-OK ") {
			return fmt.Errorf("boundary check failed: %s", s)
		}
		logs := eng.logs(ctx, rtA)
		var relayLine string
		for line := range strings.SplitSeq(logs, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "RELAY-READY ") {
				relayLine = strings.TrimSpace(line)
			}
		}
		if relayLine == "" {
			return fmt.Errorf("missing RELAY-READY thread verification in PID 1 logs: %s", logs)
		}
		fmt.Printf("   %s\n   raw-exec=(%s) | termd=(%s)\n", relayLine, strings.TrimSpace(string(rawOut)), s)
		return nil
	})

	step("4. Bidirectional exec -i bridge binary framing (ready handshake) & RTT", func() error {
		pipe, err := startBridgeEchoPipe(ctx, eng, rtA, bridgeUser)
		if err != nil {
			return err
		}
		payload := make([]byte, 4096)
		for i := range payload {
			payload[i] = byte(i)
		}
		if _, err := rand.Read(payload[256:]); err != nil {
			return err
		}
		rtts := make([]time.Duration, 100)
		for i := range rtts {
			t0 := time.Now()
			if err := roundTripEchoFrame(pipe, payload); err != nil {
				return err
			}
			rtts[i] = time.Since(t0)
		}
		if err := closeBridgeEchoPipe(pipe); err != nil {
			return err
		}
		slices.Sort(rtts)
		fmt.Printf("   100 binary 4KiB round-trips via bridge->termd.sock: median=%s p95=%s\n",
			rtts[len(rtts)/2].Round(10*time.Microsecond), rtts[len(rtts)*95/100].Round(10*time.Microsecond))
		return nil
	})

	step(fmt.Sprintf("5. Shared UID 1000 inotify pool & %d concurrent resident exec -i bridge pipes across %d sandboxes", cfg.containers*4, cfg.containers), func() error {
		sandboxes := make([]string, 0, cfg.containers)
		for i := range cfg.containers {
			name := trackCtr(fmt.Sprintf("%s-pool-%d", prefix, i))
			if err := createSandbox(name, false); err != nil {
				return err
			}
			if _, err := eng.run(ctx, nil, "container", "start", name); err != nil {
				return err
			}
			sandboxes = append(sandboxes, name)
		}
		for _, name := range sandboxes {
			if err := waitBridgeBuild(ctx, eng, name, bridgeUser, "v2", 10*time.Second); err != nil {
				return fmt.Errorf("%s boot: %w", name, err)
			}
		}

		memBefore := sampleHostEngineMemory(cfg.engine)

		// 5a: Hold up to 64 inotify instances simultaneously inside each sandbox's termd workload boundary.
		inoPipes := make([]*execPipe, 0, len(sandboxes))
		defer func() {
			for _, p := range inoPipes {
				_ = p.stdin.Close()
				_ = p.cmd.Wait()
			}
		}()
		totalIno := 0
		perCtr := make([]int, 0, len(sandboxes))
		for i, name := range sandboxes {
			p, err := eng.startExecPipe(ctx, name, bridgeUser, "/run/iwato/init", "bridge")
			if err != nil {
				return err
			}
			inoPipes = append(inoPipes, p)
			if _, err := io.WriteString(p.stdin, "inotify-hold 64\n"); err != nil {
				return err
			}
			line, err := readLine(p.stdout)
			if err != nil {
				return fmt.Errorf("sandbox %d inotify: %w", i, err)
			}
			n := parseOpened(line)
			totalIno += n
			perCtr = append(perCtr, n)
		}
		fmt.Printf("   inotify per sandbox (cap 64 each): %v (simultaneous total=%d)\n", perCtr, totalIno)
		if perCtr[len(perCtr)-1] == 0 {
			fmt.Println("   NOTE: later sandboxes hit 0 available inotify instances -> UID 1000 pool is shared & capped!")
		}

		// 5b: Open 4 concurrent bridge echo pipes per sandbox (3 terminals + 1 ingress mux) and drive all concurrently.
		const pipesPerSandbox = 4
		echoPipes := make([]*execPipe, 0, len(sandboxes)*pipesPerSandbox)
		defer func() {
			for _, p := range echoPipes {
				_ = p.stdin.Close()
				_ = p.cmd.Wait()
			}
		}()
		tOpen := time.Now()
		for _, name := range sandboxes {
			for range pipesPerSandbox {
				p, err := startBridgeEchoPipe(ctx, eng, name, bridgeUser)
				if err != nil {
					return err
				}
				echoPipes = append(echoPipes, p)
			}
		}
		openDur := time.Since(tOpen)

		payload := bytes.Repeat([]byte{0x00, 0x0a, 0x0d, 0xff, 0x42, 0x99, 0x17, 0xe3}, 512) // 4 KiB
		errCh := make(chan error, len(echoPipes))
		tFanout := time.Now()
		var wg sync.WaitGroup
		for idx, p := range echoPipes {
			wg.Add(1)
			go func(i int, pipe *execPipe) {
				defer wg.Done()
				for range 10 {
					if err := roundTripEchoFrame(pipe, payload); err != nil {
						errCh <- fmt.Errorf("pipe %d: %w", i, err)
						return
					}
				}
			}(idx, p)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			return err
		}
		fanoutDur := time.Since(tFanout)

		totalPipes := len(sandboxes) * (pipesPerSandbox + 1)
		memDuring := sampleHostEngineMemory(cfg.engine)
		if memBefore.ok && memDuring.ok {
			dCount := memDuring.count - memBefore.count
			dWSMiB := float64(memDuring.wsBytes-memBefore.wsBytes) / (1 << 20)
			dPrivMiB := float64(memDuring.privBytes-memBefore.privBytes) / (1 << 20)
			perPipeWS := dWSMiB / float64(max(totalPipes, 1))
			perPipePriv := dPrivMiB / float64(max(totalPipes, 1))
			fmt.Printf("   host %s memory with %d resident exec pipes: procs=%d->%d (+%d), WorkingSet=%.1f->%.1f MiB (+%.1f MiB, ~%.2f MiB/pipe), Private=%.1f->%.1f MiB (+%.1f MiB, ~%.2f MiB/pipe)\n",
				memDuring.procName, totalPipes, memBefore.count, memDuring.count, dCount,
				float64(memBefore.wsBytes)/(1<<20), float64(memDuring.wsBytes)/(1<<20), dWSMiB, perPipeWS,
				float64(memBefore.privBytes)/(1<<20), float64(memDuring.privBytes)/(1<<20), dPrivMiB, perPipePriv)
		}

		if cfg.pauseForSleep {
			fmt.Print("   [PAUSE-FOR-SLEEP] Put Windows to sleep now, wake it up, then press Enter to test all open pipes...")
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
			errCh2 := make(chan error, len(echoPipes))
			var wg2 sync.WaitGroup
			for idx, p := range echoPipes {
				wg2.Add(1)
				go func(i int, pipe *execPipe) {
					defer wg2.Done()
					if err := roundTripEchoFrame(pipe, payload); err != nil {
						errCh2 <- fmt.Errorf("after sleep pipe %d: %w", i, err)
					}
				}(idx, p)
			}
			wg2.Wait()
			close(errCh2)
			for err := range errCh2 {
				return err
			}
			fmt.Println("   [PAUSE-FOR-SLEEP] All 40 open exec -i pipes survived sleep/wake!")
		}

		for _, p := range echoPipes {
			if err := closeBridgeEchoPipe(p); err != nil {
				return err
			}
		}
		echoPipes = nil
		// Clean up the 10 pool containers before Step 7 creates 10 more.
		for _, p := range inoPipes {
			_ = p.stdin.Close()
			_ = p.cmd.Wait()
		}
		inoPipes = nil
		for _, name := range sandboxes {
			_, _ = eng.run(ctx, nil, "container", "remove", "--force", name)
		}
		fmt.Printf("   %d simultaneous exec -i bridge pipes (+%d inotify pipes = %d resident execs): open=%s, 10x4KiB concurrent fan-out=%s\n",
			len(sandboxes)*pipesPerSandbox, len(sandboxes), totalPipes,
			openDur.Round(time.Millisecond), fanoutDur.Round(time.Millisecond))
		return nil
	})

	step("6. Native sandbox create & warm-restart latency (zero container-cp staging)", func() error {
		const rounds = 5
		warm := make([]time.Duration, rounds)
		for i := range rounds {
			if _, err := eng.run(ctx, nil, "container", "stop", "--time", "5", rtA); err != nil {
				return err
			}
			t0 := time.Now()
			if _, err := eng.run(ctx, nil, "container", "start", rtA); err != nil {
				return err
			}
			if err := waitBridgeBuild(ctx, eng, rtA, bridgeUser, "v2", 10*time.Second); err != nil {
				return err
			}
			warm[i] = time.Since(t0)
		}
		tCreate0 := time.Now()
		fresh := trackCtr(prefix + "-fresh")
		if err := createSandbox(fresh, true); err != nil {
			return err
		}
		if _, err := eng.run(ctx, nil, "container", "start", fresh); err != nil {
			return err
		}
		if err := waitBridgeBuild(ctx, eng, fresh, bridgeUser, "v2", 10*time.Second); err != nil {
			return err
		}
		if err := waitChannelPing(ctx, eng, fresh, relayUser, "gen=2", 5*time.Second); err != nil {
			return err
		}
		freshDur := time.Since(tCreate0)
		slices.Sort(warm)
		fmt.Printf("   warm start->bridge-ready (%d rounds): median=%s p95=%s | fresh create+start (bridge+channel ready)=%s\n",
			rounds, warm[len(warm)/2].Round(time.Millisecond), warm[len(warm)-1].Round(time.Millisecond), freshDur.Round(time.Millisecond))
		return nil
	})

	step(fmt.Sprintf("7. Per-sandbox unique UIDs (10001..%d) inotify scaling (64x%d) & 1TiB VHD home volume", 10000+cfg.containers, cfg.containers), func() error {
		homeVol := trackVol(prefix + "-home-vhd")
		tVol := time.Now()
		volArgs := []string{"volume", "create"}
		volKind := "local"
		if !eng.docker {
			const vhdBytes = int64(1) << 40 // 1 TiB (ADR 0037)
			volArgs = append(volArgs, "--driver", "vhd", "--opt", "SizeBytes="+strconv.FormatInt(vhdBytes, 10))
			volKind = "vhd(1TiB)"
		}
		volArgs = append(volArgs, homeVol)
		if _, err := eng.run(ctx, nil, volArgs...); err != nil {
			return fmt.Errorf("create %s volume: %w", volKind, err)
		}
		volDur := time.Since(tVol)

		uSandboxes := make([]string, 0, cfg.containers)
		defer func() {
			for _, name := range uSandboxes {
				_, _ = eng.run(context.Background(), nil, "container", "remove", "--force", name)
			}
		}()
		for i := range cfg.containers {
			uid := 10001 + i
			name := trackCtr(fmt.Sprintf("%s-uid-%d", prefix, uid))
			hv := ""
			if i == 0 {
				hv = homeVol
			}
			if err := createSandboxWith(name, sandboxSpec{uid: uid, homeVol: hv}); err != nil {
				return err
			}
			if _, err := eng.run(ctx, nil, "container", "start", name); err != nil {
				return err
			}
			uSandboxes = append(uSandboxes, name)
		}
		for _, name := range uSandboxes {
			if err := waitBridgeBuild(ctx, eng, name, bridgeUser, "v2", 10*time.Second); err != nil {
				return fmt.Errorf("%s boot: %w (logs: %s)", name, err, eng.logs(ctx, name))
			}
		}

		// Verify /home/dev VHD volume ownership & /etc/passwd dev mapping inside UID 10001 sandbox.
		homeOut, err := eng.run(ctx, []byte("verify-home\n"), "container", "exec", "--interactive", "--user", bridgeUser, uSandboxes[0],
			"/run/iwato/init", "bridge")
		if err != nil {
			return err
		}
		if !strings.HasPrefix(strings.TrimSpace(string(homeOut)), "HOME-OK ") {
			return fmt.Errorf("VHD home check failed: %s", strings.TrimSpace(string(homeOut)))
		}

		// Hold 64 inotify instances simultaneously across all 10 unique-UID sandboxes.
		inoPipes := make([]*execPipe, 0, len(uSandboxes))
		defer func() {
			for _, p := range inoPipes {
				_ = p.stdin.Close()
				_ = p.cmd.Wait()
			}
		}()
		totalIno := 0
		perCtr := make([]int, 0, len(uSandboxes))
		for i, name := range uSandboxes {
			p, err := eng.startExecPipe(ctx, name, bridgeUser, "/run/iwato/init", "bridge")
			if err != nil {
				return err
			}
			inoPipes = append(inoPipes, p)
			if _, err := io.WriteString(p.stdin, "inotify-hold 64\n"); err != nil {
				return err
			}
			line, err := readLine(p.stdout)
			if err != nil {
				return fmt.Errorf("unique-UID sandbox %d: %w", i, err)
			}
			n := parseOpened(line)
			totalIno += n
			perCtr = append(perCtr, n)
		}
		fmt.Printf("   %s create=%s | %s\n", volKind, volDur.Round(time.Millisecond), strings.TrimSpace(string(homeOut)))
		fmt.Printf("   unique-UID inotify per sandbox (cap 64 each): %v (simultaneous total=%d)\n", perCtr, totalIno)
		wantTotal := cfg.containers * 64
		if totalIno < wantTotal {
			return fmt.Errorf("unique UIDs still hit an inotify ceiling: got %d, want %d (%v)", totalIno, wantTotal, perCtr)
		}
		return nil
	})

	step("8. Workloads broken/unverified under OpenShell: Make 4.3, shim-free Xvfb, 1GiB /dev/shm & --gpus all under /proc-ro Landlock + UID 10001", func() error {
		wctr := trackCtr(prefix + "-workloads")
		gpuEnabled := true
		if err := createSandboxWith(wctr, sandboxSpec{uid: 10001, shmSize: "1g", gpusAll: true}); err != nil {
			gpuEnabled = false
			fmt.Printf("   (--gpus all refused at create, testing without GPU: %v)\n", err)
			if err2 := createSandboxWith(wctr, sandboxSpec{uid: 10001, shmSize: "1g", gpusAll: false}); err2 != nil {
				return err2
			}
		}
		if _, err := eng.run(ctx, nil, "container", "start", wctr); err != nil {
			if gpuEnabled {
				gpuEnabled = false
				fmt.Printf("   (--gpus all refused at start, retrying without GPU: %v)\n", err)
				_, _ = eng.run(ctx, nil, "container", "remove", "--force", wctr)
				if err2 := createSandboxWith(wctr, sandboxSpec{uid: 10001, shmSize: "1g", gpusAll: false}); err2 != nil {
					return err2
				}
				if _, err2 := eng.run(ctx, nil, "container", "start", wctr); err2 != nil {
					return err2
				}
			} else {
				return err
			}
		}
		defer func() {
			_, _ = eng.run(context.Background(), nil, "container", "remove", "--force", wctr)
		}()
		if err := waitBridgeBuild(ctx, eng, wctr, bridgeUser, "v2", 10*time.Second); err != nil {
			return fmt.Errorf("workloads boot: %w (logs: %s)", err, eng.logs(ctx, wctr))
		}
		out, err := eng.run(ctx, []byte("verify-workloads\n"), "container", "exec", "--interactive", "--user", bridgeUser, wctr,
			"/run/iwato/init", "bridge")
		if err != nil {
			return err
		}
		s := strings.TrimSpace(string(out))
		if !strings.HasPrefix(s, "WORKLOADS-OK ") {
			return fmt.Errorf("workloads check failed: %s", s)
		}
		fmt.Printf("   gpus_flag=%v | %s\n", gpuEnabled, s)
		return nil
	})

	step("9. 2-Tier MITM CA (curl + env -i curl), /tmp vs /run stop->start persistence, --no-healthcheck & 3rd-party images (ubuntu:24.04, alpine:3.21)", func() error {
		cactr := trackCtr(prefix + "-ca-persist")
		if err := createSandboxWith(cactr, sandboxSpec{uid: 10020, injectCA: true}); err != nil {
			return err
		}
		defer func() {
			_, _ = eng.run(context.Background(), nil, "container", "remove", "--force", cactr)
		}()
		hcDisabled, err := inspectNoHealthcheck(ctx, eng, cactr)
		if err != nil {
			return err
		}
		if _, err := eng.run(ctx, nil, "container", "start", cactr); err != nil {
			return err
		}
		if err := waitBridgeBuild(ctx, eng, cactr, bridgeUser, "v2", 10*time.Second); err != nil {
			return fmt.Errorf("ca-persist boot: %w (logs: %s)", err, eng.logs(ctx, cactr))
		}
		caOut, err := eng.run(ctx, []byte("verify-ca-and-mark\n"), "container", "exec", "--interactive", "--user", bridgeUser, cactr,
			"/run/iwato/init", "bridge")
		if err != nil {
			return err
		}
		caStr := strings.TrimSpace(string(caOut))
		if !strings.HasPrefix(caStr, "CA-OK ") {
			return fmt.Errorf("2-tier CA check failed: %s", caStr)
		}

		// Stop and restart the same container to observe /tmp vs /run persistence on WSLc.
		if _, err := eng.run(ctx, nil, "container", "stop", "--time", "5", cactr); err != nil {
			return err
		}
		if _, err := eng.run(ctx, nil, "container", "start", cactr); err != nil {
			return err
		}
		if err := waitBridgeBuild(ctx, eng, cactr, bridgeUser, "v2", 10*time.Second); err != nil {
			return err
		}
		persOut, err := eng.run(ctx, []byte("check-persist-marks\n"), "container", "exec", "--interactive", "--user", bridgeUser, cactr,
			"/run/iwato/init", "bridge")
		if err != nil {
			return err
		}
		fmt.Printf("   no_healthcheck=%v | %s | after stop->start: %s\n", hcDisabled, caStr, strings.TrimSpace(string(persOut)))

		// Test bare 3rd-party images with /.iwato runtime injection + unique UID + 2-tier CA.
		for idx, foreignImg := range []string{"ubuntu:24.04", "alpine:3.21"} {
			if _, err := eng.run(ctx, nil, "image", "inspect", "--format", "json", foreignImg); err != nil {
				fmt.Printf("   pulling %s...\n", foreignImg)
				if _, err := eng.run(ctx, nil, "image", "pull", foreignImg); err != nil {
					return fmt.Errorf("pull %s: %w", foreignImg, err)
				}
			}
			fctr := trackCtr(fmt.Sprintf("%s-foreign-%d", prefix, idx))
			uid := 10021 + idx
			if err := createSandboxWith(fctr, sandboxSpec{image: foreignImg, uid: uid, injectCA: true}); err != nil {
				return fmt.Errorf("create %s: %w", foreignImg, err)
			}
			if _, err := eng.run(ctx, nil, "container", "start", fctr); err != nil {
				return fmt.Errorf("start %s: %w", foreignImg, err)
			}
			if err := waitBridgeBuild(ctx, eng, fctr, bridgeUser, "v2", 10*time.Second); err != nil {
				return fmt.Errorf("%s bridge timeout: %w (logs: %s)", foreignImg, err, eng.logs(ctx, fctr))
			}
			fOut, err := eng.run(ctx, []byte("verify-foreign\n"), "container", "exec", "--interactive", "--user", bridgeUser, fctr,
				"/run/iwato/init", "bridge")
			_, _ = eng.run(ctx, nil, "container", "remove", "--force", fctr)
			if err != nil {
				return fmt.Errorf("%s verify: %w", foreignImg, err)
			}
			fs := strings.TrimSpace(string(fOut))
			if !strings.HasPrefix(fs, "FOREIGN-OK ") {
				return fmt.Errorf("%s failed: %s", foreignImg, fs)
			}
			fmt.Printf("   image=%s -> %s\n", foreignImg, fs)
		}
		return nil
	})

	if len(failures) > 0 {
		return fmt.Errorf("%d check(s) failed:\n  - %s", len(failures), strings.Join(failures, "\n  - "))
	}
	fmt.Println("\nALL PHASE 0 CHECKS PASSED.")
	return nil
}

func startBridgeEchoPipe(ctx context.Context, eng engineCLI, ctr, bridgeUser string) (*execPipe, error) {
	pipe, err := eng.startExecPipe(ctx, ctr, bridgeUser, "/run/iwato/init", "bridge")
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(pipe.stdin, "echo-mode\n"); err != nil {
		_ = pipe.stdin.Close()
		_ = pipe.cmd.Wait()
		return nil, err
	}
	ready, err := readLine(pipe.stdout)
	if err != nil || ready != "READY" {
		_ = pipe.stdin.Close()
		_ = pipe.cmd.Wait()
		return nil, fmt.Errorf("bridge echo-mode handshake got %q err=%v (stderr: %s)", ready, err, pipe.stderr.String())
	}
	return pipe, nil
}

func roundTripEchoFrame(pipe *execPipe, payload []byte) error {
	var hdr [4]byte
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
		return errors.New("frame length mismatch on bridge pipe")
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(pipe.stdout, buf); err != nil {
		return err
	}
	for j, b := range buf {
		if b != (payload[j] ^ 0x5a) {
			return fmt.Errorf("byte corruption at offset %d", j)
		}
	}
	return nil
}

func closeBridgeEchoPipe(pipe *execPipe) error {
	if err := pipe.stdin.Close(); err != nil {
		return err
	}
	var hdr [4]byte
	if n, err := pipe.stdout.Read(hdr[:]); n != 0 || !errors.Is(err, io.EOF) {
		return fmt.Errorf("expected clean EOF after stdin close, got n=%d err=%v", n, err)
	}
	return pipe.wait()
}

func waitBridgeBuild(ctx context.Context, eng engineCLI, ctr, bridgeUser, wantBuild string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	wantPrefix := "build=" + wantBuild + " "
	for time.Now().Before(deadline) {
		out, err := eng.run(ctx, []byte("hello\n"), "container", "exec", "--interactive", "--user", bridgeUser, ctr,
			"/run/iwato/init", "bridge")
		s := strings.TrimSpace(string(out))
		if err == nil && strings.HasPrefix(s, wantPrefix) {
			return nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("got %q, want prefix %q", s, wantPrefix)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("bridge hello timeout: %w", lastErr)
}

func waitChannelPing(ctx context.Context, eng engineCLI, ctr, relayUser, want string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		out, err := eng.run(ctx, nil, "container", "exec", "--user", relayUser, ctr,
			"/run/iwato/init", "sock-client", "-sock", "/channel/current.sock", "-ping-only")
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
	return fmt.Errorf("channel ping timeout: %w", lastErr)
}

func waitContainerExit(ctx context.Context, eng engineCLI, ctr string, timeout time.Duration) (int, error) {
	type inspectItem struct {
		State struct {
			Running  bool `json:"Running"`
			ExitCode int  `json:"ExitCode"`
		} `json:"State"`
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := eng.run(ctx, nil, "container", "inspect", "--format", "json", ctr)
		if err == nil {
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) > 0 && trimmed[0] == '[' {
				var arr []inspectItem
				if json.Unmarshal(trimmed, &arr) == nil && len(arr) > 0 && !arr[0].State.Running {
					return arr[0].State.ExitCode, nil
				}
			} else {
				var item inspectItem
				if json.Unmarshal(trimmed, &item) == nil && !item.State.Running {
					return item.State.ExitCode, nil
				}
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	return -1, fmt.Errorf("timed out waiting for container %s to exit", ctr)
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

type hostProcMem struct {
	ok        bool
	procName  string
	count     int
	wsBytes   int64
	privBytes int64
}

func sampleHostEngineMemory(engineExe string) hostProcMem {
	if runtime.GOOS != "windows" {
		return hostProcMem{}
	}
	base := filepath.Base(engineExe)
	base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	if base == "" {
		base = "wslc"
	}
	script := fmt.Sprintf(`$p = @(Get-Process -Name %q -ErrorAction SilentlyContinue); $ws = ($p | Measure-Object WorkingSet64 -Sum).Sum; $pr = ($p | Measure-Object PrivateMemorySize64 -Sum).Sum; if (-not $ws) { $ws = 0 }; if (-not $pr) { $pr = 0 }; "$($p.Count) $ws $pr"`, base)
	cmd := exec.Command("powershell", "-NoProfile", "-Command", script)
	proc.Hide(cmd)
	out, err := cmd.Output()
	if err != nil {
		return hostProcMem{}
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) != 3 {
		return hostProcMem{}
	}
	cnt, err1 := strconv.Atoi(fields[0])
	ws, err2 := strconv.ParseInt(fields[1], 10, 64)
	pr, err3 := strconv.ParseInt(fields[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return hostProcMem{}
	}
	return hostProcMem{ok: true, procName: base + ".exe", count: cnt, wsBytes: ws, privBytes: pr}
}

func inspectNoHealthcheck(ctx context.Context, eng engineCLI, ctr string) (bool, error) {
	type hcInspect struct {
		Config struct {
			Healthcheck *struct {
				Test []string `json:"Test"`
			} `json:"Healthcheck"`
		} `json:"Config"`
	}
	raw, err := eng.run(ctx, nil, "container", "inspect", "--format", "json", ctr)
	if err != nil {
		return false, err
	}
	trimmed := bytes.TrimSpace(raw)
	var item hcInspect
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var arr []hcInspect
		if err := json.Unmarshal(trimmed, &arr); err != nil || len(arr) == 0 {
			return false, fmt.Errorf("parse inspect: %w", err)
		}
		item = arr[0]
	} else if err := json.Unmarshal(trimmed, &item); err != nil {
		return false, fmt.Errorf("parse inspect: %w", err)
	}
	if item.Config.Healthcheck == nil {
		return true, nil
	}
	return slices.Equal(item.Config.Healthcheck.Test, []string{"NONE"}) || len(item.Config.Healthcheck.Test) == 0, nil
}
