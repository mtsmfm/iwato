//go:build linux

package main

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func runLinux(cmd string, args []string) error {
	switch cmd {
	case "runtime-install":
		return cmdRuntimeInstall(args)
	case "runtime-gc":
		return cmdRuntimeGC(args)
	case "sandbox-init":
		return cmdSandboxInit(args)
	case "sandbox-relay":
		return cmdSandboxRelay(args)
	case "sandbox-termd":
		return cmdSandboxTermdDrop(args)
	case "sandbox-termd-serve":
		return cmdSandboxTermdServe(args)
	case "bridge":
		return cmdBridge(args)
	case "probe-exec-env":
		return cmdProbeExecEnv()
	case "tls-get":
		return cmdTLSGet(args)
	case "netd":
		return cmdNetd(args)
	case "sock-client":
		return cmdSockClient(args)
	case "stdio-echo":
		return stdioEcho(os.Stdin, os.Stdout)
	case "inotify-hold":
		return cmdInotifyHold(args)
	default:
		return fmt.Errorf("unknown subcommand %q", cmd)
	}
}

// installRuntimeVersion writes versions/<buildID>/{iwato-init,build-id,bin/}
// atomically and flips the relative directory symlink current -> versions/<buildID>.
func installRuntimeVersion(rootDir, buildID string, binData []byte) error {
	if buildID == "" || strings.Contains(buildID, "/") || buildID == "." || buildID == ".." {
		return fmt.Errorf("invalid build id %q", buildID)
	}
	versionsDir := filepath.Join(rootDir, "versions")
	if err := os.MkdirAll(versionsDir, 0o755); err != nil {
		return err
	}
	finalDir := filepath.Join(versionsDir, buildID)
	if _, err := os.Stat(filepath.Join(finalDir, "iwato-init")); err != nil {
		tmpDir := filepath.Join(versionsDir, fmt.Sprintf(".tmp-%s-%d", buildID, os.Getpid()))
		_ = os.RemoveAll(tmpDir)
		if err := os.MkdirAll(filepath.Join(tmpDir, "bin"), 0o755); err != nil {
			return err
		}
		if err := writeAndSyncFile(filepath.Join(tmpDir, "iwato-init"), binData, 0o755); err != nil {
			_ = os.RemoveAll(tmpDir)
			return err
		}
		if err := writeAndSyncFile(filepath.Join(tmpDir, "build-id"), []byte(buildID+"\n"), 0o444); err != nil {
			_ = os.RemoveAll(tmpDir)
			return err
		}
		helper := []byte("#!/bin/sh\necho helper=" + buildID + "\n")
		if err := writeAndSyncFile(filepath.Join(tmpDir, "bin", "iwato-helper"), helper, 0o755); err != nil {
			_ = os.RemoveAll(tmpDir)
			return err
		}
		_ = syncDir(tmpDir)
		_ = os.RemoveAll(finalDir)
		if err := os.Rename(tmpDir, finalDir); err != nil {
			_ = os.RemoveAll(tmpDir)
			return err
		}
		_ = syncDir(versionsDir)
	}
	tmpLink := filepath.Join(rootDir, fmt.Sprintf(".current-%s-%d.tmp", buildID, os.Getpid()))
	_ = os.Remove(tmpLink)
	// Relative directory target so current resolves inside any mountpoint.
	if err := os.Symlink(filepath.Join("versions", buildID), tmpLink); err != nil {
		return err
	}
	if err := os.Rename(tmpLink, filepath.Join(rootDir, "current")); err != nil {
		_ = os.Remove(tmpLink)
		return err
	}
	_ = syncDir(rootDir)
	return nil
}

// collectUnusedRuntimeVersions removes versions not referenced by current or
// activeBuilds. If unknownActive is true (a running sandbox's build ID could
// not be determined), nothing is deleted.
func collectUnusedRuntimeVersions(rootDir string, activeBuilds []string, unknownActive bool) ([]string, error) {
	if unknownActive {
		return nil, nil
	}
	keep := make(map[string]bool, len(activeBuilds)+1)
	for _, b := range activeBuilds {
		if b != "" {
			keep[b] = true
		}
	}
	if cur, err := os.Readlink(filepath.Join(rootDir, "current")); err == nil {
		keep[filepath.Base(cur)] = true
	}
	versionsDir := filepath.Join(rootDir, "versions")
	entries, err := os.ReadDir(versionsDir)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".tmp-") || keep[name] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(versionsDir, name)); err != nil {
			return removed, err
		}
		removed = append(removed, name)
	}
	slices.Sort(removed)
	return removed, nil
}

