//go:build linux

// Package sandboxinit is what the native runtime (ADR 0052) runs in a
// sandbox's container: cmd/iwato-init. It starts as root, and each step gives
// up more and execs, so that no thread keeps what the step before had:
//
//	boot (PID 1, root)    readies the container, starts workload, execs relay
//	workload -> termd     the sandbox's user, with the write and system call
//	                      limits: terminals, files and ports (internal/termd)
//	relay (PID 1)         RelayID: names and outbound connections, to netd;
//	                      waits for termd, stops it on SIGTERM
//	bridge                BridgeID: an exec of Iwato's, to termd's socket
//	limits                BridgeID: an exec of Iwato's, changes the workload's
//	                      CPU and memory limits (limits.go)
//	worker                boot of a rented worker (worker.go, ADR 0053)
//
// Nothing of the image runs before the limits are in place.
package sandboxinit

import (
	"context"
	"crypto/rand"
	"encoding/json"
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
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"iwato/internal/netproto"
	"iwato/internal/rootsftp"
	"iwato/internal/termd"
)

const (
	runDir = "/run/iwato"
	// InitPath is this start's iwato-init: a newer one installed meanwhile
	// is for the next start.
	socketPath = runDir + "/termd.sock"
	userDir    = runDir + "/user"
	envFile    = userDir + "/env.sh"
)

var reservedPorts = []uint16{53, relayPort}

// relayFiles is the number of the first file the relay inherits, far from
// those the Go runtime has open when boot execs it.
const relayFiles = 100

// Main runs one command of iwato-init.
func Main(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: iwato-init boot|worker|bridge|limits|install|collect|adopt")
	}
	switch cmd, args := args[0], args[1:]; cmd {
	case "boot":
		return boot(args)
	case "workload":
		return workload(args)
	case "termd":
		return serveTermd(args)
	case "relay":
		return relay(args)
	case "bridge":
		return bridge(args)
	case "worker":
		return worker(args)
	case "worker-box":
		return workerBox(args)
	case "worker-serve":
		return workerServe(args)
	case "limits":
		return limits(args)
	case "sftp":
		return rootsftp.Serve("/", os.Stdin, os.Stdout)
	case "install": // the installer container: install DIR ID
		if len(args) != 2 {
			return errors.New("usage: iwato-init install DIR ID")
		}
		b, err := os.ReadFile("/proc/self/exe")
		if err != nil {
			return err
		}
		return Install(args[0], args[1], b)
	case "adopt": // adopt DIR UID
		if len(args) != 2 {
			return errors.New("usage: iwato-init adopt DIR UID")
		}
		uid, err := strconv.Atoi(args[1])
		if err != nil || uid <= 0 {
			return fmt.Errorf("invalid user %q", args[1])
		}
		return adopt(args[0], uid)
	case "collect": // collect DIR [ID IN USE]...
		if len(args) < 1 {
			return errors.New("usage: iwato-init collect DIR [ID]...")
		}
		removed, err := Collect(args[0], args[1:])
		for _, id := range removed {
			fmt.Println(id)
		}
		return err
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
}

type pathList []string

func (l *pathList) String() string     { return strings.Join(*l, ":") }
func (l *pathList) Set(s string) error { *l = append(*l, s); return nil }

// options are the container's arguments, fixed when it is created, and what
// boot passes on.
type options struct {
	id       Identity
	writable pathList
	shell    string
	network  bool
	child    int
	guarded  bool     // a worker's (guard.go)
	outside  pathList // checkGuarded's
	closed   bool     // a worker's whose provider lets nothing out (closed.go)
}

