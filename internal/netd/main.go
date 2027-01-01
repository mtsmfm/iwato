//go:build linux

package netd

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"iwato/internal/hostcheck"
	"iwato/internal/netproto"
	"iwato/internal/sandboxinit"
)

const (
	stateDir    = "/var/lib/iwato-netd" // a volume of netd's own
	runDir      = "/run/iwato-netd"
	adminSocket = runDir + "/admin.sock"
	socketGlob  = "netd-*.sock"
)

// Main is iwato-netd:
//
//	(none)  the container's process: readies the volumes as root, then execs
//	serve   as NetdID
//	admin   an exec of Iwato's: its standard streams are the admin socket
//
// It serves once Iwato has unlocked it. An update starts the new container next
// to the old one, unlocks it and then stops the old one:
// new connections go to the last one started, and a stopped one carries those
// it has until they end or the engine's stop timeout does. Meanwhile Iwato sends
// it every new state too, and removes it when it refuses one.
func Main(args []string) error {
	log.SetFlags(0) // the engine's log has the time
	switch strings.Join(args, " ") {
	case "":
		return boot()
	case "serve":
		if err := sandboxinit.CheckSelf(sandboxinit.NetdID, sandboxinit.NetdID, false); err != nil {
			return err
		}
		stop, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		defer cancel()
		return run(stop, netproto.Dir, filepath.Join(stateDir, "state.json"), adminSocket)
	case "admin":
		return pipe(adminSocket, os.Stdin, os.Stdout)
	}
	return errors.New("usage: iwato-netd [serve | admin]")
}

func boot() error {
	for _, d := range []struct {
		path string
		gid  int
		mode uint32
	}{
		// The relays may connect to a socket whose name they know, no more. The
		// group is that of the sockets too.
		{netproto.Dir, sandboxinit.RelayID, 0o2710},
		{stateDir, sandboxinit.NetdID, 0o700},
		{runDir, sandboxinit.NetdID, 0o700},
	} {
		if err := os.MkdirAll(d.path, 0o755); err != nil {
			return err
		}
		if err := os.Chown(d.path, sandboxinit.NetdID, d.gid); err != nil {
			return err
		}
		if err := unix.Chmod(d.path, d.mode); err != nil {
			return err
		}
	}
	runtime.LockOSThread()
	if err := sandboxinit.DropTo(sandboxinit.NetdID, sandboxinit.NetdID); err != nil {
		return err
	}
	return unix.Exec("/proc/self/exe", []string{"iwato-netd", "serve"}, os.Environ())
}

// run serves until stop, and then the connections it has until they end.
func run(stop context.Context, dir, state, adminPath string) error {
	s := NewServer()
	a := &admin{server: s, file: state, stop: stop, opened: make(chan struct{}), grants: newGrants(filepath.Join(filepath.Dir(state), "grants"))}
	look := hostcheck.NewLookups()
	go look.Keep(stop)
	s.guard = newGuard(look)
	s.ledger.path = filepath.Join(filepath.Dir(state), "carried.json")
	s.advisor = newAdvisor(filepath.Join(filepath.Dir(state), "proposals"))
	a.grants.owned = s.advisor.setOwner
	if err := errors.Join(os.MkdirAll(a.grants.dir, 0o700), os.MkdirAll(s.advisor.dir, 0o700)); err != nil {
		return err
	}
	_ = os.Remove(adminPath) // an earlier start's
	al, err := net.Listen("unix", adminPath)
	if err != nil {
		return err
	}
	defer al.Close()
	if err := os.Chmod(adminPath, 0o600); err != nil {
		return err
	}
	go a.serve(al)
	select {
	case <-a.opened:
	case <-stop.Done():
		return nil
	}

	ln, err := listenRelays(dir)
	if err != nil {
		return err
	}
	context.AfterFunc(stop, func() { ln.Close() })
	kept := make(chan struct{})
	go func() {
		defer close(kept)
		a.grants.keep(stop)
	}()
	log.Print("serving")
	if err := s.Serve(ln); err != nil {
		return err
	}
	log.Print("stopping: waiting for the open connections")
	s.Wait()
	if _, err := s.carried(); err != nil {
		log.Printf("writing down the workers' traffic: %v", err)
	}
	<-kept // a refresh that is not saved would cost the owner the authorization
	return nil
}

// listenRelays listens on a socket of its own and makes it the one relays use.
func listenRelays(dir string) (*net.UnixListener, error) {
	name := strings.Replace(socketGlob, "*", rand.Text(), 1)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, name), Net: "unix"})
	if err != nil {
		return nil, err
	}
	link := filepath.Join(dir, "."+name)
	err = errors.Join(os.Chmod(filepath.Join(dir, name), 0o660), os.Symlink(name, link))
	if err == nil {
		err = os.Rename(link, netproto.SocketPathIn(dir))
	}
	if err != nil {
		ln.Close()
		return nil, err
	}
	// Those of netds that were killed. One that serves answers.
	old, _ := filepath.Glob(filepath.Join(dir, socketGlob))
	for _, p := range old {
		c, err := net.Dial("unix", p)
		if err == nil {
			c.Close()
		} else if errors.Is(err, syscall.ECONNREFUSED) {
			_ = os.Remove(p)
		}
	}
	return ln, nil
}

func pipe(path string, in io.Reader, out io.Writer) error {
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return fmt.Errorf("netd is not running: %w", err)
	}
	defer c.Close()
	go func() {
		_, _ = io.Copy(c, in)
		_ = c.CloseWrite()
	}()
	_, err = io.Copy(out, c)
	return err
}
