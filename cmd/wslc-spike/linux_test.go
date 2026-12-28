//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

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

	// Start slow stream on gen=1, roll over to gen=2 while in flight, then close gen=1.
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

	// Closing gen=1 must NOT delete current.sock or netd-2.sock.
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