func writeAndSyncFile(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func cmdRuntimeInstall(args []string) error {
	fs := flag.NewFlagSet("runtime-install", flag.ContinueOnError)
	dir := fs.String("dir", "/.iwato", "runtime volume mountpoint")
	build := fs.String("build", "v1", "runtime build ID")
	channelInit := fs.String("channel-init", "", "optional /channel directory to seed 2710 64640:64641")
	if err := fs.Parse(args); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	binData, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	if err := installRuntimeVersion(*dir, *build, binData); err != nil {
		return err
	}
	if *channelInit != "" {
		if err := os.Chown(*channelInit, netdUID, relayGID); err != nil {
			return fmt.Errorf("chown channel: %w", err)
		}
		if err := unix.Chmod(*channelInit, 0o2710); err != nil {
			return fmt.Errorf("chmod 2710 channel: %w", err)
		}
	}
	fmt.Printf("installed=%s\n", *build)
	return nil
}

func cmdRuntimeGC(args []string) error {
	fs := flag.NewFlagSet("runtime-gc", flag.ContinueOnError)
	dir := fs.String("dir", "/.iwato", "runtime volume mountpoint")
	activeCSV := fs.String("active", "", "comma-separated active build IDs")
	unknown := fs.Bool("unknown", false, "at least one running sandbox has unknown build ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var active []string
	if *activeCSV != "" {
		active = strings.Split(*activeCSV, ",")
	}
	removed, err := collectUnusedRuntimeVersions(*dir, active, *unknown)
	if err != nil {
		return err
	}
	fmt.Printf("removed=%s\n", strings.Join(removed, ","))
	return nil
}

// listenPreboundTermd creates sockPath as root (so client SO_PEERCRED sees
// listen UID 0), sets SetUnlinkOnClose(false), and locks DAC permissions to
// bridgeUID (0600).
func listenPreboundTermd(sockPath string, ownerUID int) (*net.UnixListener, error) {
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, err
	}
	ul := ln.(*net.UnixListener)
	ul.SetUnlinkOnClose(false)
	if err := os.Chown(sockPath, ownerUID, 0); err != nil {
		ul.Close()
		_ = os.Remove(sockPath)
		return nil, err
	}
	if err := unix.Chmod(sockPath, 0o600); err != nil {
		ul.Close()
		_ = os.Remove(sockPath)
		return nil, err
	}
	return ul, nil
}

func verifyPeerUID(uc *net.UnixConn, wantUID uint32) error {
	raw, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var cred *unix.Ucred
	var uerr error
	if err := raw.Control(func(fd uintptr) {
		cred, uerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if uerr != nil {
		return uerr
	}
	if cred.Uid != wantUID {
		return fmt.Errorf("SO_PEERCRED uid=%d, want %d", cred.Uid, wantUID)
	}
	return nil
}

func cmdSandboxInit(args []string) error {
	fs := flag.NewFlagSet("sandbox-init", flag.ContinueOnError)
	workUID := fs.Int("uid", devUID, "workload UID/GID for SandboxIdentity")
	injectCA := fs.Bool("inject-ca", false, "generate ephemeral MITM CA and inject 2-tier trust")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *workUID <= 0 || *workUID == netdUID || *workUID == relayUID || *workUID == bridgeUID {
		return fmt.Errorf("refusing invalid or reserved workload uid %d", *workUID)
	}

	_ = os.WriteFile("/proc/self/coredump_filter", []byte("0"), 0)
	sysctlInfo := probeInotifySysctl()

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	realExe, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	verDir := filepath.Dir(realExe)
	buildBytes, err := os.ReadFile(filepath.Join(verDir, "build-id"))
	buildID := strings.TrimSpace(string(buildBytes))
	if err != nil || buildID == "" {
		buildID = filepath.Base(verDir)
	}

	if err := ensurePasswdDevUser("/etc/passwd", "/etc/group", *workUID, *workUID, "/home/dev"); err != nil {
		return fmt.Errorf("ensure passwd dev user: %w", err)
	}
	if err := ensureHomeMountpoint("/home/dev", *workUID, *workUID); err != nil {
		return fmt.Errorf("ensure /home/dev: %w", err)
	}

	if err := os.MkdirAll("/run/iwato/user", 0o700); err != nil {
		return err
	}
	if err := unix.Chmod("/run/iwato", 0o755); err != nil {
		return err
	}
	if err := os.Chown("/run/iwato", 0, 0); err != nil {
		return err
	}
	if err := os.Chown("/run/iwato/user", *workUID, *workUID); err != nil {
		return err
	}
	if err := unix.Chmod("/run/iwato/user", 0o700); err != nil {
		return err
	}

	if *injectCA {
		if err := setupEphemeralTwoTierCA(*workUID, *workUID); err != nil {
			return fmt.Errorf("inject 2-tier CA: %w", err)
		}
	}

	// Pin this RunGeneration's binary and helper bin directory under /run/iwato.
	for _, pair := range [][2]string{
		{"/run/iwato/init", realExe},
		{"/run/iwato/bin", filepath.Join(verDir, "bin")},
	} {
		_ = os.Remove(pair[0])
		if err := os.Symlink(pair[1], pair[0]); err != nil {
			return err
		}
	}

	ul, err := listenPreboundTermd("/run/iwato/termd.sock", bridgeUID)
	if err != nil {
		return fmt.Errorf("prebind termd.sock: %w", err)
	}
	termdFile, err := ul.File()
	ul.Close()
	if err != nil {
		return err
	}
	unix.CloseOnExec(int(termdFile.Fd()))

	ln80, err := net.Listen("tcp4", "0.0.0.0:80")
	if err != nil {
		termdFile.Close()
		return fmt.Errorf("bind :80: %w", err)
	}
	f80, err := ln80.(*net.TCPListener).File()
	ln80.Close()
	if err != nil {
		termdFile.Close()
		return err
	}
	unix.CloseOnExec(int(f80.Fd()))

	ln443, err := net.Listen("tcp4", "0.0.0.0:443")
	if err != nil {
		termdFile.Close()
		f80.Close()
		return fmt.Errorf("bind :443: %w", err)
	}
	f443, err := ln443.(*net.TCPListener).File()
	ln443.Close()
	if err != nil {
		termdFile.Close()
		f80.Close()
		return err
	}
	unix.CloseOnExec(int(f443.Fd()))

	ctrlR, ctrlW, err := os.Pipe()
	if err != nil {
		termdFile.Close()
		f80.Close()
		f443.Close()
		return err
	}

	child := exec.Command(realExe, "sandbox-termd", "-build", buildID, "-uid", strconv.Itoa(*workUID))
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	child.ExtraFiles = []*os.File{termdFile, ctrlR} // FD 3 = termd.sock, FD 4 = ctrlR
	if err := child.Start(); err != nil {
		termdFile.Close()
		ctrlR.Close()
		ctrlW.Close()
		f80.Close()
		f443.Close()
		return fmt.Errorf("start sandbox-termd: %w", err)
	}
	termdFile.Close()
	ctrlR.Close()

	// Drop PID 1 to relay (64641:64641, zero caps) and self-exec sandbox-relay
	// so every Go runtime thread starts under the dropped identity.
	runtime.LockOSThread()
	if err := dropIdentityAndCaps(relayUID, relayGID); err != nil {
		return fmt.Errorf("drop relay identity: %w", err)
	}
	for _, f := range []*os.File{ctrlW, f80, f443} {
		if _, err := unix.FcntlInt(f.Fd(), unix.F_SETFD, 0); err != nil {
			return fmt.Errorf("clear cloexec: %w", err)
		}
	}
	execArgs := []string{
		realExe, "sandbox-relay",
		"-build", buildID,
		"-sysctl", sysctlInfo,
		"-child-pid", strconv.Itoa(child.Process.Pid),
		"-ctrl-fd", strconv.Itoa(int(ctrlW.Fd())),
		"-ln80-fd", strconv.Itoa(int(f80.Fd())),
		"-ln443-fd", strconv.Itoa(int(f443.Fd())),
	}
	err = unix.Exec(realExe, execArgs, os.Environ())
	runtime.KeepAlive(ctrlW)
	runtime.KeepAlive(f80)
	runtime.KeepAlive(f443)
	return err
}

func probeInotifySysctl() string {
	const p = "/proc/sys/fs/inotify/max_user_instances"
	orig, err := os.ReadFile(p)
	if err != nil {
		return "inotify_max=unreadable"
	}
	val := strings.TrimSpace(string(orig))
	if err := os.WriteFile(p, orig, 0); err != nil {
		return fmt.Sprintf("inotify_max=%s(ro)", val)
	}
	return fmt.Sprintf("inotify_max=%s(writable)", val)
}

func cmdSandboxRelay(args []string) error {
	fs := flag.NewFlagSet("sandbox-relay", flag.ContinueOnError)
	build := fs.String("build", "", "runtime build ID")
	sysctlInfo := fs.String("sysctl", "", "root sysctl probe result")
	childPID := fs.Int("child-pid", 0, "termd PID")
	ctrlFD := fs.Int("ctrl-fd", -1, "control pipe write FD")
	ln80FD := fs.Int("ln80-fd", -1, "pre-bound :80 listener FD")
	ln443FD := fs.Int("ln443-fd", -1, "pre-bound :443 listener FD")
	if err := fs.Parse(args); err != nil {
		return err
	}
	for _, fd := range []int{*ctrlFD, *ln80FD, *ln443FD} {
		if fd >= 0 {
			unix.CloseOnExec(fd)
		}
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("relay PR_SET_DUMPABLE=0: %w", err)
	}
	threads, err := verifyAllThreadsIdentity(relayUID, relayGID)
	if err != nil {
		return fmt.Errorf("relay thread verification failed: %w", err)
	}

	vmap := map[netip.Addr]string{
		netip.MustParseAddr("127.128.0.42"): "example.invalid",
	}
	ln80, err := serveVirtualDispatchFile(*ln80FD, true, vmap)
	if err != nil {
		return fmt.Errorf("serve :80: %w", err)
	}
	defer ln80.Close()
	ln443, err := serveVirtualDispatchFile(*ln443FD, false, vmap)
	if err != nil {
		return fmt.Errorf("serve :443: %w", err)
	}
	defer ln443.Close()

	ctrlW := os.NewFile(uintptr(*ctrlFD), "termd-ctrl")
	ctrlClosed := false
	closeCtrl := func() {
		if !ctrlClosed {
			ctrlClosed = true
			_ = ctrlW.Close()
		}
	}
	defer closeCtrl()

	fmt.Printf("RELAY-READY build=%s threads=%d uid=%d groups=empty capeff=0 %s\n", *build, threads, os.Getuid(), *sysctlInfo)

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT, syscall.SIGCHLD)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	shuttingDown := false
	var shutdownDeadline <-chan time.Time

	reap := func() (done bool, retErr error) {
		for {
			var ws unix.WaitStatus
			pid, err := unix.Wait4(-1, &ws, unix.WNOHANG, nil)
			if pid <= 0 || err != nil {
				return false, nil
			}
			if pid == *childPID {
				if shuttingDown && ws.Exited() && ws.ExitStatus() == 0 {
					return true, nil
				}
				if ws.Exited() {
					return true, fmt.Errorf("termd exited with code %d", ws.ExitStatus())
				}
				return true, fmt.Errorf("termd terminated by signal %v", ws.Signal())
			}
		}
	}

	if done, err := reap(); done {
		return err
	}
	for {
		select {
		case s := <-sigCh:
			if s == syscall.SIGTERM || s == syscall.SIGINT {
				if !shuttingDown {
					shuttingDown = true
					closeCtrl()
					shutdownDeadline = time.After(8 * time.Second)
				}
			}
			if done, err := reap(); done {
				return err
			}
		case <-ticker.C:
			if done, err := reap(); done {
				return err
			}
		case <-shutdownDeadline:
			return errors.New("timed out waiting for termd to exit after closing control pipe")
		}
	}
}

func verifyAllThreadsIdentity(wantUID, wantGID int) (int, error) {
	entries, err := os.ReadDir("/proc/self/task")
	if err != nil {
		return 0, err
	}
	wantU := fmt.Sprintf("Uid:\t%d\t%d\t%d\t%d", wantUID, wantUID, wantUID, wantUID)
	wantG := fmt.Sprintf("Gid:\t%d\t%d\t%d\t%d", wantGID, wantGID, wantGID, wantGID)
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join("/proc/self/task", e.Name(), "status"))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return 0, err
		}
		s := string(b)
		if !strings.Contains(s, wantU) || !strings.Contains(s, wantG) {
			return 0, fmt.Errorf("thread %s uid/gid mismatch:\n%s", e.Name(), s)
		}
		if !strings.Contains(s, "CapEff:\t0000000000000000") || !strings.Contains(s, "CapPrm:\t0000000000000000") {
			return 0, fmt.Errorf("thread %s retains capabilities", e.Name())
		}
		for line := range strings.SplitSeq(s, "\n") {
			if rest, ok := strings.CutPrefix(line, "Groups:"); ok && strings.TrimSpace(rest) != "" {
				return 0, fmt.Errorf("thread %s retains supplementary groups: %q", e.Name(), rest)
			}
		}
	}
	return len(entries), nil
}

