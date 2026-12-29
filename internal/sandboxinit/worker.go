//go:build linux

package sandboxinit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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

	"golang.org/x/sys/unix"

	wk "iwato/internal/worker"
)

// WorkerConfig is the variable with a worker's configuration (worker.Config).
const WorkerConfig = "IWATO_WORKER"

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
	config := os.Getenv(WorkerConfig)
	var c wk.Config
	if err := json.Unmarshal([]byte(config), &c); err != nil || c.Port == 0 {
		return errors.New(WorkerConfig + " is not a worker's configuration") // it has a key: no details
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
	if len(config) > 4096 { // what a pipe takes with no reader yet
		return errors.New(WorkerConfig + " is too long")
	}
	if _, err := io.WriteString(configW, config); err != nil {
		return err
	}
	configW.Close()
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(int(c.Port)))
	if err != nil {
		return err
	}
	port, err := ln.(*net.TCPListener).File()
	if err != nil {
		return err
	}
	ln.Close()

	o.outside = reachable(outsideProbes)
	child := exec.Command(self, o.args("worker-box")...)
	child.Dir = "/"
	child.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, WorkerConfig+"=") })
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
	if err := restrictCalls(); err != nil {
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
// ends, so does the container.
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
	failed := make(chan error, 2)
	go func() {
		listener, err := takeListener(relayFiles + 1)
		if err == nil {
			err = giveSockets(listener)
		}
		failed <- err
	}()
	var c wk.Config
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
	go func() {
		failed <- c.Serve(ln, func(rw io.ReadWriteCloser) { _ = serveBridge(rw, socketPath, 0) })
	}()
	go func() { failed <- supervise(o.child, os.NewFile(relayFiles, "stop"), stopped, ended) }()
	return <-failed
}
