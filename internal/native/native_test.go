package native

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"iwato/internal/netd"
)

// engine is as much of an engine's CLI as netd's containers need.
type engine struct {
	mu         sync.Mutex
	n          int
	containers map[string]*fakeContainer // by ID
	volumes    map[string]map[string]string
	network    bool
	sealed     string // the key netd's files are sealed with
	calls      []string
	dials      int
	lines      []net.Conn
	broken     bool   // netd does not answer
	fail       string // this command fails once
	down       bool
}

type fakeContainer struct {
	name     string
	labels   map[string]string
	running  bool
	key      string // unlocked with
	copied   int
	sets     int
	refuses  bool
	older    bool // does not know a field of the views
	stopping bool
	stop     chan struct{} // the stopped one's connections have ended
}

func newEngine() *engine {
	return &engine{containers: map[string]*fakeContainer{}, volumes: map[string]map[string]string{}}
}

func none() ([]byte, error) {
	return []byte("[]"), fmt.Errorf("docker: %w: not found", exec.Command("false").Run())
}

func (e *engine) find(name string) (string, *fakeContainer) {
	for id, c := range e.containers {
		if id == name || c.name == name {
			return id, c
		}
	}
	return "", nil
}

func labelsOf(args []string) map[string]string {
	l := map[string]string{}
	for i, a := range args {
		if a == "--label" {
			k, v, _ := strings.Cut(args[i+1], "=")
			l[k] = v
		}
	}
	return l
}

func (e *engine) Run(_ context.Context, stdin []byte, args ...string) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	last := args[len(args)-1]
	cmd := args[0] + " " + args[1]
	e.calls = append(e.calls, cmd)
	if e.down {
		return []byte("[]"), fmt.Errorf("docker: %w: Cannot connect to the Docker daemon", exec.Command("false").Run())
	}
	if e.fail == cmd {
		e.fail = ""
		return nil, errors.New("the engine is busy")
	}
	switch cmd {
	case "volume inspect":
		if l, ok := e.volumes[last]; ok {
			b, _ := json.Marshal([]any{map[string]any{"Name": last, "Labels": l}})
			return b, nil
		}
		return none()
	case "volume create":
		e.volumes[last] = labelsOf(args)
	case "volume remove":
		delete(e.volumes, last)
		e.sealed = ""
	case "network inspect":
		if e.network {
			return []byte("[{}]"), nil
		}
		return none()
	case "network create":
		e.network = true
	case "network remove":
		e.network = false
	case "container inspect":
		id, c := e.find(last)
		if c == nil {
			return none()
		}
		b, _ := json.Marshal([]any{map[string]any{"Id": id, "Name": "/" + c.name, "Config": map[string]any{"Labels": c.labels}, "State": map[string]any{"Running": c.running}}})
		return b, nil
	case "container list":
		var ids []string
		for id := range e.containers {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		return []byte(strings.Join(ids, "\n")), nil
	case "container create":
		e.n++
		id := fmt.Sprintf("id%d", e.n)
		c := &fakeContainer{name: args[slices.Index(args, "--name")+1], labels: labelsOf(args), stop: make(chan struct{})}
		if _, other := e.find(c.name); other != nil {
			return nil, errors.New("the name is taken")
		}
		e.containers[id] = c
		return []byte("warning\n" + id + "\n"), nil
	case "container cp":
		id, _, _ := strings.Cut(last, ":")
		e.containers[id].copied = len(stdin)
	case "container start":
		e.containers[last].running = true
	case "container stop":
		c := e.containers[last]
		c.stopping = true
		e.mu.Unlock()
		<-c.stop
		e.mu.Lock()
		c.running = false
	case "container remove":
		if _, ok := e.containers[last]; !ok {
			return nil, errors.New("no such container")
		}
		delete(e.containers, last)
	default:
		return nil, fmt.Errorf("unexpected %q", args)
	}
	return nil, nil
}

// dial is a lasting exec of `iwato-netd admin`.
func (e *engine) dial(id string) (io.ReadWriteCloser, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.dials++
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		in, out := json.NewDecoder(b), json.NewEncoder(b)
		for {
			var q netd.Request
			if in.Decode(&q) != nil {
				return
			}
			a, err := e.admin(id, q)
			if err != nil || out.Encode(a) != nil {
				return
			}
		}
	}()
	e.lines = append(e.lines, a)
	return a, nil
}

