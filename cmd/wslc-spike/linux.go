//go:build linux

package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func runLinux(cmd string, args []string) error {
	switch cmd {
	case "netd":
		return cmdNetd(args)
	case "sock-client":
		return cmdSockClient(args)
	case "stdio-echo":
		return stdioEcho(os.Stdin, os.Stdout)
	case "inotify-hold":
		return cmdInotifyHold(args)
	case "boundary-init":
		return cmdBoundaryInit()
	case "boundary-child":
		return cmdBoundaryChild()
	case "boundary-verify":
		return cmdBoundaryVerify()
	default:
		return fmt.Errorf("unknown subcommand %q", cmd)
	}
}

// serveGenSocket binds netd-<gen>.sock with SetUnlinkOnClose(false) and
// atomically switches the relative symlink current.sock -> netd-<gen>.sock.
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
	if err := os.Chmod(sockPath, 0o666); err != nil {
		ln.Close()
		_ = os.Remove(sockPath)
		return nil, nil, err
	}
	tmpLink := filepath.Join(dir, fmt.Sprintf(".current-%d.tmp", gen))
	_ = os.Remove(tmpLink)
	// Relative target so differing mount paths resolve within the volume.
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
		// Verify --network none blocks external IP connections.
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

// startVirtualDispatch listens on tcp4 (e.g. 0.0.0.0:80 or 0.0.0.0:443) and
// routes accepted sockets by getsockname() destination IP:
//   - 127.0.0.55 (when allowPolicyLocal is true) -> "route:policy.local\n"
//   - 127.128.0.0/9 present in vmap -> "route:virtual:<host>\n"
//   - everything else (including 127.0.0.1 and unassigned virtual IPs) -> immediate reset/close.
func startVirtualDispatch(bindAddr string, allowPolicyLocal bool, vmap map[netip.Addr]string) (net.Listener, error) {
	ln, err := net.Listen("tcp4", bindAddr)
	if err != nil {
		return nil, err
	}
	go func() {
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
	}()
	return ln, nil
}

const (
	relayUID = 65533
	devUID   = 1000
)

func cmdBoundaryInit() error {
	_ = os.WriteFile("/proc/self/coredump_filter", []byte("0"), 0)
	sysctlInfo := probeInotifySysctl()

	vmap := map[netip.Addr]string{
		netip.MustParseAddr("127.128.0.42"): "example.invalid",
	}
	ln80, err := startVirtualDispatch("0.0.0.0:80", true, vmap)
	if err != nil {
		fmt.Printf("BOUNDARY-FAIL: bind :80: %v\n", err)
		return err
	}
	defer ln80.Close()
	ln443, err := startVirtualDispatch("0.0.0.0:443", false, vmap)
	if err != nil {
		fmt.Printf("BOUNDARY-FAIL: bind :443: %v\n", err)
		return err
	}
	defer ln443.Close()

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	child := exec.Command(exe, "boundary-child")
	var out bytes.Buffer
	child.Stdout, child.Stderr = &out, &out
	if err := child.Start(); err != nil {
		fmt.Printf("BOUNDARY-FAIL: start child: %v\n", err)
		return err
	}

	// Drop PID 1 itself to relay UID with zero capabilities while waiting.
	runtime.LockOSThread()
	if err := dropIdentityAndCaps(relayUID, relayUID); err != nil {
		fmt.Printf("BOUNDARY-FAIL: drop relay: %v\n", err)
		return err
	}

	err = child.Wait()
	if err != nil {
		fmt.Printf("BOUNDARY-FAIL: %v (%s)\n", err, strings.TrimSpace(out.String()))
		return err
	}
	fmt.Printf("BOUNDARY-OK: %s %s\n", sysctlInfo, strings.TrimSpace(out.String()))
	return nil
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

func cmdBoundaryChild() error {
	runtime.LockOSThread()
	if err := dropIdentityAndCaps(devUID, devUID); err != nil {
		return fmt.Errorf("drop dev identity: %w", err)
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	llState, err := applyMinimalLandlock()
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
	env := append(os.Environ(), "SPIKE_LANDLOCK="+llState)
	return unix.Exec(exe, []string{exe, "boundary-verify"}, env)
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

func cmdBoundaryVerify() error {
	if os.Getuid() != devUID || os.Geteuid() != devUID {
		return fmt.Errorf("unexpected uid=%d euid=%d", os.Getuid(), os.Geteuid())
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	if !strings.Contains(string(status), "CapEff:\t0000000000000000") || !strings.Contains(string(status), "NoNewPrivs:\t1") {
		return errors.New("/proc/self/status shows non-zero CapEff or missing NoNewPrivs")
	}
	// GNU Make 4.3 posix_spawn pattern: unchanged setuid/setgid must succeed.
	if err := unix.Setuid(devUID); err != nil {
		return fmt.Errorf("unchanged setuid(%d) refused: %w", devUID, err)
	}
	// Non-raising capset(0) must succeed (Chromium 160 pattern).
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capset(&hdr, &data[0]); err != nil {
		return fmt.Errorf("zero capset refused: %w", err)
	}
	// PR_SET_DUMPABLE=0 must succeed (termd ptrace protection).
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("PR_SET_DUMPABLE=0 refused: %w", err)
	}
	// Static seccomp must block AF_VSOCK and AF_PACKET.
	if fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM, 0); err == nil {
		_ = unix.Close(fd)
		return errors.New("AF_VSOCK socket was allowed")
	}
	if fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW, 0); err == nil {
		_ = unix.Close(fd)
		return errors.New("AF_PACKET socket was allowed")
	}
	// Landlock check when supported by kernel.
	ll := os.Getenv("SPIKE_LANDLOCK")
	if strings.HasPrefix(ll, "abi=") {
		if err := os.WriteFile("/var/tmp/iwato-denied", []byte("x"), 0o600); err == nil {
			_ = os.Remove("/var/tmp/iwato-denied")
			return errors.New("Landlock permitted write outside /tmp")
		}
		if err := os.WriteFile("/tmp/iwato-allowed", []byte("ok"), 0o600); err != nil {
			return fmt.Errorf("Landlock blocked /tmp write: %w", err)
		}
		_ = os.Remove("/tmp/iwato-allowed")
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
	fmt.Printf("uid=%d landlock=%s seccomp=vsock-blocked setuid-noop=ok capset-zero=ok dumpable0=ok dispatch=ok\n", os.Getuid(), ll)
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

func applyMinimalLandlock() (string, error) {
	abi, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		if e == unix.ENOSYS || e == unix.EOPNOTSUPP {
			return "unsupported", nil
		}
		return "", e
	}
	const (
		accessRO   = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
		accessFull = 0x1fff // all ABI v1 filesystem rights
	)
	attr := landlockRulesetAttr{handledAccessFS: accessFull}
	rfd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if e != 0 {
		return "", e
	}
	defer unix.Close(int(rfd))

	addPath := func(p string, rights uint64) error {
		fd, err := unix.Open(p, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		defer unix.Close(fd)
		pa := landlockPathBeneathAttr{allowedAccess: rights, parentFD: int32(fd)}
		_, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, rfd, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&pa)), 0, 0, 0)
		if e != 0 {
			return e
		}
		return nil
	}
	if err := addPath("/", accessRO); err != nil {
		return "", err
	}
	for _, rw := range []string{"/tmp", "/dev", "/proc"} {
		if err := addPath(rw, accessFull); err != nil {
			return "", err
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
