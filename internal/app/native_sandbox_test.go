//go:build linux && !uitest

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"iwato/internal/hostterm"
	"iwato/internal/ingress"
	"iwato/internal/mux"
	"iwato/internal/native"
	"iwato/internal/netd"
	"iwato/internal/sandboxinit"
	"iwato/internal/termd"
	"iwato/internal/termsync"
)

// The test binary is also the bridge into a sandbox.
func init() {
	socket := os.Getenv("IWATO_TEST_BRIDGE")
	if socket == "" {
		return
	}
	_ = mux.Serve(struct {
		io.Reader
		io.WriteCloser
	}{os.Stdin, os.Stdout}, func(st *mux.Stream) {
		c, err := net.Dial("unix", socket)
		if err != nil {
			return
		}
		go func() { <-st.Done(); c.Close() }()
		go func() { _, _ = io.Copy(c, st); _ = c.(*net.UnixConn).CloseWrite() }()
		_, _ = io.Copy(st, c)
		_ = st.CloseWrite()
		<-st.Done()
	})
	os.Exit(0)
}

// liveRuntime is a sandbox without its container: a real daemon with the real
// way into it.
type liveRuntime struct {
	*native.Runtime
	*testing.T
	f         *fakeNetd
	dir, home string
	mu        sync.Mutex
	netd      string
	next      string // the netd of the next EnsureNetd
	box       *native.Box
	config    sandboxinit.Config
	running   bool
	stop      func()
	fail      error // of the next start
	removed   bool
	adopted   int
}

func newLive(t *testing.T, f *fakeNetd) *liveRuntime {
	if os.Getuid() == 0 {
		t.Skip("the daemon serves no root")
	}
	dir, err := os.MkdirTemp("", "iwato") // short enough for a socket's path
	if err != nil {
		t.Fatal(err)
	}
	l := &liveRuntime{T: t, f: f, dir: dir, home: t.TempDir(), next: "1"}
	l.Runtime = native.New(native.Options{Run: l, Prefix: "x", Owner: "me", Command: func(...string) *exec.Cmd {
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "IWATO_TEST_BRIDGE="+dir+"/s")
		return c
	}})
	t.Cleanup(func() { l.halt(); os.RemoveAll(dir) })
	return l
}

func (l *liveRuntime) halt() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running {
		l.running = false
		l.stop()
	}
}

// Run is the engine's answer to native.Runtime.
func (l *liveRuntime) Run(_ context.Context, _ []byte, args ...string) ([]byte, error) {
	if args[1] != "inspect" {
		return nil, fmt.Errorf("unexpected %q", args)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return fmt.Appendf(nil, `[{"Id": "b", "Labels": {"iwato.owner": "me", "iwato.sandbox": "dev"}, "State": {"Running": %v}}]`, l.running), nil
}

func (l *liveRuntime) Ask(ctx context.Context, q netd.Request) (netd.Answer, error) {
	return l.f.Ask(ctx, q)
}
func (l *liveRuntime) Install(context.Context) error   { return nil }
func (l *liveRuntime) Collect(context.Context) error   { return nil }
func (l *liveRuntime) RemoveAll(context.Context) error { l.removed = true; return nil }

func (l *liveRuntime) Adopt(_ context.Context, _ string, uid int) error { l.adopted = uid; return nil }

func (l *liveRuntime) EnsureNetd(context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.netd = l.next
	return nil
}

func (l *liveRuntime) NetdID() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.netd
}

func (l *liveRuntime) CreateBox(_ context.Context, b native.Box) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.box = &b
	return nil
}

func (l *liveRuntime) StartBox(ctx context.Context, _ string, c sandboxinit.Config) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.fail; err != nil {
		l.fail = nil
		return err
	}
	if l.running {
		return nil
	}
	_ = os.Remove(l.dir + "/s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: l.dir + "/s", Net: "unix"})
	if err != nil {
		return err
	}
	run, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := termd.ServeListener(run, ln, termd.Options{PeerUID: os.Getuid(), SFTP: []string{"/bin/false"}, EnvFile: filepath.Join(l.dir, "env.sh"),
			Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + l.home, "SHELL=/bin/sh"}}); err != nil {
			l.Error(err)
		}
	}()
	l.config, l.running, l.stop = c, true, func() { cancel(); <-done }
	return nil
}

func (l *liveRuntime) SetLimits(context.Context, string, int, int) (native.LimitsResult, error) {
	return native.LimitsResult{}, nil
}

func (l *liveRuntime) StopBox(context.Context, string) error { l.halt(); return nil }
func (l *liveRuntime) RemoveBox(context.Context, string) error {
	l.halt()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.box = nil
	return nil
}

func (l *liveRuntime) Box(context.Context, string) (native.BoxState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.box == nil {
		return native.BoxState{}, nil
	}
	return native.BoxState{ID: "b", Running: l.running, ImageID: "old"}, nil
}