func cmdSandboxTermdDrop(args []string) error {
	fs := flag.NewFlagSet("sandbox-termd", flag.ContinueOnError)
	build := fs.String("build", "", "runtime build ID")
	workUID := fs.Int("uid", devUID, "workload UID/GID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	runtime.LockOSThread()
	if err := dropIdentityAndCaps(*workUID, *workUID); err != nil {
		return fmt.Errorf("drop dev identity: %w", err)
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	llState, err := applyWorkloadLandlock(nil)
	if err != nil {
		return fmt.Errorf("landlock: %w", err)
	}
	if err := installStaticSeccomp(); err != nil {
		return fmt.Errorf("seccomp: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return unix.Exec(exe, []string{exe, "sandbox-termd-serve", "-build", *build, "-uid", strconv.Itoa(*workUID), "-landlock", llState}, os.Environ())
}

func cmdSandboxTermdServe(args []string) error {
	fs := flag.NewFlagSet("sandbox-termd-serve", flag.ContinueOnError)
	build := fs.String("build", "", "runtime build ID")
	workUID := fs.Int("uid", devUID, "workload UID/GID")
	llState := fs.String("landlock", "", "Landlock state")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// Never leak the pre-bound listener (FD 3) or control pipe (FD 4) to workload children.
	unix.CloseOnExec(3)
	unix.CloseOnExec(4)
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("termd PR_SET_DUMPABLE=0: %w", err)
	}
	if _, err := verifyAllThreadsIdentity(*workUID, *workUID); err != nil {
		return err
	}

	sockFile := os.NewFile(3, "termd.sock")
	ln, err := net.FileListener(sockFile)
	sockFile.Close()
	if err != nil {
		return fmt.Errorf("file listener fd 3: %w", err)
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}

	ctrlR := os.NewFile(4, "ctrl-pipe")
	done := make(chan struct{})
	go func() {
		var b [1]byte
		_, _ = ctrlR.Read(b[:])
		_ = ctrlR.Close()
		close(done)
		_ = ln.Close()
	}()

	for {
		c, err := ln.Accept()
		if err != nil {
			select {
			case <-done:
				return nil
			default:
				return err
			}
		}
		go handleTermdConn(c, *build, *llState)
	}
}

func handleTermdConn(c net.Conn, buildID, llState string) {
	defer c.Close()
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return
	}
	if err := verifyPeerUID(uc, bridgeUID); err != nil {
		return
	}
	line, err := readSingleLine(uc)
	if err != nil {
		return
	}
	switch {
	case line == "hello":
		fmt.Fprintf(uc, "build=%s uid=%d landlock=%s dumpable=0\n", buildID, os.Getuid(), llState)
	case line == "echo-mode":
		// Explicit ready handshake before binary stream so zero bytes are lost to buffered prefetch.
		if _, err := io.WriteString(uc, "READY\n"); err != nil {
			return
		}
		_ = stdioEcho(uc, uc)
	case line == "verify-boundary":
		if err := verifyInsideTermd(llState); err != nil {
			fmt.Fprintf(uc, "BOUNDARY-FAIL: %v\n", err)
			return
		}
		fmt.Fprintf(uc, "BOUNDARY-OK build=%s uid=%d landlock=%s seccomp=vsock+packet+iouring-blocked refer=ok proc-ro=ok fd-cloexec=ok dispatch=ok\n",
			buildID, os.Getuid(), llState)
	case line == "verify-home":
		s, err := verifyHomeAndIdentity()
		if err != nil {
			fmt.Fprintf(uc, "HOME-FAIL: %v\n", err)
			return
		}
		fmt.Fprintf(uc, "HOME-OK %s\n", s)
	case line == "verify-workloads":
		s, err := verifyRealWorkloads()
		if err != nil {
			fmt.Fprintf(uc, "WORKLOADS-FAIL: %v\n", err)
			return
		}
		fmt.Fprintf(uc, "WORKLOADS-OK %s\n", s)
	case line == "verify-ca-and-mark":
		s, err := verifyTwoTierCA(true)
		if err != nil {
			fmt.Fprintf(uc, "CA-FAIL: %v\n", err)
			return
		}
		_ = os.WriteFile("/tmp/iwato-persist-probe", []byte("alive\n"), 0o600)
		_ = os.WriteFile("/run/iwato/user/persist-probe", []byte("alive\n"), 0o600)
		// Also test /run/iwato/persist-probe via marker check recorded at next boot.
		fmt.Fprintf(uc, "CA-OK %s\n", s)
	case line == "check-persist-marks":
		_, tmpErr := os.Stat("/tmp/iwato-persist-probe")
		_, runUserErr := os.Stat("/run/iwato/user/persist-probe")
		fmt.Fprintf(uc, "tmp_survived=%v run_survived=%v\n", tmpErr == nil, runUserErr == nil)
	case line == "verify-foreign":
		s, err := verifyForeignImage(llState)
		if err != nil {
			fmt.Fprintf(uc, "FOREIGN-FAIL: %v\n", err)
			return
		}
		fmt.Fprintf(uc, "FOREIGN-OK %s\n", s)
	case strings.HasPrefix(line, "inotify-hold "):
		maxN, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "inotify-hold ")))
		if maxN <= 0 {
			maxN = 64
		}
		var fds []int
		var lastErr error
		for len(fds) < maxN {
			fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
			if err != nil {
				lastErr = err
				break
			}
			fds = append(fds, fd)
		}
		defer func() {
			for _, fd := range fds {
				_ = unix.Close(fd)
			}
		}()
		fmt.Fprintf(uc, "opened=%d err=%v\n", len(fds), lastErr)
		_, _ = io.Copy(io.Discard, uc)
	}
}

