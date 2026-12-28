//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRuntimeInstallAndActiveRefGC(t *testing.T) {
	root, err := os.MkdirTemp("", "iwato-runtime-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)

	if err := installRuntimeVersion(root, "v1", []byte("bin-v1")); err != nil {
		t.Fatal(err)
	}
	cur, err := os.Readlink(filepath.Join(root, "current"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.IsAbs(cur) || cur != filepath.Join("versions", "v1") {
		t.Fatalf("current must be relative symlink versions/v1, got %q", cur)
	}
	gotBin, err := os.ReadFile(filepath.Join(root, "current", "iwato-init"))
	if err != nil || string(gotBin) != "bin-v1" {
		t.Fatalf("read current/iwato-init: got %q err=%v", string(gotBin), err)
	}

	if err := installRuntimeVersion(root, "v2", []byte("bin-v2")); err != nil {
		t.Fatal(err)
	}
	if err := installRuntimeVersion(root, "v3", []byte("bin-v3")); err != nil {
		t.Fatal(err)
	}

	// Unknown active sandbox state must conservatively delete nothing.
	removed, err := collectUnusedRuntimeVersions(root, []string{"v1"}, true)
	if err != nil || len(removed) != 0 {
		t.Fatalf("GC with unknownActive=true must keep all versions: removed=%v err=%v", removed, err)
	}

	// v1 active + v3 current -> only v2 may be removed.
	removed, err = collectUnusedRuntimeVersions(root, []string{"v1"}, false)
	if err != nil || !slices.Equal(removed, []string{"v2"}) {
		t.Fatalf("GC with active=[v1], current=v3: removed=%v, want [v2] (err=%v)", removed, err)
	}
	if _, err := os.Stat(filepath.Join(root, "versions", "v1", "iwato-init")); err != nil {
		t.Fatalf("active v1 was removed: %v", err)
	}

	// Once v1 is no longer active, GC prunes v1 and leaves current v3.
	removed, err = collectUnusedRuntimeVersions(root, []string{"v3"}, false)
	if err != nil || !slices.Equal(removed, []string{"v1"}) {
		t.Fatalf("GC after v1 stopped: removed=%v, want [v1] (err=%v)", removed, err)
	}
}

func TestEnsurePasswdDevUserAndIdempotentCABundle(t *testing.T) {
	dir, err := os.MkdirTemp("", "iwato-passwd-ca-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	pw := filepath.Join(dir, "passwd")
	gr := filepath.Join(dir, "group")
	// Simulate ubuntu:24.04 where ubuntu already owns UID 1000 while sandbox uses 10001.
	if err := os.WriteFile(pw, []byte("root:x:0:0:root:/root:/bin/sh\nubuntu:x:1000:1000:Ubuntu:/home/ubuntu:/bin/bash\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gr, []byte("root:x:0:\nubuntu:x:1000:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensurePasswdDevUser(pw, gr, 10001, 10001, "/home/dev"); err != nil {
		t.Fatal(err)
	}
	gotPW, err := os.ReadFile(pw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotPW), "\ndev:x:10001:10001:Iwato Sandbox:/home/dev:") || !strings.Contains(string(gotPW), "ubuntu:x:1000:1000:") {
		t.Fatalf("unexpected passwd after 10001 add:\n%s", string(gotPW))
	}

	// Re-running with UID 10002 must replace dev cleanly without duplicating dev lines.
	if err := ensurePasswdDevUser(pw, gr, 10002, 10002, "/home/dev"); err != nil {
		t.Fatal(err)
	}
	gotPW2, _ := os.ReadFile(pw)
	if strings.Count(string(gotPW2), "\ndev:x:") != 1 || !strings.Contains(string(gotPW2), "dev:x:10002:10002:") {
		t.Fatalf("expected single updated dev entry:\n%s", string(gotPW2))
	}

	// Idempotent marker-delimited CA bundle append.
	bundle := filepath.Join(dir, "ca-certificates.crt")
	if err := os.WriteFile(bundle, []byte("SYSTEM-ROOT-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := appendMarkedCABundle(bundle, []byte("FAKE-CA-V1")); err != nil {
		t.Fatal(err)
	}
	if err := appendMarkedCABundle(bundle, []byte("FAKE-CA-V2")); err != nil {
		t.Fatal(err)
	}
	gotBundle, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	s := string(gotBundle)
	if !strings.Contains(s, "SYSTEM-ROOT-1") || strings.Contains(s, "FAKE-CA-V1") ||
		strings.Count(s, caMarkerBegin) != 1 || !strings.Contains(s, "FAKE-CA-V2") {
		t.Fatalf("unexpected bundle after idempotent replace:\n%s", s)
	}
}

func TestPeerCredVerification(t *testing.T) {
	dir, err := os.MkdirTemp("", "iwato-peercred-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "termd.sock")

	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	myUID := uint32(os.Getuid())

	errCh := make(chan error, 1)
	go func() {
		sc, err := ln.Accept()
		if err != nil {
			errCh <- err
			return
		}
		defer sc.Close()
		uc := sc.(*net.UnixConn)
		if err := verifyPeerUID(uc, myUID); err != nil {
			errCh <- err
			return
		}
		if err := verifyPeerUID(uc, myUID+1); err == nil {
			errCh <- errors.New("verifyPeerUID accepted mismatched UID")
			return
		}
		errCh <- nil
	}()

	cc, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()
	if err := verifyPeerUID(cc.(*net.UnixConn), myUID); err != nil {
		t.Fatalf("client verifyPeerUID: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
}

func TestLandlockWriteAllowlistAndReferSubprocess(t *testing.T) {
	if os.Getenv("IWATO_TEST_LANDLOCK_CHILD") == "1" {
		deniedDir := os.Getenv("IWATO_TEST_DENIED_DIR")
		allowedDir := os.Getenv("IWATO_TEST_ALLOWED_DIR")
		runtime.LockOSThread()
		if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
			fmt.Fprintln(os.Stderr, "nnp:", err)
			os.Exit(2)
		}
		state, err := applyWorkloadLandlock([]string{allowedDir, "/dev/null"})
		if err != nil {
			if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
				fmt.Println("LANDLOCK-OUTER-DENIED")
				os.Exit(0)
			}
			fmt.Fprintln(os.Stderr, "landlock:", err)
			os.Exit(3)
		}
		if state == "unsupported" {
			fmt.Println("LANDLOCK-UNSUPPORTED")
			os.Exit(0)
		}
		// Read-open: reading deniedDir must still work, while writing deniedDir and /proc/self/coredump_filter must fail.
		if _, err := os.ReadDir(deniedDir); err != nil {
			fmt.Fprintln(os.Stderr, "readdir deniedDir:", err)
			os.Exit(4)
		}
		if err := os.WriteFile(filepath.Join(deniedDir, "nope"), []byte("x"), 0o600); err == nil {
			fmt.Fprintln(os.Stderr, "write outside allowlist unexpectedly succeeded")
			os.Exit(5)
		}
		if err := os.WriteFile("/proc/self/coredump_filter", []byte("0"), 0); err == nil {
			fmt.Fprintln(os.Stderr, "write /proc/self/coredump_filter unexpectedly succeeded")
			os.Exit(6)
		}
		if err := os.WriteFile("/dev/null", []byte("ok"), 0); err != nil {
			fmt.Fprintln(os.Stderr, "write /dev/null failed:", err)
			os.Exit(7)
		}
		// Cross-directory rename (LANDLOCK_ACCESS_FS_REFER) inside allowedDir must succeed.
		subA := filepath.Join(allowedDir, "a")
		subB := filepath.Join(allowedDir, "b")
		if err := os.MkdirAll(subA, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "mkdir a:", err)
			os.Exit(8)
		}
		if err := os.MkdirAll(subB, 0o700); err != nil {
			fmt.Fprintln(os.Stderr, "mkdir b:", err)
			os.Exit(9)
		}
		if err := os.WriteFile(filepath.Join(subA, "f"), []byte("hello"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "write f:", err)
			os.Exit(10)
		}
		if err := os.Rename(filepath.Join(subA, "f"), filepath.Join(subB, "f")); err != nil {
			fmt.Fprintln(os.Stderr, "cross-dir rename failed:", err)
			os.Exit(11)
		}
		fmt.Println("LANDLOCK-SUBPROC-OK", state)
		os.Exit(0)
	}

	// Both directories are user-owned and DAC-writable before Landlock; only
	// allowedDir (+ /dev/null) is added to the Landlock write allowlist.
	allowedDir, err := os.MkdirTemp("", "iwato-ll-allow-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(allowedDir)
	deniedDir, err := os.MkdirTemp("", "iwato-ll-deny-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(deniedDir)
	if err := os.WriteFile(filepath.Join(deniedDir, "precheck"), []byte("dac-writable"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestLandlockWriteAllowlistAndReferSubprocess$")
	cmd.Env = append(os.Environ(),
		"IWATO_TEST_LANDLOCK_CHILD=1",
		"IWATO_TEST_DENIED_DIR="+deniedDir,
		"IWATO_TEST_ALLOWED_DIR="+allowedDir,
	)
	out, err := cmd.CombinedOutput()
	s := string(out)
	if err == nil && (strings.Contains(s, "LANDLOCK-OUTER-DENIED") || strings.Contains(s, "LANDLOCK-UNSUPPORTED")) {
		t.Skip(strings.TrimSpace(s))
	}
	if err != nil || !strings.Contains(s, "LANDLOCK-SUBPROC-OK") {
		t.Fatalf("subprocess failed: err=%v out=%s", err, s)
	}
}

func TestGenSocketRolloverAndUnlinkSafety(t *testing.T) {
	dir, err := os.MkdirTemp("", "iwato-sock-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "current.sock")

	_, clean1, err := serveGenSocket(dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer clean1()

	target, err := os.Readlink(sock)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.IsAbs(target) || target != "netd-1.sock" {
		t.Fatalf("current.sock must be a relative symlink to netd-1.sock, got %q", target)
	}
	if g, err := dialPing(sock); err != nil || g != "gen=1" {
		t.Fatalf("ping gen=1: got %q err=%v", g, err)
	}

	var wg sync.WaitGroup
	var streamGen string
	var streamErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		streamGen, streamErr = dialStream(sock, 2<<20, 15)
	}()

	_, clean2, err := serveGenSocket(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer clean2()

	if g, err := dialPing(sock); err != nil || g != "gen=2" {
		t.Fatalf("new connections after rollover must reach gen=2: got %q err=%v", g, err)
	}

	wg.Wait()
	if streamErr != nil || streamGen != "gen=1" {
		t.Fatalf("in-flight stream on draining gen=1: gen=%q err=%v", streamGen, streamErr)
	}

	clean1()
	if g, err := dialPing(sock); err != nil || g != "gen=2" {
		t.Fatalf("after closing gen=1 listener, current.sock failed: got %q err=%v", g, err)
	}
}

func TestVirtualDispatchGetsockname(t *testing.T) {
	vmap := map[netip.Addr]string{
		netip.MustParseAddr("127.128.19.84"): "api.example.test",
	}
	ln, err := startVirtualDispatch("0.0.0.0:0", true, vmap)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	r1, err := readRoute(fmt.Sprintf("127.128.19.84:%d", port))
	if err != nil || r1 != "route:virtual:api.example.test" {
		t.Fatalf("virtual IP dispatch: got %q err=%v", r1, err)
	}
	r2, err := readRoute(fmt.Sprintf("127.0.0.55:%d", port))
	if err != nil || r2 != "route:policy.local" {
		t.Fatalf("policy.local dispatch: got %q err=%v", r2, err)
	}
	if r3, err := readRoute(fmt.Sprintf("127.0.0.1:%d", port)); err == nil && r3 != "" {
		t.Fatalf("127.0.0.1 must be rejected, got %q", r3)
	}
	if r4, err := readRoute(fmt.Sprintf("127.128.99.99:%d", port)); err == nil && r4 != "" {
		t.Fatalf("unassigned virtual IP must be rejected, got %q", r4)
	}
}

func TestStdioEchoBinaryFraming(t *testing.T) {
	payload := make([]byte, 512)
	for i := range payload {
		payload[i] = byte(i)
	}
	var in, out bytes.Buffer
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	in.Write(hdr[:])
	in.Write(payload)

	if err := stdioEcho(&in, &out); err != nil {
		t.Fatal(err)
	}
	res := out.Bytes()
	if len(res) != 4+len(payload) {
		t.Fatalf("output len=%d, want %d", len(res), 4+len(payload))
	}
	for i, b := range res[4:] {
		if b != (payload[i] ^ 0x5a) {
			t.Fatalf("byte %d mismatch", i)
		}
	}
}

func TestStaticSeccompBlocksVsockSubprocess(t *testing.T) {
	if os.Getenv("IWATO_TEST_SECCOMP_CHILD") == "1" {
		runtime.LockOSThread()
		if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
			fmt.Fprintln(os.Stderr, "nnp:", err)
			os.Exit(2)
		}
		if err := installStaticSeccomp(); err != nil {
			if err == unix.EPERM || err == unix.EACCES {
				fmt.Println("SECCOMP-OUTER-DENIED")
				os.Exit(0)
			}
			fmt.Fprintln(os.Stderr, "seccomp:", err)
			os.Exit(3)
		}
		if fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM, 0); err == nil {
			_ = unix.Close(fd)
			fmt.Fprintln(os.Stderr, "vsock unexpectedly allowed")
			os.Exit(4)
		}
		if fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0); err != nil {
			fmt.Fprintln(os.Stderr, "inet unexpectedly blocked:", err)
			os.Exit(5)
		} else {
			_ = unix.Close(fd)
		}
		fmt.Println("SECCOMP-SUBPROC-OK")
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestStaticSeccompBlocksVsockSubprocess$")
	cmd.Env = append(os.Environ(), "IWATO_TEST_SECCOMP_CHILD=1")
	out, err := cmd.CombinedOutput()
	if err == nil && strings.Contains(string(out), "SECCOMP-OUTER-DENIED") {
		t.Skip("outer sandbox seccomp denies nested seccomp")
	}
	if err != nil || !strings.Contains(string(out), "SECCOMP-SUBPROC-OK") {
		t.Fatalf("subprocess failed: err=%v out=%s", err, string(out))
	}
}