func (e *engine) admin(id string, q netd.Request) (a netd.Answer, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.containers[id]
	if c == nil || !c.running || c.copied == 0 || e.broken {
		return a, errors.New("not running")
	}
	if q.Refresh == "slow" {
		e.mu.Unlock()
		time.Sleep(time.Minute)
		e.mu.Lock()
	}
	a = netd.Answer{Stopping: c.stopping}
	if q.Unlock != nil {
		if e.sealed != "" && e.sealed != string(q.Unlock) {
			a.WrongKey, a.Error = true, "another key"
		} else {
			c.key, e.sealed = string(q.Unlock), string(q.Unlock)
		}
	}
	if a.Locked = c.key == ""; q.Set != nil {
		if c.sets++; c.refuses || c.older && slices.ContainsFunc(q.Set.Sandboxes, func(s netd.SandboxState) bool {
			return s.WorkerView != nil || slices.ContainsFunc(s.Workers, func(w netd.WorkerState) bool { return w.Most > 0 })
		}) {
			a.Error = "a field it does not know"
		}
	}
	return a, nil
}

// hangUp ends the lines, which a bubble would wait for.
func (e *engine) hangUp() {
	for _, l := range e.lines {
		l.Close()
	}
}

func testRuntime(t *testing.T, e *engine, dir, version string) *Runtime {
	r := New(Options{Run: e, Prefix: "iwato-test", Owner: "me", Docker: true, Image: "image", Dir: dir, InitBinary: []byte("init"), NetdBinary: []byte(version)})
	r.dial = e.dial
	for _, v := range []string{r.channelVolume(), r.stateVolume()} {
		if err := r.ensureVolume(t.Context(), v); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (e *engine) running() (cs []*fakeContainer) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.containers {
		if c.running {
			cs = append(cs, c)
		}
	}
	return cs
}

// TestNetd goes through a start, another Iwato's, a crash, an update and one
// back, and a lost key.
func TestNetd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, dir := newEngine(), t.TempDir()
		defer e.hangUp()
		ensure := func(r *Runtime) *fakeContainer { // the netd in use
			t.Helper()
			if err := r.EnsureNetd(t.Context()); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			id, _ := r.current()
			return e.containers[id]
		}
		set := func(r *Runtime) {
			t.Helper()
			if _, err := r.Ask(t.Context(), netd.Request{Set: &netd.State{}}); err != nil {
				t.Error(err)
			}
		}
		only := func(c *fakeContainer) {
			t.Helper()
			if got := e.running(); len(got) != 1 || got[0] != c {
				t.Errorf("%d run", len(got))
			}
		}
		one := testRuntime(t, e, dir, "one")
		first := ensure(one)
		n, dials := len(e.calls), e.dials
		if ensure(one); len(e.calls) != n || e.dials != dials {
			t.Error("not cheap:", e.calls[n:])
		}
		again := testRuntime(t, e, dir, "one") // Iwato started again
		if ensure(again) != first {
			t.Error("another one")
		}
		first.running = false // it crashed
		old := ensure(again)
		only(old)

		// An update whose end fails at first: the old one gets each state until
		// its connections end.
		two := testRuntime(t, e, dir, "two")
		if err := two.EnsureNetd(t.Context()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		second := ensure(two)
		if before := old.sets; len(e.running()) != 2 || !old.stopping {
			t.Error("the old one is not told to stop")
		} else if set(two); old.sets != before+1 {
			t.Error("the old one did not get the state")
		}
		old.older = true
		if _, err := two.Ask(t.Context(), netd.Request{Set: &netd.State{Sandboxes: []netd.SandboxState{{WorkerView: &netd.WorkerView{}, Workers: []netd.WorkerState{{Most: 1}}}}}}); err != nil || len(e.running()) != 2 {
			t.Error("a new field in a view ends the old one's connections:", err)
		}
		old.older = false

		// Back to the first version while its netd still stops: not that one.
		back := testRuntime(t, e, dir, "one")
		third := ensure(back)
		if third == old || third == second || !second.stopping {
			t.Error("uses one that stops")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := back.Ask(ctx, netd.Request{Set: &netd.State{}}); err != nil || len(e.running()) != 3 {
			t.Error("a caller that left breaks the change of the state:", err)
		}
		close(old.stop)
		close(second.stop)
		synctest.Wait()
		only(third)

		// Stopping the old one fails at first; one that refuses a state goes at
		// once, and is not forgotten while it is there.
		three := testRuntime(t, e, dir, "three")
		if _, err := three.startNetd(t.Context()); err != nil {
			t.Fatal(err)
		}
		e.fail = "container list"
		three.netd, _ = e.find(e.newest())
		if err := three.EnsureNetd(t.Context()); err == nil {
			t.Error("the failure is not told")
		}
		if _, err := three.Ask(t.Context(), netd.Request{Set: &netd.State{}}); err == nil {
			t.Error("an old one goes on with the old state unnoticed")
		}
		fourth := ensure(three)
		third.refuses, e.fail = true, "container remove"
		if _, err := three.Ask(t.Context(), netd.Request{Set: &netd.State{}}); err == nil {
			t.Error("an old one goes on with the old state unnoticed")
		}
		set(three)
		only(fourth)
		close(third.stop)
		synctest.Wait()

		// The key is lost: everything starts over.
		lost := testRuntime(t, e, t.TempDir(), "three")
		fourth.key = "" // it restarted
		e.fail = "volume create"
		if err := lost.EnsureNetd(t.Context()); err == nil {
			t.Error("the failure is not told")
		}
		only(ensure(lost))
		if e.volumes[lost.stateVolume()][ownerLabel] != "me" {
			t.Error("the new volume has no label")
		}

		// A start that fails leaves nothing behind.
		n, e.broken = len(e.containers), true
		if err := testRuntime(t, e, lost.Dir, "four").EnsureNetd(t.Context()); err == nil || len(e.containers) != n {
			t.Errorf("%d containers were %d: %v", len(e.containers), n, err)
		}
		e.broken = false

		// A key that cannot be read is not replaced.
		if err := os.WriteFile(lost.keyFile(), []byte("short"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := testRuntime(t, e, lost.Dir, "four").EnsureNetd(t.Context()); err == nil {
			t.Error("made another key")
		}
	})
}

// TestLines: requests share an exec, but a slow one holds up no other, and a
// broken one is replaced without a request sent twice.
func TestLines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		defer e.hangUp()
		r := testRuntime(t, e, t.TempDir(), "one")
		if err := r.EnsureNetd(t.Context()); err != nil {
			t.Fatal(err)
		}
		c := e.running()[0]
		dials := func(want int, q netd.Request) {
			t.Helper()
			n := e.dials
			if _, err := r.Ask(t.Context(), q); err != nil || e.dials != n+want {
				t.Errorf("%d new execs: %v", e.dials-n, err)
			}
		}
		dials(0, netd.Request{})

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := r.Ask(ctx, netd.Request{Refresh: "slow"}); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
		dials(1, netd.Request{}) // what was given up is not used again
		var both sync.WaitGroup
		n := e.dials
		for range 2 {
			both.Go(func() { _, _ = r.Ask(t.Context(), netd.Request{Refresh: "slow"}) })
		}
		if both.Wait(); e.dials != n+1 {
			t.Error("one waits for the other")
		}
		dials(0, netd.Request{})

		e.hangUp()
		sets := c.sets
		dials(1, netd.Request{Set: &netd.State{}})
		if c.sets != sets+1 {
			t.Errorf("set %d times", c.sets-sets)
		}
	})
}

