//go:build linux

package worker

import (
	"bytes"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestBootReceive runs the receiving half as an image does: strangers and other
// bytes do not get in or in the way.
func TestBootReceive(t *testing.T) {
	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("no perl")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	to := netip.MustParseAddrPort(ln.Addr().String())
	ln.Close()
	owner, _, err := Pair(to.Port())
	if err != nil {
		t.Fatal(err)
	}
	init := append([]byte("\x1f\x8b"), bytes.Repeat([]byte("iwato"), 500_000)...)
	file := t.TempDir() + "/init.gz"
	args := Boot(to.Port(), init, owner.Worker)[3:]
	args[0] = strings.ReplaceAll(args[0], "/tmp/iwato-init.gz", file)
	cmd := exec.Command("perl", append([]string{"-e"}, args...)...)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var c net.Conn
	for range 100 {
		if c, err = net.Dial("tcp", to.String()); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := owner.Client(t.Context(), c); err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("the tunnel's try: %v after %s", err, time.Since(start))
	}
	// Slow strangers in front of the owner hold it up for seconds only.
	for range 3 {
		if c, err := net.Dial("tcp", to.String()); err == nil {
			defer c.Close()
			_, _ = c.Write([]byte("\x1f\x8b"))
		}
	}
	idle, err := net.Dial("tcp", to.String())
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	start = time.Now()
	other := bytes.Clone(init)
	other[len(other)-1] ^= 1
	if Send(t.Context(), to, other, owner.Worker) == nil {
		t.Error("other bytes were taken")
	}
	if err := Send(t.Context(), to, init, owner.Worker); err != nil || time.Since(start) > 15*time.Second {
		t.Fatal(err, time.Since(start))
	}
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, init) {
		t.Errorf("%d bytes arrived: %v", len(got), err)
	}
}