func parse(cmd string, args []string) (options, error) {
	var o options
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	f.StringVar(&o.id.User, "user", "dev", "the user's name")
	f.IntVar(&o.id.UID, "uid", 0, "the user's id")
	f.IntVar(&o.id.GID, "gid", 0, "the user's group")
	f.StringVar(&o.id.Home, "home", "/home/dev", "the user's home")
	f.Var(&o.writable, "writable", "another folder the user may write to (repeated)")
	f.StringVar(&o.shell, "shell", "", "(from boot)")
	f.BoolVar(&o.network, "network", false, "(from boot)")
	f.IntVar(&o.child, "child", 0, "(from boot)")
	f.BoolVar(&o.guarded, "guarded", false, "(from worker)")
	f.Var(&o.outside, "outside", "(from worker)")
	f.BoolVar(&o.closed, "closed", false, "(from worker)")
	if err := f.Parse(args); err != nil {
		return o, err
	}
	if f.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q", f.Arg(0))
	}
	for _, p := range o.writable {
		if !filepath.IsAbs(p) {
			return o, fmt.Errorf("%q is not absolute", p)
		}
	}
	return o, nil
}

func (o options) args(cmd string) []string {
	a := []string{cmd, "-user", o.id.User, "-uid", strconv.Itoa(o.id.UID), "-gid", strconv.Itoa(o.id.GID), "-home", o.id.Home, "-shell", o.shell}
	if o.network {
		a = append(a, "-network")
	}
	if o.guarded {
		a = append(a, "-guarded")
	}
	if o.closed {
		a = append(a, "-closed")
	}
	for _, p := range o.writable {
		a = append(a, "-writable", p)
	}
	for _, p := range o.outside {
		a = append(a, "-outside", p)
	}
	return a
}

func boot(args []string) error {
	o, err := parse("boot", args)
	if err != nil {
		return err
	}
	if err := o.id.check(); err != nil {
		return err
	}
	if os.Getpid() != 1 || os.Getuid() != 0 {
		return errors.New("boot is for a container's first process, as root")
	}
	noCoreDumps()
	runtime.LockOSThread() // what it execs has only what this thread keeps
	if err := errors.Join(makeGroups(), dropAdmin()); err != nil {
		return err
	}
	self, err := os.Executable() // its links resolved: this version's path
	if err != nil {
		return err
	}
	if o.shell, err = o.id.register("/etc", func(p string) bool { _, err := os.Stat(p); return err == nil }); err != nil {
		return err
	}
	if err := o.id.ensureHome(); err != nil {
		return err
	}
	for _, p := range o.writable {
		if err := o.id.own(p); err != nil { // it may only not be writable
			fmt.Fprintln(os.Stderr, "iwato-init:", err)
		}
	}
	if err := makeRunDir(o.id, self); err != nil {
		return err
	}
	config, err := readConfig(ConfigPath, 0)
	if err != nil {
		return err
	}
	var files []*os.File // the relay's, after stopW
	if config != nil {
		if err := setLimits(config.CPUs, config.MemoryGiB); err != nil {
			return fmt.Errorf("the limits: %w", err)
		}
		o.network = true
		if err := errors.Join(addAddress(), redirect(), addRoute()); err != nil {
			return fmt.Errorf("the network needs CAP_NET_ADMIN and nftables: %w", err)
		}
		if err := installCA(config.CA, systemBundles, caFile, bundleFile); err != nil {
			return err
		}
		if files, err = listenNetwork(*config); err != nil {
			return err
		}
		// In place: the engine mounts the file.
		if err := os.WriteFile("/etc/resolv.conf", []byte("nameserver 127.0.0.53\n"), 0o644); err != nil {
			return err
		}
	}
	sock, err := listenRoot(socketPath, BridgeID)
	if err != nil {
		return err
	}
	// termd stops when the writing end closes.
	stopR, stopW, err := os.Pipe()
	if err != nil {
		return err
	}
	child := exec.Command(self, o.args("workload")...)
	child.Dir = "/"
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	child.ExtraFiles = []*os.File{sock, stopR} // 3 and 4
	if err := child.Start(); err != nil {
		return err
	}
	sock.Close()
	stopR.Close()

	if err := errors.Join(dropAllBounding(), DropTo(RelayID, RelayID)); err != nil {
		return err
	}
	for i, f := range append([]*os.File{stopW}, files...) {
		if fd, err := unix.FcntlInt(f.Fd(), unix.F_DUPFD, relayFiles+i); err != nil {
			return err
		} else if fd != relayFiles+i {
			return fmt.Errorf("file %d is taken", relayFiles+i)
		}
	}
	args = []string{self, "relay", "-child", strconv.Itoa(child.Process.Pid)}
	if o.network {
		args = append(args, "-network")
	}
	return unix.Exec(self, args, []string{})
}