func (e *engine) newest() string { return fmt.Sprintf("id%d", e.n) }

// TestNotOurs: what another Iwato, or someone else, made is left alone.
func TestNotOurs(t *testing.T) {
	e := newEngine()
	r := testRuntime(t, e, t.TempDir(), "one")
	e.volumes[r.stateVolume()] = map[string]string{ownerLabel: "other"}
	if err := r.ensureVolume(t.Context(), r.stateVolume()); err == nil {
		t.Error("took another's volume")
	}
	delete(e.volumes, r.stateVolume())
	e.containers["x"] = &fakeContainer{running: true, copied: 1, labels: map[string]string{ownerLabel: "other", RoleLabel: roleNetd, versionLabel: r.version()}}
	if err := r.EnsureNetd(t.Context()); err != nil || e.containers["x"] == nil || r.netd == "x" {
		t.Error("took another's container:", err)
	}
	e.containers["y"] = &fakeContainer{name: r.boxName("a"), labels: map[string]string{ownerLabel: "me", nameLabel: "b"}}
	if err := r.RemoveBox(t.Context(), "a"); err == nil || e.containers["y"] == nil {
		t.Error("took another's sandbox")
	}
	e.down = true
	if s, err := r.Box(t.Context(), "gone"); err == nil {
		t.Error("an engine that is down has no sandbox:", s)
	}
}

func TestNewCA(t *testing.T) {
	cert, key, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pem.Decode([]byte(cert))
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil || !c.IsCA || c.Subject.CommonName == "" || !strings.Contains(key, "PRIVATE KEY") {
		t.Error(c, err)
	}
}

func TestRemoveAll(t *testing.T) {
	e := newEngine()
	r := testRuntime(t, e, t.TempDir(), "one")
	e.volumes[r.runtimeVolume()] = map[string]string{ownerLabel: "another"}
	if err := r.EnsureNetd(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.containers["x"] = &fakeContainer{name: "x", labels: map[string]string{ownerLabel: "another", RoleLabel: roleNetd}}
	if err := r.RemoveAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(e.containers) != 1 || len(e.volumes) != 1 || e.network || r.NetdID() != "" {
		t.Error("left:", e.containers, e.volumes, e.network)
	}
	if err := r.EnsureNetd(t.Context()); err != nil {
		t.Error("not again:", err)
	}
}