// readSingleLine reads one '\n'-terminated command byte-by-byte without
// over-reading binary payload bytes that follow on the same socket.
func readSingleLine(r io.Reader) (string, error) {
	var b []byte
	var one [1]byte
	for len(b) < 1024 {
		n, err := r.Read(one[:])
		if n > 0 {
			if one[0] == '\n' {
				return strings.TrimSpace(string(b)), nil
			}
			b = append(b, one[0])
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("command line too long")
}

func cmdBridge(args []string) error {
	fs := flag.NewFlagSet("bridge", flag.ContinueOnError)
	sock := fs.String("sock", "/run/iwato/termd.sock", "pre-bound termd socket")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_ = os.WriteFile("/proc/self/coredump_filter", []byte("0"), 0)
	_ = unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
	_, _ = applyWorkloadLandlock(nil)

	c, err := net.DialTimeout("unix", *sock, 3*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	uc := c.(*net.UnixConn)
	// Client-side asymmetric SO_PEERCRED: listener must have been bound by root (UID 0).
	if err := verifyPeerUID(uc, 0); err != nil {
		return fmt.Errorf("termd.sock listener spoofing detected: %w", err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(uc, os.Stdin)
		_ = uc.CloseWrite()
	}()
	_, err = io.Copy(os.Stdout, uc)
	wg.Wait()
	return err
}

func cmdProbeExecEnv() error {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	var nnp, seccomp string
	for line := range strings.SplitSeq(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "NoNewPrivs:"); ok {
			nnp = strings.TrimSpace(v)
		}
		if v, ok := strings.CutPrefix(line, "Seccomp:"); ok {
			seccomp = strings.TrimSpace(v)
		}
	}
	if os.Getenv("SPIKE_EXPECT_CHILD_BOUNDARY") == "1" {
		// After execve, dumpable resets to 1 so /proc/self/coredump_filter is
		// owned by dev (DAC writable); Landlock must still refuse writing it,
		// while /proc/self/fd must be readable for iwato-browser TTY discovery.
		if _, err := os.ReadDir("/proc/self/fd"); err != nil {
			return fmt.Errorf("child /proc/self/fd unreadable after exec: %w", err)
		}
		if strings.HasPrefix(os.Getenv("SPIKE_CHILD_LANDLOCK"), "abi=") {
			if err := os.WriteFile("/proc/self/coredump_filter", []byte("0x33"), 0); err == nil {
				return errors.New("child after exec wrote /proc/self/coredump_filter")
			}
		}
		// Ensure pre-bound FD 3 / FD 4 did not leak across exec.
		for _, fd := range []int{3, 4} {
			var st unix.Stat_t
			if err := unix.Fstat(fd, &st); err == nil && (st.Mode&unix.S_IFMT == unix.S_IFSOCK || st.Mode&unix.S_IFMT == unix.S_IFIFO) {
				return fmt.Errorf("internal socket/pipe leaked onto child fd %d", fd)
			}
		}
	}
	fmt.Printf("uid=%d NoNewPrivs=%s Seccomp=%s\n", os.Getuid(), nnp, seccomp)
	return nil
}

func verifyInsideTermd(llState string) error {
	myUID := os.Getuid()
	if myUID <= 0 || os.Geteuid() != myUID {
		return fmt.Errorf("unexpected uid=%d euid=%d", myUID, os.Geteuid())
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	if !strings.Contains(string(status), "CapEff:\t0000000000000000") || !strings.Contains(string(status), "NoNewPrivs:\t1") {
		return errors.New("/proc/self/status shows non-zero CapEff or missing NoNewPrivs")
	}
	// GNU Make 4.3 posix_spawn pattern: unchanged setuid/setgid must succeed.
	if err := unix.Setuid(myUID); err != nil {
		return fmt.Errorf("unchanged setuid(%d) refused: %w", myUID, err)
	}
	// Non-raising capset(0) must succeed (Chromium 160 pattern).
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capset(&hdr, &data[0]); err != nil {
		return fmt.Errorf("zero capset refused: %w", err)
	}
	// Static seccomp must block AF_VSOCK, AF_PACKET, and io_uring_setup.
	if fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM, 0); err == nil {
		_ = unix.Close(fd)
		return errors.New("AF_VSOCK socket was allowed")
	}
	if fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW, 0); err == nil {
		_ = unix.Close(fd)
		return errors.New("AF_PACKET socket was allowed")
	}
	if _, _, e := unix.Syscall(unix.SYS_IO_URING_SETUP, 1, 0, 0); e != unix.ENOSYS && e != unix.EPERM {
		return fmt.Errorf("io_uring_setup returned unexpected errno %v", e)
	}

	// Read-open Landlock: listing / and /home must succeed (eliminating rootsftp -show).
	if _, err := os.ReadDir("/"); err != nil {
		return fmt.Errorf("ReadDir(/) failed: %w", err)
	}
	if _, err := os.ReadDir("/home"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("ReadDir(/home) failed: %w", err)
	}

	if strings.HasPrefix(llState, "abi=") {
		// /proc write denial: workload must NOT be able to re-enable massive WSLc core dumps.
		if err := os.WriteFile("/proc/self/coredump_filter", []byte("0x33"), 0); err == nil {
			return errors.New("Landlock permitted writing /proc/self/coredump_filter")
		}
		// System / runtime paths must not be writable even if DAC were permissive.
		if err := os.WriteFile("/run/iwato/tamper", []byte("x"), 0o600); err == nil {
			_ = os.Remove("/run/iwato/tamper")
			return errors.New("Landlock/DAC permitted write in /run/iwato")
		}
		// Character device write (/dev/null) must succeed with file-only rights.
		if err := os.WriteFile("/dev/null", []byte("ok"), 0); err != nil {
			return fmt.Errorf("write /dev/null failed under Landlock: %w", err)
		}
		// Allowlisted directories (/tmp, /run/iwato/user) and cross-directory rename (REFER) must succeed.
		if err := os.WriteFile("/run/iwato/user/env.sh", []byte("# ok\n"), 0o600); err != nil {
			return fmt.Errorf("write /run/iwato/user/env.sh failed: %w", err)
		}
		dirA, err := os.MkdirTemp("/tmp", "iwato-ll-a-*")
		if err != nil {
			return fmt.Errorf("mkdir /tmp a: %w", err)
		}
		defer os.RemoveAll(dirA)
		dirB, err := os.MkdirTemp("/tmp", "iwato-ll-b-*")
		if err != nil {
			return fmt.Errorf("mkdir /tmp b: %w", err)
		}
		defer os.RemoveAll(dirB)
		src := filepath.Join(dirA, "pkg.tgz")
		dst := filepath.Join(dirB, "pkg.tgz")
		if err := os.WriteFile(src, []byte("tarball"), 0o600); err != nil {
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			return fmt.Errorf("cross-directory rename in /tmp failed (missing LANDLOCK_ACCESS_FS_REFER?): %w", err)
		}
	}

	// Verify child processes spawned by termd do NOT inherit FD 3 (termd.sock) or FD 4 (ctrlR),
	// and revert to dumpable=1 on exec so iwato-topic / iwato-browser can inspect /proc/<pid>/fd.
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	sub := exec.Command(exe, "probe-exec-env")
	sub.Env = append(os.Environ(), "SPIKE_EXPECT_CHILD_BOUNDARY=1", "SPIKE_CHILD_LANDLOCK="+llState)
	subOut, err := sub.CombinedOutput()
	if err != nil {
		return fmt.Errorf("child exec under termd failed: %w (%s)", err, strings.TrimSpace(string(subOut)))
	}

	// getsockname() dispatch checks on 0.0.0.0:443 and 0.0.0.0:80.
	r1, err := readRoute("127.128.0.42:443")
	if err != nil || r1 != "route:virtual:example.invalid" {
		return fmt.Errorf("127.128.0.42:443 got %q err=%v", r1, err)
	}
	r2, err := readRoute("127.0.0.55:80")
	if err != nil || r2 != "route:policy.local" {
		return fmt.Errorf("127.0.0.55:80 got %q err=%v", r2, err)
	}
	if r3, err := readRoute("127.0.0.1:443"); err == nil && r3 != "" {
		return fmt.Errorf("unassigned 127.0.0.1:443 answered %q", r3)
	}
	return nil
}

// serveGenSocket binds netd-<gen>.sock with SetUnlinkOnClose(false), mode 0660
// (inheriting relayGID from /channel's 2710 setgid bit), and atomically
// switches the relative symlink current.sock -> netd-<gen>.sock.
func serveGenSocket(dir string, gen int) (net.Listener, func(), error) {
	sockName := fmt.Sprintf("netd-%d.sock", gen)
	sockPath := filepath.Join(dir, sockName)
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, nil, err
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	if err := unix.Chmod(sockPath, 0o660); err != nil {
		ln.Close()
		_ = os.Remove(sockPath)
		return nil, nil, err
	}
	tmpLink := filepath.Join(dir, fmt.Sprintf(".current-%d.tmp", gen))
	_ = os.Remove(tmpLink)
	if err := os.Symlink(sockName, tmpLink); err != nil {
		ln.Close()
		_ = os.Remove(sockPath)
		return nil, nil, err
	}
	if err := os.Rename(tmpLink, filepath.Join(dir, "current.sock")); err != nil {
		_ = os.Remove(tmpLink)
		ln.Close()
		_ = os.Remove(sockPath)
		return nil, nil, err
	}
	cleanup := func() {
		ln.Close()
		_ = os.Remove(sockPath)
	}
	go serveNetdLoop(ln, gen)
	return ln, cleanup, nil
}

func serveNetdLoop(ln net.Listener, gen int) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go handleNetdConn(c, gen)
	}
}

