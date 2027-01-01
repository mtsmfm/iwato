//go:build linux

package sandboxinit

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "golang.org/x/crypto/x509roots/fallback" // for images without CAs
	"golang.org/x/sys/unix"

	"iwato/internal/mux"
	wk "iwato/internal/worker"
)

// WorkerConfig is the variable with a worker's configuration (worker.Config).
const WorkerConfig = "IWATO_WORKER"

// workerEnv are the variables the worker's programs get of the container's.
// The others may be the provider's, with a key for the machine.
var workerEnv = []string{"PATH", "LANG", "TZ", "LD_LIBRARY_PATH", "NVIDIA_VISIBLE_DEVICES", "NVIDIA_DRIVER_CAPABILITIES", "CUDA_HOME"}

// served is what worker leaves to workerServe.
type served struct {
	Config wk.Config
	// Vast.ai's: the key that can delete this instance, and its id.
	Instance, InstanceKey string
	// Neighbours listened in the container at the start.
	Neighbours []string
}

const neighbourCheck = time.Second

// outsideProbes are asked by a worker's boot: one that answers it must not
// answer the worker's programs.
var outsideProbes = []string{"1.1.1.1:443", "8.8.8.8:443"}

// worker is the first process of a rented container, as root (ADR 0053). As
// boot, it starts the user's side and execs what serves it: worker-serve, as
// BridgeID, which has the tunnel and gives worker-box its sockets.
func worker(args []string) error {
	o, err := parse("worker", args)
	if err != nil {
		return err
	}
	if err := o.id.check(); err != nil {
		return err
	}
	if os.Getuid() != 0 {
		return errors.New("worker starts as root")
	}
	c, err := wk.ParseConfig(os.Getenv(WorkerConfig))
	if err != nil {
		return fmt.Errorf("%s: %w", WorkerConfig, err)
	}
	others, err := listening()
	if err != nil {
		return err
	}
	left, err := json.Marshal(served{Config: c, Neighbours: others, Instance: os.Getenv("CONTAINER_ID"), InstanceKey: os.Getenv("CONTAINER_API_KEY")})
	if err != nil {
		return err
	}
	runtime.LockOSThread() // what it execs has only what this thread keeps
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if o.shell, err = o.id.register("/etc", func(p string) bool { _, err := os.Stat(p); return err == nil }); err != nil {
		return err
	}
	if err := errors.Join(o.id.ensureHome(), makeRunDir(o.id, self)); err != nil {
		return err
	}
	sock, err := listenRoot(socketPath, BridgeID)
	if err != nil {
		return err
	}
	stopR, stopW, err := os.Pipe()
	if err != nil {
		return err
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	ours, theirs := os.NewFile(uintptr(pair[0]), "guard"), os.NewFile(uintptr(pair[1]), "guard")
	configR, configW, err := os.Pipe()
	if err != nil {
		return err
	}
	if len(left) > 4096 { // what a pipe takes with no reader yet
		return errors.New("the configuration is too long")
	}
	if _, err := configW.Write(left); err != nil {
		return err
	}
	configW.Close()
	listen := net.ListenConfig{Control: wk.ShortQueue}
	listen.SetMultipathTCP(false) // its connections would not inherit the option
	ln, err := listen.Listen(context.Background(), "tcp", ":"+strconv.Itoa(int(c.Port)))
	if err != nil {
		return err
	}
	port, err := ln.(*net.TCPListener).File()
	if err != nil {
		return err
	}
	ln.Close()

	o.outside = append(reachable(outsideProbes), others...)
	child := exec.Command(self, o.args("worker-box")...)
	child.Dir = "/"
	child.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return !slices.Contains(workerEnv, name)
	})
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	child.ExtraFiles = []*os.File{sock, stopR, theirs} // 3, 4 and 5
	if err := child.Start(); err != nil {
		return err
	}
	for _, f := range child.ExtraFiles {
		f.Close()
	}
	if err := errors.Join(dropAllBounding(), DropTo(BridgeID, BridgeID)); err != nil {
		return err
	}
	for i, f := range []*os.File{stopW, ours, configR, port} {
		if fd, err := unix.FcntlInt(f.Fd(), unix.F_DUPFD, relayFiles+i); err != nil {
			return err
		} else if fd != relayFiles+i {
			return fmt.Errorf("file %d is taken", relayFiles+i)
		}
	}
	return unix.Exec(self, []string{self, "worker-serve", "-child", strconv.Itoa(child.Process.Pid)}, []string{})
}

// listening are the container's TCP listeners, none of them Iwato's yet. The
// worker's programs reach the loopback, and one there may pass on what it gets,
// as Docker's name server does: they are kept from its ports (avoidPorts).
func listening() ([]string, error) {
	v4, err := os.ReadFile("/proc/net/tcp")
	if err != nil {
		return nil, err
	}
	v6, err := os.ReadFile("/proc/net/tcp6")
	if err != nil && !errors.Is(err, os.ErrNotExist) { // without IPv6
		return nil, err
	}
	out := listeners(string(v4) + string(v6))
	if slices.ContainsFunc(out, func(s string) bool { return strings.HasPrefix(s, dockerDNS.String()+":") }) {
		out = append(out, netip.AddrPortFrom(dockerDNS, 53).String())
	}
	return out, nil
}