// The scripts name the home by its path in a sandbox.
func (l *liveRuntime) inHome(cmd []string) []string {
	cmd = slices.Clone(cmd)
	for i := range cmd {
		cmd[i] = strings.ReplaceAll(cmd[i], homeDir, l.home)
	}
	return cmd
}

func (l *liveRuntime) RunIn(ctx context.Context, name string, o termd.Run) (*native.Process, error) {
	o.Cmd = l.inHome(o.Cmd)
	return l.Runtime.RunIn(ctx, name, o)
}

func (l *liveRuntime) Attach(ctx context.Context, name string, o termd.Open) (*hostterm.Held, error) {
	o.Cmd = l.inHome(o.Cmd)
	return l.Runtime.Attach(ctx, name, o)
}

// TestNativeSandbox: a sandbox's life with its terminals, over a restart of Iwato
// and of the engine.
func TestNativeSandbox(t *testing.T) {
	n, f := newNative(t)
	l := newLive(t, f)
	volumes := map[string]map[string]string{}
	c := testConfig()
	e := &Engine{config: c, run: func(_ context.Context, a ...string) ([]byte, error) {
		name := a[len(a)-1]
		switch a[0] + " " + a[1] {
		case "image inspect":
			return []byte(`[{"Id": "new"}]`), nil
		case "volume create":
			volumes[name] = map[string]string{}
		case "volume remove":
			delete(volumes, name)
		case "volume list":
			return nil, nil
		case "volume inspect":
			if volumes[name] == nil {
				return []byte("[]"), exec.Command("false").Run()
			}
			return fmt.Appendf(nil, `[{"Name": %q, "Driver": "vhd", "Labels": {%q: %q}}]`, name, ownerKey, c.Instance), nil
		default:
			return nil, fmt.Errorf("unexpected %q", a)
		}
		return nil, nil
	}}
	w, ctx := newSandbox("dev"), t.Context()
	w.Providers, w.CPUs = []string{"gh", "gone"}, 3
	open := func() *Native {
		n := &Native{rt: l, e: e, dir: filepath.Dir(n.rec.path), store: n.store, rec: newRecords(filepath.Dir(n.rec.path)), sandboxes: func() []Sandbox { return []Sandbox{w} }, ready: make(chan struct{})}
		n.workers = newWorkers(n.dir, nativeWorkers{n}, nil)
		return n
	}
	eventually := func(what string, ok func() bool) {
		t.Helper()
		for range 500 {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal(what)
	}
	state := func(n *Native, want string) {
		t.Helper()
		if s := n.Status(ctx, w); s.State != want {
			t.Errorf("%+v, not %s", s, want)
		}
	}

	n = open()
	if s := n.Status(ctx, w); s.State != "not-created" || s.Detail == "" {
		t.Errorf("before the preparation: %+v", s)
	}
	n.Prepare(ctx)
	state(n, "not-created")
	if err := n.CreateProvider(ctx, "gh", githubProfileID, map[string]string{"GH_TOKEN": "a-token"}, nil); err != nil {
		t.Fatal(err)
	}
	l.fail = errors.New("no")
	if err := n.Start(ctx, w); err == nil {
		t.Error("a failed start is not told")
	}
	state(n, "stopped")
	if err := n.Start(ctx, w); err != nil {
		t.Fatal(err)
	}
	if s := n.Status(ctx, w); s.State != "running" || !s.ImageOutdated {
		t.Errorf("%+v", s)
	}
	if b := l.box; b.UID != firstUID || l.adopted != firstUID || b.Home != homeDir || len(b.Volumes) != 1 || volumes[b.Volumes[0].Name] == nil || b.Volumes[0].Path != homeDir {
		t.Errorf("%+v %v", b, volumes)
	}
	if id, _ := n.rec.of("dev"); l.config != (sandboxinit.Config{Sandbox: id.ID, Secret: id.Secret, CA: id.CA, CPUs: 3}) || len(id.Attached) != 1 {
		t.Errorf("%+v %+v", l.config, id)
	}
	if p, err := n.stored("dev"); err != nil || p.version != 1 || len(p.rules) == 0 || rulesKey(p.rules) != rulesKey(f.rules(t, n, "dev")) {
		t.Error("the first policy:", p, err)
	}

	// The programs have handles, and the home its files.
	k, _ := n.rec.get()
	if out, err := n.RunScript(ctx, w, "echo $GH_TOKEN"); err != nil || strings.TrimSpace(string(out)) == "" || strings.TrimSpace(string(out)) != k.env(k.Sandboxes["dev"])["GH_TOKEN"] {
		t.Errorf("%q %v", out, err)
	}
	if b, err := os.ReadFile(filepath.Join(l.home, termEnvPath)); err != nil || !strings.Contains(string(b), "SCROLL_SPEED") {
		t.Error(err)
	}
	if entries, cut, err := n.IndexFiles(ctx, w, l.home, 100); err != nil || cut || !slices.ContainsFunc(entries, func(e indexEntry) bool { return strings.HasSuffix(e.Path, termEnvPath) }) {
		t.Error(entries, cut, err)
	}
	if _, err := n.DialPort(ctx, "dev", "127.0.0.1", 1); !errors.Is(err, ingress.ErrRefused) {
		t.Error(err)
	}

	// Terminals.
	ended := make(chan string, 10)
	n.OnTerminalEnd(func(s string) { ended <- s })
	if idle, err := n.TerminalsIdle(ctx, w); err != nil || !idle {
		t.Error(idle, err)
	}
	if _, err := n.Attach(ctx, w, TermRef{Name: "two"}, 80, 24); !errors.Is(err, errTerminalEnded) {
		t.Error(err)
	}
	term, err := n.Attach(ctx, w, TermRef{Name: mainTerm}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, term) }()
	if err := errors.Join(termsync.WriteMessage(term, termsync.KindHello, termsync.Hello(80, 24)), termsync.WriteMessage(term, termsync.KindInput, []byte("echo a$((1+1))b; pwd\n"))); err != nil {
		t.Fatal(err)
	}
	screen := func(n *Native) string {
		s := n.session("dev", mainTerm)
		if s == nil {
			return ""
		}
		_, _, lines := s.Screen()
		return strings.Join(lines, "\n")
	}
	eventually("no output", func() bool {
		return strings.Contains(screen(n), "a2b") && strings.Contains(screen(n), "/"+workDir)
	})
	if names, outdated, multi, err := n.Terminals(ctx, w); err != nil || !slices.Equal(names, []string{mainTerm}) || len(outdated) != 0 || !multi {
		t.Error(names, outdated, multi, err)
	}
	if _, ok := n.TerminalStarted(w, mainTerm); !ok {
		t.Error("no start time")
	}

	// Another Iwato has the screen again.
	n.dropTerminals("dev")
	<-ended
	n = open()
	n.OnTerminalEnd(func(s string) { ended <- s })
	n.Prepare(ctx)
	eventually("the terminal is not resumed", func() bool { return strings.Contains(screen(n), "a2b") })
	if err := n.KillTerminal(ctx, w, mainTerm); err != nil {
		t.Error(err)
	}
	if s := <-ended; s != "dev" {
		t.Error(s)
	}
	if idle, err := n.TerminalsIdle(ctx, w); err != nil || !idle {
		t.Error(idle, err)
	}

	// The engine restarted.
	l.halt()
	if err := n.keep(ctx); err != nil {
		t.Error(err)
	}
	state(n, "stopped")
	l.mu.Lock()
	l.next, l.fail = "2", errors.New("not yet")
	l.mu.Unlock()
	f.fail = errors.New("no netd")
	if err := n.keep(ctx); err == nil {
		t.Error("a netd that takes nothing is not told")
	}
	f.fail = nil
	eventually("the sandbox does not start again", func() bool {
		if err := n.keep(ctx); err != nil {
			t.Error(err)
		}
		return n.Status(ctx, w).State == "running"
	})
	l.mu.Lock()
	l.fail = errors.New("busy")
	l.mu.Unlock()
	if err := n.Start(ctx, w); err == nil {
		t.Error("a failed start is not told")
	}
	state(n, "running")
	if err := n.Stop(ctx, w); err != nil {
		t.Error(err)
	}
	n = open()
	n.Prepare(ctx)
	n.wake(ctx, "again")
	state(n, "stopped")

	// Made again, it is the same sandbox.
	id, _ := n.rec.of("dev")
	if err := n.Delete(ctx, w, false); err != nil || len(volumes) != 1 {
		t.Error(err, volumes)
	}
	if ok, err := n.Exists(ctx, w); ok || err != nil {
		t.Error(ok, err)
	}
	if err := n.Start(ctx, newSandbox("dev")); err != nil {
		t.Error(err)
	}
	if again, _ := n.rec.of("dev"); again.ID != id.ID || len(again.Attached) != 1 || l.adopted != firstUID {
		t.Errorf("%+v", again)
	}
	if p, _ := n.stored("dev"); p.version != 1 {
		t.Error("version", p.version)
	}

	warnings := n.Reset(ctx, []Sandbox{w}, func(string, map[string]any, string) {})
	if len(warnings) != 1 || warnings[0].Code != "image_not_ours" || !l.removed || l.box != nil || len(volumes) != 0 {
		t.Error(warnings, l.removed, l.box, volumes)
	}
	if _, err := os.Stat(n.rec.path); !errors.Is(err, os.ErrNotExist) {
		t.Error("the records are left:", err)
	}
	n.Prepare(ctx)
	state(n, "not-created")
}