func handleNetdConn(c net.Conn, gen int) {
	defer c.Close()
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		return
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return
	}
	switch fields[0] {
	case "ping":
		fmt.Fprintf(c, "gen=%d\n", gen)
	case "stream":
		if len(fields) < 3 {
			return
		}
		total, err1 := strconv.ParseInt(fields[1], 10, 64)
		delayMs, err2 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil || total < 0 {
			return
		}
		fmt.Fprintf(c, "gen=%d\n", gen)
		buf := make([]byte, 256<<10)
		h := sha256.New()
		var state uint64 = 0x9e3779b97f4a7c15 ^ uint64(gen)
		rem := total
		for rem > 0 {
			chunk := int64(len(buf))
			if rem < chunk {
				chunk = rem
			}
			fillDeterministic(buf[:chunk], &state)
			h.Write(buf[:chunk])
			if _, err := c.Write(buf[:chunk]); err != nil {
				return
			}
			rem -= chunk
			if delayMs > 0 && rem > 0 {
				time.Sleep(time.Duration(delayMs) * time.Millisecond)
			}
		}
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		_, _ = c.Write(sum[:])
	}
}

func fillDeterministic(b []byte, state *uint64) {
	s := *state
	for i := 0; i+8 <= len(b); i += 8 {
		s ^= s << 13
		s ^= s >> 7
		s ^= s << 17
		binary.LittleEndian.PutUint64(b[i:], s)
	}
	for i := len(b) &^ 7; i < len(b); i++ {
		s = s*6364136223846793005 + 1
		b[i] = byte(s >> 56)
	}
	*state = s
}

func cmdNetd(args []string) error {
	fs := flag.NewFlagSet("netd", flag.ContinueOnError)
	dir := fs.String("dir", "/channel", "shared socket directory")
	gen := fs.Int("gen", 1, "netd generation")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, cleanup, err := serveGenSocket(*dir, *gen)
	if err != nil {
		return err
	}
	defer cleanup()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	<-sig
	return nil
}

func cmdSockClient(args []string) error {
	fs := flag.NewFlagSet("sock-client", flag.ContinueOnError)
	sock := fs.String("sock", "/channel/current.sock", "socket path")
	roDir := fs.String("ro-dir", "", "verify readonly mount refuses create/remove/replace")
	pingOnly := fs.Bool("ping-only", false, "send one ping and print generation")
	transferMiB := fs.Int("transfer-mib", 0, "stream N MiB and verify SHA-256")
	chunkDelayMs := fs.Int("chunk-delay-ms", 0, "server delay per 256KiB chunk")
	reconnects := fs.Int("reconnects", 0, "sequential connect/ping iterations")
	wantGen := fs.Int("want-gen", 0, "expected generation (0: any)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pingOnly {
		g, err := dialPing(*sock)
		if err != nil {
			return err
		}
		fmt.Println(g)
		return nil
	}
	if *roDir != "" {
		if c, err := net.DialTimeout("tcp4", "1.1.1.1:443", 500*time.Millisecond); err == nil {
			c.Close()
			return errors.New("external connection succeeded inside --network none")
		}
		if f, err := os.Create(filepath.Join(*roDir, "tamper")); err == nil {
			f.Close()
			return errors.New("created a file on readonly socket mount")
		}
		if err := os.Remove(*sock); err == nil {
			return errors.New("removed current.sock on readonly socket mount")
		}
		if ln, err := net.Listen("unix", filepath.Join(*roDir, "rogue.sock")); err == nil {
			ln.Close()
			return errors.New("bound a socket on readonly socket mount")
		}
	}
	for i := range *reconnects {
		g, err := dialPing(*sock)
		if err != nil {
			return fmt.Errorf("reconnect %d: %w", i, err)
		}
		if *wantGen > 0 && g != fmt.Sprintf("gen=%d", *wantGen) {
			return fmt.Errorf("reconnect %d: got %s, want gen=%d", i, g, *wantGen)
		}
	}
	if *transferMiB > 0 {
		total := int64(*transferMiB) << 20
		t0 := time.Now()
		genLine, err := dialStream(*sock, total, *chunkDelayMs)
		if err != nil {
			return err
		}
		if *wantGen > 0 && genLine != fmt.Sprintf("gen=%d", *wantGen) {
			return fmt.Errorf("stream answered by %s, want gen=%d", genLine, *wantGen)
		}
		dur := time.Since(t0)
		mbps := float64(*transferMiB) / max(dur.Seconds(), 0.0001)
		fmt.Printf("%s streamed %d MiB in %s (%.1f MiB/s), reconnects=%d\n",
			genLine, *transferMiB, dur.Round(time.Millisecond), mbps, *reconnects)
	}
	return nil
}

func dialPing(sock string) (string, error) {
	c, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, "ping\n"); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSpace(line), err
}

func dialStream(sock string, total int64, delayMs int) (string, error) {
	c, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	if _, err := fmt.Fprintf(c, "stream %d %d\n", total, delayMs); err != nil {
		return "", err
	}
	br := bufio.NewReaderSize(c, 256<<10)
	genLine, err := br.ReadString('\n')
	if err != nil {
		return "", err
	}
	genLine = strings.TrimSpace(genLine)
	h := sha256.New()
	if _, err := io.CopyN(h, br, total); err != nil {
		return "", err
	}
	var want [32]byte
	if _, err := io.ReadFull(br, want[:]); err != nil {
		return "", err
	}
	got := h.Sum(nil)
	if !equalBytes(got, want[:]) {
		return "", fmt.Errorf("sha256 mismatch: got %s, want %s", hex.EncodeToString(got), hex.EncodeToString(want[:]))
	}
	return genLine, nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var d byte
	for i := range a {
		d |= a[i] ^ b[i]
	}
	return d == 0
}

func stdioEcho(in io.Reader, out io.Writer) error {
	var hdr [4]byte
	buf := make([]byte, 64<<10)
	for {
		_, err := io.ReadFull(in, hdr[:])
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		n := int(binary.BigEndian.Uint32(hdr[:]))
		if n > 16<<20 {
			return fmt.Errorf("frame too large: %d", n)
		}
		if cap(buf) < n {
			buf = make([]byte, n)
		}
		payload := buf[:n]
		if _, err := io.ReadFull(in, payload); err != nil {
			return err
		}
		for i := range payload {
			payload[i] ^= 0x5a
		}
		if _, err := out.Write(hdr[:]); err != nil {
			return err
		}
		if _, err := out.Write(payload); err != nil {
			return err
		}
	}
}

func cmdInotifyHold(args []string) error {
	fs := flag.NewFlagSet("inotify-hold", flag.ContinueOnError)
	maxInst := fs.Int("max", 64, "max inotify instances to open")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var fds []int
	var lastErr error
	for len(fds) < *maxInst {
		fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
		if err != nil {
			lastErr = err
			break
		}
		fds = append(fds, fd)
	}
	defer func() {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
	}()
	fmt.Printf("opened=%d err=%v\n", len(fds), lastErr)
	_, _ = io.Copy(io.Discard, os.Stdin)
	return nil
}

var virtualPoolPrefix = netip.MustParsePrefix("127.128.0.0/9")
var policyLocalAddr = netip.MustParseAddr("127.0.0.55")

func startVirtualDispatch(bindAddr string, allowPolicyLocal bool, vmap map[netip.Addr]string) (net.Listener, error) {
	ln, err := net.Listen("tcp4", bindAddr)
	if err != nil {
		return nil, err
	}
	go serveVirtualDispatchListener(ln, allowPolicyLocal, vmap)
	return ln, nil
}

