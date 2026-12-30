//go:build linux

package sandboxinit

import (
	"errors"
	"io"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"

	"iwato/internal/mux"
	"iwato/internal/termd"
)

// bridge carries the streams of its stdin and stdout (internal/mux), each to a
// connection of its own to termd. The engine starts it outside the workload's
// limits, so it takes on stricter ones: it writes no file.
func bridge(args []string) error {
	if len(args) == 0 {
		noCoreDumps()
		runtime.LockOSThread()
		if err := errors.Join(noNewPrivs(), restrictWrites(nil), restrictCalls()); err != nil {
			return err
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		return unix.Exec(self, []string{self, "bridge", "limited"}, []string{})
	}
	if err := CheckSelf(BridgeID, BridgeID, true); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return err
	}
	return serveBridge(stdio{}, socketPath, 0)
}

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { return errors.Join(os.Stdin.Close(), os.Stdout.Close()) }

// goneGrace is how long what a client sent last has to go out once it left.
const goneGrace = 10 * time.Second

func serveBridge(rw io.ReadWriteCloser, socket string, owner int) error {
	return mux.Serve(rw, func(st *mux.Stream) { toDaemon(st, socket, owner) })
}

func toDaemon(st *mux.Stream, socket string, owner int) {
	c, err := termd.DialSocket(socket, owner)
	if err != nil {
		_ = termd.WriteJSON(st, termd.KindError, termd.Error{Code: termd.ErrUnavailable, Message: err.Error()})
		_ = st.CloseWrite()
		_, _ = io.Copy(io.Discard, st) // the client closes once it read that
		return
	}
	defer c.Close()
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-st.Done():
			_ = c.SetDeadline(time.Now().Add(goneGrace))
		case <-ended:
		}
	}()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_, err := io.Copy(c, st)
		if errors.Is(err, mux.ErrClosed) {
			c.Close()
		} else if err == nil {
			_ = c.CloseWrite()
		} // else termd closed: its last bytes are still to be read
	}()
	_, _ = io.Copy(st, c)
	_ = st.CloseWrite()
	<-sent
}