// newNameServer returns once Docker's name server listens on a port that is not
// among known, as after a restart of the engine: nothing keeps the programs from
// that one.
func newNameServer(known []string) error {
	for ; ; time.Sleep(neighbourCheck) {
		now, err := listening()
		if err != nil {
			return err
		}
		for _, s := range now {
			if strings.HasPrefix(s, dockerDNS.String()+":") && !slices.Contains(known, s) {
				return fmt.Errorf("the container has a new name server, %s", s)
			}
		}
	}
}

func listeners(proc string) (out []string) {
	for line := range strings.Lines(proc) {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" { // TCP_LISTEN
			continue
		}
		host, port, _ := strings.Cut(f[1], ":")
		ip, _ := hex.DecodeString(host)
		n, err := strconv.ParseUint(port, 16, 16)
		for i := 0; i+4 <= len(ip); i += 4 {
			slices.Reverse(ip[i : i+4]) // words in the machine's order
		}
		a, ok := netip.AddrFromSlice(ip)
		if err != nil || !ok {
			continue
		}
		at := []netip.Addr{a.Unmap()}
		if a.Unmap().IsUnspecified() { // IPv6's hears IPv4 too
			at = []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1}), netip.IPv6Loopback()}
		}
		for _, a := range at {
			out = append(out, netip.AddrPortFrom(a, uint16(n)).String())
		}
	}
	return out
}

func reachable(addrs []string) []string {
	ok := make([]bool, len(addrs))
	var wait sync.WaitGroup
	for i, a := range addrs {
		wait.Go(func() {
			if c, err := net.DialTimeout("tcp", a, 3*time.Second); err == nil {
				c.Close()
				ok[i] = true
			}
		})
	}
	wait.Wait()
	var out []string
	for i, a := range addrs {
		if ok[i] {
			out = append(out, a)
		}
	}
	return out
}

// workerBox takes on the limits and becomes termd. Writing is up to the files'
// owners: the container is the worker's alone, and goes with it.
func workerBox(args []string) error {
	o, err := parse("worker-box", args)
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	if err := errors.Join(dropAllBounding(), DropTo(o.id.UID, o.id.GID)); err != nil {
		return err
	}
	if err := errors.Join(avoidPorts(neighbours(o.outside)), restrictCalls()); err != nil {
		return err
	}
	if err := guardSockets(5); err != nil {
		return err
	}
	unix.CloseOnExec(5)
	for _, fd := range []int{3, 4} {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
			return err
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	o.guarded = true
	return unix.Exec(self, append([]string{self}, o.args("termd")...), o.environ(os.Environ()))
}

// workerServe has the tunnel and the sockets of worker-box's programs. When it
// ends, so does the container: with termd, or once the lease is over.
func workerServe(args []string) error {
	stopped, ended := make(chan os.Signal, 1), make(chan os.Signal, 1)
	signal.Notify(stopped, syscall.SIGTERM, syscall.SIGINT)
	signal.Notify(ended, syscall.SIGCHLD)
	o, err := parse("worker-serve", args)
	if err != nil {
		return err
	}
	if err := errors.Join(CheckSelf(BridgeID, BridgeID, false), checkBounding()); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return err
	}
	for i := range 4 {
		unix.CloseOnExec(relayFiles + i)
	}
	failed := make(chan error, 5)
	go func() {
		listener, err := takeListener(relayFiles + 1)
		if err == nil {
			err = giveSockets(listener)
		}
		failed <- err
	}()
	var c served
	f := os.NewFile(relayFiles+2, "config")
	err = json.NewDecoder(f).Decode(&c)
	f.Close()
	if err != nil {
		return errors.New("the worker's configuration cannot be read")
	}
	f = os.NewFile(relayFiles+3, "port")
	ln, err := net.FileListener(f)
	f.Close()
	if err != nil {
		return err
	}
	lease := wk.NewLeased()
	go func() {
		failed <- c.Config.Serve(ln, func(rw io.ReadWriteCloser) {
			lease.Serve(rw, func(st *mux.Stream) { toDaemon(st, socketPath, 0) })
		})
	}()
	go func() {
		<-lease.Over
		failed <- nil
	}()
	go func() { failed <- newNameServer(c.Neighbours) }()
	go func() { failed <- supervise(o.child, os.NewFile(relayFiles, "stop"), stopped, ended) }()
	err = <-failed
	// Whatever ended it: most providers delete a machine whose program ended.
	if c.InstanceKey != "" {
		deleteInstance(c.Instance, c.InstanceKey)
	}
	return err
}

// deleteInstance returns when Vast.ai has deleted this instance, which it does
// not do for one whose program ended, or refuses to: Iwato then deletes it.
func deleteInstance(id, key string) {
	client := &http.Client{Timeout: 30 * time.Second}
	for ; ; time.Sleep(time.Minute) {
		q, err := http.NewRequest(http.MethodDelete, "https://console.vast.ai/api/v0/instances/"+url.PathEscape(id)+"/", nil)
		if err != nil {
			return
		}
		q.Header.Set("Authorization", "Bearer "+key)
		res, err := client.Do(q)
		if err != nil {
			fmt.Fprintln(os.Stderr, "iwato-init: deleting the instance:", err)
			continue
		}
		res.Body.Close()
		if res.StatusCode < 300 {
			return
		}
		fmt.Fprintln(os.Stderr, "iwato-init: deleting the instance:", res.Status)
		if res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests {
			return
		}
	}
}