func serveVirtualDispatchFile(fd int, allowPolicyLocal bool, vmap map[netip.Addr]string) (net.Listener, error) {
	f := os.NewFile(uintptr(fd), "virtual-dispatch")
	ln, err := net.FileListener(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	go serveVirtualDispatchListener(ln, allowPolicyLocal, vmap)
	return ln, nil
}

func serveVirtualDispatchListener(ln net.Listener, allowPolicyLocal bool, vmap map[netip.Addr]string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func(conn net.Conn) {
			defer conn.Close()
			ta, ok := conn.LocalAddr().(*net.TCPAddr)
			if !ok {
				return
			}
			ip, ok := netip.AddrFromSlice(ta.IP.To4())
			if !ok {
				return
			}
			if allowPolicyLocal && ip == policyLocalAddr {
				_, _ = io.WriteString(conn, "route:policy.local\n")
				return
			}
			if virtualPoolPrefix.Contains(ip) {
				if host, found := vmap[ip]; found {
					_, _ = io.WriteString(conn, "route:virtual:"+host+"\n")
					return
				}
			}
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.SetLinger(0)
			}
		}(c)
	}
}

func dropIdentityAndCaps(uid, gid int) error {
	if err := unix.Setgroups(nil); err != nil {
		return fmt.Errorf("setgroups: %w", err)
	}
	if err := unix.Setresgid(gid, gid, gid); err != nil {
		return fmt.Errorf("setresgid: %w", err)
	}
	if err := unix.Setresuid(uid, uid, uid); err != nil {
		return fmt.Errorf("setresuid: %w", err)
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capset(&hdr, &data[0]); err != nil {
		return fmt.Errorf("capset: %w", err)
	}
	return nil
}

func readRoute(addr string) (string, error) {
	c, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSpace(line), err
}

type landlockRulesetAttr struct {
	handledAccessFS uint64
}

type landlockPathBeneathAttr struct {
	allowedAccess uint64
	parentFD      int32
	_             int32
}

// applyWorkloadLandlock enforces the Read-open / Write-allowlist ruleset:
// read, execute, and device ioctl remain unhandled (so / and /home list
// naturally and PTY/GPU ioctls work), while write/remove/make, ABI v2 REFER,
// and ABI v3 TRUNCATE are restricted to explicit writable trees and safe
// character devices (blocking /proc/self/coredump_filter and system paths).
// When customAllowlist is non-empty, it replaces the default path list (for
// isolated unit testing).
func applyWorkloadLandlock(customAllowlist []string) (string, error) {
	abi, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		if e == unix.ENOSYS || e == unix.EOPNOTSUPP {
			return "unsupported", nil
		}
		return "", e
	}
	const (
		llWriteFile  = uint64(unix.LANDLOCK_ACCESS_FS_WRITE_FILE)
		llRemoveDir  = uint64(unix.LANDLOCK_ACCESS_FS_REMOVE_DIR)
		llRemoveFile = uint64(unix.LANDLOCK_ACCESS_FS_REMOVE_FILE)
		llMakeChar   = uint64(unix.LANDLOCK_ACCESS_FS_MAKE_CHAR)
		llMakeDir    = uint64(unix.LANDLOCK_ACCESS_FS_MAKE_DIR)
		llMakeReg    = uint64(unix.LANDLOCK_ACCESS_FS_MAKE_REG)
		llMakeSock   = uint64(unix.LANDLOCK_ACCESS_FS_MAKE_SOCK)
		llMakeFifo   = uint64(unix.LANDLOCK_ACCESS_FS_MAKE_FIFO)
		llMakeBlock  = uint64(unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK)
		llMakeSym    = uint64(unix.LANDLOCK_ACCESS_FS_MAKE_SYM)
		llRefer      = uint64(1 << 13) // LANDLOCK_ACCESS_FS_REFER (ABI v2+)
		llTruncate   = uint64(1 << 14) // LANDLOCK_ACCESS_FS_TRUNCATE (ABI v3+)
	)
	dirWrite := llWriteFile | llRemoveDir | llRemoveFile | llMakeChar | llMakeDir |
		llMakeReg | llMakeSock | llMakeFifo | llMakeBlock | llMakeSym
	fileWrite := llWriteFile
	if abi >= 2 {
		dirWrite |= llRefer
	}
	if abi >= 3 {
		dirWrite |= llTruncate
		fileWrite |= llTruncate
	}
	attr := landlockRulesetAttr{handledAccessFS: dirWrite}
	rfd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if e != 0 {
		return "", e
	}
	defer unix.Close(int(rfd))

	allowlist := customAllowlist
	if len(allowlist) == 0 {
		allowlist = []string{
			"/home/dev",
			"/tmp",
			"/var/tmp",
			"/dev/shm",
			"/dev/pts",
			"/run/iwato/user",
			"/dev/null",
			"/dev/zero",
			"/dev/full",
			"/dev/random",
			"/dev/urandom",
			"/dev/tty",
			"/dev/ptmx",
			"/dev/dxg",
		}
	}

	for _, p := range allowlist {
		fd, err := unix.Open(p, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) {
				continue
			}
			return "", fmt.Errorf("open %s: %w", p, err)
		}
		var st unix.Stat_t
		err = unix.Fstat(fd, &st)
		if err != nil {
			_ = unix.Close(fd)
			return "", fmt.Errorf("fstat %s: %w", p, err)
		}
		rights := fileWrite
		if st.Mode&unix.S_IFMT == unix.S_IFDIR {
			rights = dirWrite
		}
		pa := landlockPathBeneathAttr{allowedAccess: rights, parentFD: int32(fd)}
		_, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, rfd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&pa)), 0, 0, 0)
		_ = unix.Close(fd)
		if e != 0 {
			return "", fmt.Errorf("landlock rule %s: %w", p, e)
		}
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, rfd, 0, 0); e != 0 {
		return "", e
	}
	return fmt.Sprintf("abi=%d", abi), nil
}

func installStaticSeccomp() error {
	var auditArch uint32
	switch runtime.GOARCH {
	case "amd64":
		auditArch = 0xc000003e // AUDIT_ARCH_X86_64
	case "arm64":
		auditArch = 0xc00000b7 // AUDIT_ARCH_AARCH64
	default:
		return fmt.Errorf("unsupported arch %s", runtime.GOARCH)
	}

	const (
		retAllow  = 0x7fff0000
		retErrno  = 0x00050000
		retEPERM  = retErrno | uint32(unix.EPERM)
		retENOSYS = retErrno | uint32(unix.ENOSYS)
	)

	// Classic BPF inspecting seccomp_data:
	//   offset 0:  nr (uint32)
	//   offset 4:  arch (uint32)
	//   offset 16: args[0] low 32 bits (little-endian amd64/arm64)
	filter := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 4},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 1, Jf: 0, K: auditArch},
		{Code: unix.BPF_RET | unix.BPF_K, K: retEPERM},

		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 0},
		{Code: unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K, Jt: 0, Jf: 1, K: 0x40000000},
		{Code: unix.BPF_RET | unix.BPF_K, K: retEPERM},

		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 0, Jf: 1, K: uint32(unix.SYS_IO_URING_SETUP)},
		{Code: unix.BPF_RET | unix.BPF_K, K: retENOSYS},

		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 1, Jf: 0, K: uint32(unix.SYS_SOCKET)},
		{Code: unix.BPF_RET | unix.BPF_K, K: retAllow},

		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 16},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 2, Jf: 0, K: uint32(unix.AF_VSOCK)},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 1, Jf: 0, K: uint32(unix.AF_PACKET)},
		{Code: unix.BPF_RET | unix.BPF_K, K: retAllow},
		{Code: unix.BPF_RET | unix.BPF_K, K: retEPERM},
	}
	prog := unix.SockFprog{
		Len:    uint16(len(filter)),
		Filter: &filter[0],
	}
	_, _, e := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, uintptr(unsafe.Pointer(&prog)))
	if e != 0 {
		return e
	}
	return nil
}