// listenNetwork opens the relay's files: its config, then its sockets.
func listenNetwork(c Config) ([]*os.File, error) {
	configR, configW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(relayConfig{Sandbox: c.Sandbox, Secret: c.Secret, Run: rand.Text()})
	if err != nil {
		return nil, err
	}
	if len(b) > 4096 { // what a pipe takes with no reader yet
		return nil, errors.New("the sandbox's id or secret is too long")
	}
	if _, err := configW.Write(b); err != nil {
		return nil, err
	}
	configW.Close()
	files := []*os.File{configR}
	udp, err := net.ListenPacket("udp4", dnsAddr)
	if err != nil {
		return nil, err
	}
	f, err := udp.(*net.UDPConn).File()
	if err != nil {
		return nil, err
	}
	udp.Close()
	files = append(files, f)
	for _, addr := range []string{dnsAddr, netip.AddrPortFrom(relayAddr, relayPort).String()} {
		ln, err := net.Listen("tcp4", addr)
		if err != nil {
			return nil, err
		}
		if f, err = ln.(*net.TCPListener).File(); err != nil {
			return nil, err
		}
		ln.Close()
		files = append(files, f)
	}
	return files, nil
}

// serveNetwork serves what listenNetwork opened.
func serveNetwork() error {
	file := func(i int) *os.File { return os.NewFile(uintptr(relayFiles+1+i), "network") }
	config := file(0)
	var c relayConfig
	err := json.NewDecoder(config).Decode(&c)
	config.Close()
	if err != nil {
		return err
	}
	n := newNetwork(openNetd(netproto.SocketPath, NetdID, c))
	f := file(1)
	udp, err := net.FilePacketConn(f)
	f.Close()
	if err != nil {
		return err
	}
	go n.names.serveUDP(udp)
	resolve := func(c *net.TCPConn) { n.names.serveTCP(c) }
	for i, serve := range []func(*net.TCPConn){resolve, n.outbound} {
		f := file(2 + i)
		ln, err := net.FileListener(f)
		f.Close()
		if err != nil {
			return err
		}
		go n.accept(ln, serve)
	}
	return nil
}

// noCoreDumps: WSLc pipes every dump to a file on the Windows host whatever
// RLIMIT_CORE says. Children keep the filter, and the user cannot change it
// (/proc is not writable to them).
func noCoreDumps() {
	if err := os.WriteFile("/proc/self/coredump_filter", []byte("0"), 0); err != nil {
		fmt.Fprintln(os.Stderr, "iwato-init:", err)
	}
}

// makeRunDir makes runDir anew: WSLc keeps /run across a stop and start.
func makeRunDir(id Identity, self string) error {
	if err := os.MkdirAll("/run", 0o755); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat("/run", &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0 || st.Mode&0o022 != 0 {
		return errors.New("the image's /run is not a folder only root can write to")
	}
	if err := os.RemoveAll(runDir); err != nil {
		return err
	}
	for _, d := range []struct {
		path     string
		mode     uint32
		uid, gid int
	}{{runDir, 0o755, 0, 0}, {userDir, 0o700, id.UID, id.GID}} {
		if err := os.Mkdir(d.path, 0o700); err != nil {
			return err
		}
		if err := unix.Chmod(d.path, d.mode); err != nil {
			return err
		}
		if err := os.Chown(d.path, d.uid, d.gid); err != nil {
			return err
		}
	}
	return os.Symlink(self, InitPath)
}

// listenRoot listens at path as this process's user, which connecting peers
// see, and lets only owner connect.
func listenRoot(path string, owner int) (*os.File, error) {
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	defer ln.Close()
	ln.SetUnlinkOnClose(false)
	if err := unix.Chmod(path, 0o600); err != nil {
		return nil, err
	}
	if err := os.Chown(path, owner, 0); err != nil {
		return nil, err
	}
	return ln.File()
}

func workload(args []string) error {
	o, err := parse("workload", args)
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	if err := writeGroup(BoxGroup+"/cgroup.procs", "0"); err != nil {
		return err
	}
	if err := errors.Join(dropAllBounding(), DropTo(o.id.UID, o.id.GID)); err != nil {
		return err
	}
	paths := slices.Concat([]string{o.id.Home, "/tmp", "/var/tmp", "/dev/shm", "/dev/pts", userDir}, devices(), o.writable)
	if err := restrictWrites(paths); err != nil {
		return err
	}
	if err := restrictCalls(); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	for _, fd := range []int{3, 4} {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
			return err
		}
	}
	return unix.Exec(self, append([]string{self}, o.args("termd")...), o.environ(os.Environ()))
}