func ensurePasswdDevUser(passwdPath, groupPath string, uid, gid int, home string) error {
	shell := "/bin/bash"
	if _, err := os.Stat(shell); err != nil {
		shell = "/bin/sh"
	}
	if err := rewriteColonTable(passwdPath, "dev", strconv.Itoa(uid), 2,
		fmt.Sprintf("dev:x:%d:%d:Iwato Sandbox:%s:%s", uid, gid, home, shell),
		func(cols []string) string {
			if len(cols) >= 7 {
				cols[5] = home
				return strings.Join(cols, ":")
			}
			return strings.Join(cols, ":")
		}); err != nil {
		return err
	}
	return rewriteColonTable(groupPath, "dev", strconv.Itoa(gid), 2,
		fmt.Sprintf("dev:x:%d:", gid), nil)
}

func rewriteColonTable(path, wantName, wantID string, idCol int, fullLine string, adjustIDMatch func([]string) string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return writeAtomicRegular(path, []byte(fullLine+"\n"), 0o644)
		}
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var out []string
	matched := false
	for line := range strings.SplitSeq(strings.TrimRight(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		cols := strings.Split(line, ":")
		if len(cols) > idCol {
			if cols[0] == wantName {
				if !matched {
					out = append(out, fullLine)
					matched = true
				}
				continue
			}
			if cols[idCol] == wantID {
				if adjustIDMatch != nil {
					line = adjustIDMatch(cols)
				}
				matched = true
			}
		}
		out = append(out, line)
	}
	if !matched {
		out = append(out, fullLine)
	}
	return writeAtomicRegular(path, []byte(strings.Join(out, "\n")+"\n"), 0o644)
}

func writeAtomicRegular(path string, data []byte, mode os.FileMode) error {
	tmp := fmt.Sprintf("%s.iwato.%d.tmp", path, os.Getpid())
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func ensureHomeMountpoint(home string, uid, gid int) error {
	if err := os.MkdirAll(filepath.Dir(home), 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(home); errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(home, 0o700); err != nil {
			return err
		}
	}
	fd, err := unix.Open(home, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	// Note: when Docker/WSLc mounts a brand-new empty volume over /home/dev,
	// it copies the image's /home/dev UID/GID (1000:1000 in iwato-sandbox) onto
	// the volume root before PID 1 starts. Always align the mountpoint inode
	// itself (O_NOFOLLOW, never recursing) to SandboxIdentity's uid:gid.
	if int(st.Uid) != uid || int(st.Gid) != gid {
		if err := unix.Fchown(fd, uid, gid); err != nil {
			return err
		}
	}
	if st.Mode&0o777 != 0o700 {
		if err := unix.Fchmod(fd, 0o700); err != nil {
			return err
		}
	}
	return nil
}

const (
	caMarkerBegin = "# --- BEGIN IWATO MITM CA ---"
	caMarkerEnd   = "# --- END IWATO MITM CA ---"
)

func appendMarkedCABundle(bundlePath string, caPEM []byte) error {
	var existing []byte
	if fi, err := os.Lstat(bundlePath); err == nil {
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", bundlePath)
		}
		if fi.Size() > 16<<20 {
			return fmt.Errorf("%s exceeds 16 MiB", bundlePath)
		}
		existing, err = os.ReadFile(bundlePath)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	base := string(existing)
	if i := strings.Index(base, caMarkerBegin); i >= 0 {
		if j := strings.Index(base[i:], caMarkerEnd); j >= 0 {
			end := i + j + len(caMarkerEnd)
			if end < len(base) && base[end] == '\n' {
				end++
			}
			base = base[:i] + base[end:]
		}
	}
	base = strings.TrimRight(base, "\n")
	var buf bytes.Buffer
	if base != "" {
		buf.WriteString(base)
		buf.WriteByte('\n')
	}
	buf.WriteString(caMarkerBegin)
	buf.WriteByte('\n')
	buf.Write(bytes.TrimSpace(caPEM))
	buf.WriteByte('\n')
	buf.WriteString(caMarkerEnd)
	buf.WriteByte('\n')
	if err := os.MkdirAll(filepath.Dir(bundlePath), 0o755); err != nil {
		return err
	}
	return writeAtomicRegular(bundlePath, buf.Bytes(), 0o644)
}

func setupEphemeralTwoTierCA(workUID, workGID int) error {
	now := time.Now()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Iwato Spike MITM CA"},
		NotBefore:             now.Add(-24 * time.Hour),
		NotAfter:              now.Add(7 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return err
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    now.Add(-24 * time.Hour),
		NotAfter:     now.Add(7 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		DNSNames:     []string{"localhost"},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return err
	}
	leafKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER})

	if err := writeAtomicRegular("/run/iwato/mitm-ca.pem", caPEM, 0o444); err != nil {
		return err
	}
	leafCertPath := "/run/iwato/user/test-leaf.pem"
	leafKeyPath := "/run/iwato/user/test-leaf.key"
	if err := os.WriteFile(leafCertPath, leafPEM, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(leafKeyPath, leafKeyPEM, 0o600); err != nil {
		return err
	}
	_ = os.Chown(leafCertPath, workUID, workGID)
	_ = os.Chown(leafKeyPath, workUID, workGID)

	candidates := []string{
		"/etc/ssl/certs/ca-certificates.crt",
		"/etc/pki/tls/certs/ca-bundle.crt",
		"/etc/ssl/cert.pem",
	}
	seen := map[string]bool{}
	var baseBundle []byte
	updated := 0
	for _, c := range candidates {
		realPath, err := filepath.EvalSymlinks(c)
		if err != nil || seen[realPath] {
			continue
		}
		if !strings.HasPrefix(realPath, "/etc/") && !strings.HasPrefix(realPath, "/usr/") {
			continue
		}
		fi, err := os.Lstat(realPath)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 16<<20 {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 {
			continue
		}
		seen[realPath] = true
		if baseBundle == nil {
			baseBundle, _ = os.ReadFile(realPath)
		}
		if err := appendMarkedCABundle(realPath, caPEM); err != nil {
			return err
		}
		updated++
	}
	if updated == 0 {
		if err := appendMarkedCABundle("/etc/ssl/certs/ca-certificates.crt", caPEM); err != nil {
			return err
		}
	}
	combined := append(bytes.Clone(baseBundle), '\n')
	combined = append(combined, caPEM...)
	return writeAtomicRegular("/run/iwato/ca.pem", combined, 0o444)
}

func verifyHomeAndIdentity() (string, error) {
	uid := os.Getuid()
	var st unix.Stat_t
	if err := unix.Stat("/home/dev", &st); err != nil {
		return "", fmt.Errorf("stat /home/dev: %w", err)
	}
	if int(st.Uid) != uid {
		return "", fmt.Errorf("/home/dev uid=%d, want %d", st.Uid, uid)
	}
	probe := "/home/dev/.iwato-vhd-probe"
	if err := os.WriteFile(probe, []byte("vhd-ok\n"), 0o600); err != nil {
		return "", fmt.Errorf("write /home/dev: %w", err)
	}
	_ = os.Remove(probe)
	var sfs unix.Statfs_t
	if err := unix.Statfs("/home/dev", &sfs); err != nil {
		return "", err
	}
	totalGiB := float64(uint64(sfs.Blocks)*uint64(sfs.Bsize)) / (1 << 30)
	out, err := exec.Command("/bin/sh", "-c", "id -un").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("id -un: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	uname := strings.TrimSpace(string(out))
	return fmt.Sprintf("uid=%d user=%s home_cap=%.1fGiB", uid, uname, totalGiB), nil
}

func verifyRealWorkloads() (string, error) {
	var sfs unix.Statfs_t
	if err := unix.Statfs("/dev/shm", &sfs); err != nil {
		return "", fmt.Errorf("statfs /dev/shm: %w", err)
	}
	shmMiB := (uint64(sfs.Blocks) * uint64(sfs.Bsize)) >> 20
	if shmMiB < 950 {
		return "", fmt.Errorf("/dev/shm is %d MiB, expected ~1024 MiB (--shm-size 1g)", shmMiB)
	}
	if err := os.WriteFile("/dev/shm/iwato-shm-probe", []byte("ok"), 0o600); err != nil {
		return "", fmt.Errorf("write /dev/shm: %w", err)
	}
	_ = os.Remove("/dev/shm/iwato-shm-probe")

	// 1. Ubuntu GNU Make 4.3 (/usr/bin/make.ubuntu) posix_spawn(POSIX_SPAWN_RESETIDS) test.
	makeBin := "/usr/bin/make.ubuntu"
	if _, err := os.Stat(makeBin); err != nil {
		makeBin = "/usr/bin/make"
	}
	verOut, err := exec.Command(makeBin, "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s --version: %w", makeBin, err)
	}
	makeVer := strings.TrimSpace(strings.Split(string(verOut), "\n")[0])
	mdir, err := os.MkdirTemp("/tmp", "iwato-make43-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(mdir)
	if err := os.WriteFile(filepath.Join(mdir, "Makefile"), []byte("all:\n\t@echo make-ok-$$(id -u)-$$(id -un)\n"), 0o600); err != nil {
		return "", err
	}
	mOut, err := exec.Command(makeBin, "--no-print-directory", "-C", mdir).CombinedOutput()
	var makeRecipe string
	for line := range strings.SplitSeq(string(mOut), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "make-ok-") {
			makeRecipe = strings.TrimSpace(line)
		}
	}
	if err != nil || makeRecipe == "" {
		return "", fmt.Errorf("%s failed: err=%v out=%s", makeBin, err, strings.TrimSpace(string(mOut)))
	}

	// 2. Shim-free Xvfb (explicitly clearing LD_PRELOAD so libiwato-noid.so is NOT used).
	xvfbStatus := "skipped"
	if xvfbBin, err := exec.LookPath("Xvfb"); err == nil {
		dispR, dispW, err := os.Pipe()
		if err != nil {
			return "", err
		}
		var xErr bytes.Buffer
		xcmd := exec.Command(xvfbBin, "-displayfd", "3", "-nolisten", "tcp")
		xcmd.ExtraFiles = []*os.File{dispW}
		xcmd.Stderr = &xErr
		var cleanEnv []string
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "LD_PRELOAD=") {
				cleanEnv = append(cleanEnv, kv)
			}
		}
		xcmd.Env = cleanEnv
		if err := xcmd.Start(); err != nil {
			dispR.Close()
			dispW.Close()
			return "", fmt.Errorf("start Xvfb: %w", err)
		}
		dispW.Close()
		dispCh := make(chan string, 1)
		go func() {
			line, _ := readSingleLine(dispR)
			dispR.Close()
			dispCh <- line
		}()
		var disp string
		select {
		case disp = <-dispCh:
		case <-time.After(5 * time.Second):
			_ = xcmd.Process.Kill()
			_ = xcmd.Wait()
			return "", fmt.Errorf("shim-free Xvfb timed out: %s", strings.TrimSpace(xErr.String()))
		}
		_ = xcmd.Process.Signal(syscall.SIGTERM)
		_ = xcmd.Wait()
		if disp == "" {
			return "", fmt.Errorf("shim-free Xvfb exited before keymap ready: %s", strings.TrimSpace(xErr.String()))
		}
		_ = os.Remove("/tmp/.X" + disp + "-lock")
		_ = os.Remove("/tmp/.X11-unix/X" + disp)
		xvfbStatus = "ok(no-shim,:" + disp + ")"
	}

	// 3. WSL GPU (/dev/dxg + /usr/lib/wsl + nvidia-smi) under /proc-ro Landlock ABI v7 + UID 10001.
	gpuStatus := "no-dxg"
	if _, err := os.Stat("/dev/dxg"); err == nil {
		fd, err := unix.Open("/dev/dxg", unix.O_RDWR|unix.O_CLOEXEC, 0)
		if err != nil {
			return "", fmt.Errorf("open /dev/dxg O_RDWR under Landlock failed: %w", err)
		}
		_ = unix.Close(fd)
		wslEntries, _ := os.ReadDir("/usr/lib/wsl/lib")
		gpuStatus = fmt.Sprintf("dxg=rw(wsl_libs=%d)", len(wslEntries))
		if smi, err := exec.LookPath("nvidia-smi"); err == nil {
			smiOut, err := exec.Command(smi, "-L").CombinedOutput()
			line := strings.TrimSpace(strings.Split(string(smiOut), "\n")[0])
			if err == nil && line != "" {
				gpuStatus += " nvidia-smi=" + strconv.Quote(line)
			} else {
				gpuStatus += fmt.Sprintf(" nvidia-smi-err=%v(%s)", err, line)
			}
		}
	}

	return fmt.Sprintf("shm=%dMiB make=%q(%s) xvfb=%s gpu=%s",
		shmMiB, makeVer, makeRecipe, xvfbStatus, gpuStatus), nil
}

func verifyTwoTierCA(requireCurl bool) (string, error) {
	cert, err := tls.LoadX509KeyPair("/run/iwato/user/test-leaf.pem", "/run/iwato/user/test-leaf.key")
	if err != nil {
		return "", err
	}
	rawLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	tlsLn := tls.NewListener(rawLn, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "mitm-tls-ok\n")
		}),
	}
	go func() { _ = srv.Serve(tlsLn) }()
	defer srv.Close()

	url := fmt.Sprintf("https://127.0.0.1:%d/", rawLn.Addr().(*net.TCPAddr).Port)
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}

	// Tier 1: SSL_CERT_FILE=/run/iwato/ca.pem
	c1 := exec.Command(exe, "tls-get", "-url", url)
	c1.Env = []string{"SSL_CERT_FILE=/run/iwato/ca.pem", "PATH=/usr/bin:/bin"}
	if out, err := c1.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "mitm-tls-ok" {
		return "", fmt.Errorf("tier-1 SSL_CERT_FILE tls-get: err=%v out=%s", err, strings.TrimSpace(string(out)))
	}

	// Tier 2: completely empty environment (env -i equivalent) relying solely on container overlay's system CA bundle.
	c2 := exec.Command(exe, "tls-get", "-url", url)
	c2.Env = []string{"PATH=/usr/bin:/bin"}
	if out, err := c2.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "mitm-tls-ok" {
		return "", fmt.Errorf("tier-2 env-empty system-bundle tls-get: err=%v out=%s", err, strings.TrimSpace(string(out)))
	}

	curlState := "no-curl"
	if curlBin, err := exec.LookPath("curl"); err == nil {
		cc1 := exec.Command(curlBin, "-fsS", "--noproxy", "*", url)
		cc1.Env = []string{"SSL_CERT_FILE=/run/iwato/ca.pem", "CURL_CA_BUNDLE=/run/iwato/ca.pem", "PATH=/usr/bin:/bin"}
		if out, err := cc1.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "mitm-tls-ok" {
			return "", fmt.Errorf("curl with SSL_CERT_FILE: err=%v out=%s", err, strings.TrimSpace(string(out)))
		}
		cc2 := exec.Command(curlBin, "-fsS", "--noproxy", "*", url)
		cc2.Env = []string{"PATH=/usr/bin:/bin"} // zero CA env vars!
		if out, err := cc2.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "mitm-tls-ok" {
			return "", fmt.Errorf("env -i curl (system bundle): err=%v out=%s", err, strings.TrimSpace(string(out)))
		}
		curlState = "curl(env+env-i)=ok"
	} else if requireCurl {
		return "", errors.New("curl not found in standard image")
	}
	return fmt.Sprintf("go-x509(env+env-i)=ok %s", curlState), nil
}

func cmdTLSGet(args []string) error {
	fs := flag.NewFlagSet("tls-get", flag.ContinueOnError)
	url := fs.String("url", "", "HTTPS URL to fetch")
	if err := fs.Parse(args); err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(*url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	fmt.Print(string(body))
	return nil
}

func verifyForeignImage(llState string) (string, error) {
	if err := verifyInsideTermd(llState); err != nil {
		return "", err
	}
	out, err := exec.Command("/bin/sh", "-c", "echo uid=$(id -u) user=$(id -un)").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("/bin/sh id: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	caRes, err := verifyTwoTierCA(false)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s landlock=%s %s", strings.TrimSpace(string(out)), llState, caRes), nil
}