// environ is the image's environment as the user's.
func (o options) environ(image []string) []string {
	var set []string
	if o.network {
		set = append(set, trustEnv...)
	}
	set = append(set, "HOME="+o.id.Home, "USER="+o.id.User, "LOGNAME="+o.id.User, "SHELL="+o.shell)
	path := false
	out := slices.DeleteFunc(slices.Clone(image), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		path = path || name == "PATH"
		return slices.ContainsFunc(set, func(s string) bool { return strings.HasPrefix(s, name+"=") })
	})
	if !path {
		set = append(set, "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	}
	return append(out, set...)
}

func serveTermd(args []string) error {
	o, err := parse("termd", args)
	if err != nil {
		return err
	}
	// Not for the user's programs, which start from here.
	unix.CloseOnExec(3)
	unix.CloseOnExec(4)
	if err := errors.Join(CheckSelf(o.id.UID, o.id.GID, true), checkBounding()); err != nil {
		return err
	}
	if o.guarded {
		if err := checkGuarded(o.outside); err != nil {
			return err
		}
	}
	if o.closed {
		if err := checkClosed(); err != nil {
			return err
		}
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return err
	}
	f := os.NewFile(3, "termd.sock")
	ln, err := net.FileListener(f)
	f.Close()
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		_, _ = io.Copy(io.Discard, os.NewFile(4, "stop"))
		stop()
	}()
	return termd.ServeListener(ctx, ln.(*net.UnixListener), termd.Options{
		PeerUID: BridgeID, SFTP: []string{self, "sftp"}, EnvFile: envFile, Environ: os.Environ(), ReservedPorts: reservedPorts,
	})
}

// stopWait is shorter than the engine's wait before it kills (10 s).
const stopWait = 9 * time.Second

// relay is PID 1 from then on: it takes over the processes whose parents
// ended. The container ends with termd, whose terminals would be lost anyway.
func relay(args []string) error {
	stopped, ended := make(chan os.Signal, 1), make(chan os.Signal, 1)
	signal.Notify(stopped, syscall.SIGTERM, syscall.SIGINT)
	signal.Notify(ended, syscall.SIGCHLD)
	o, err := parse("relay", args)
	if err != nil {
		return err
	}
	if err := errors.Join(CheckSelf(RelayID, RelayID, false), checkBounding()); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return err
	}
	if o.network {
		if err := serveNetwork(); err != nil {
			return err
		}
	}
	return supervise(o.child, os.NewFile(relayFiles, "stop"), stopped, ended)
}

func supervise(child int, stop io.Closer, stopped, ended <-chan os.Signal) error {
	stopping := false
	var late <-chan time.Time
	for {
		for {
			var ws unix.WaitStatus
			pid, err := unix.Wait4(-1, &ws, unix.WNOHANG, nil)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if pid <= 0 {
				break
			}
			if pid != child {
				continue
			}
			if stopping && ws.Exited() && ws.ExitStatus() == 0 {
				return nil
			}
			return fmt.Errorf("the terminal daemon ended (status %#x)", uint32(ws))
		}
		select {
		case <-ended:
		case <-stopped:
			if !stopping {
				stopping, late = true, time.After(stopWait)
				stop.Close()
			}
		case <-late:
			return errors.New("the terminal daemon did not stop in time")
		}
	}
}
