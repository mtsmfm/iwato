package native

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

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
}

type fakeContainer struct {
	name    string
	labels  map[string]string
	running bool
	key     string // unlocked with
	copied  int
	sets    int
	refuses bool
	stop    chan struct{} // the stopped one's connections have ended
}

func newEngine() *engine {
	return &engine{containers: map[string]*fakeContainer{}, volumes: map[string]map[string]string{}}
}

func none() ([]byte, error) {
	return []byte("[]"), fmt.Errorf("wslc: %w", exec.Command("false").Run())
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
		e.mu.Unlock()
		<-c.stop
		e.mu.Lock()
		c.running = false
	case "container remove":
		if _, ok := e.containers[last]; !ok {
			return nil, errors.New("no such container")
		}
		delete(e.containers, last)
	case "container exec":
		c := e.containers[args[len(args)-3]]
		if c == nil || !c.running || c.copied == 0 {
			return nil, errors.New("not running")
		}
		var q netd.Request
		if err := json.Unmarshal(stdin, &q); err != nil {
			return nil, err
		}
		a := netd.Answer{}
		if q.Unlock != nil {
			if e.sealed != "" && e.sealed != string(q.Unlock) {
				a.WrongKey, a.Error = true, "another key"
			} else {
				c.key, e.sealed = string(q.Unlock), string(q.Unlock)
			}
		}
		if a.Locked = c.key == ""; q.Set != nil {
			if c.sets++; c.refuses {
				a.Error = "a field it does not know"
			}
		}
		return json.Marshal(a)
	default:
		return nil, fmt.Errorf("unexpected %q", args)
	}
	return nil, nil
}

func testRuntime(t *testing.T, e *engine, dir, version string) *Runtime {
	r := New(Options{Run: e, Prefix: "iwato-test", Owner: "me", Image: "image", Dir: dir, InitBinary: []byte("init"), NetdBinary: []byte(version)})
	for _, v := range []string{r.channelVolume(), r.stateVolume()} {
		if err := r.ensureVolume(t.Context(), v); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (e *engine) running() (names []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.containers {
		if c.running {
			names = append(names, c.name)
		}
	}
	slices.Sort(names)
	return names
}

// TestNetd goes through a start, another Iwato's, an update and a lost key.
func TestNetd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, dir := newEngine(), t.TempDir()
		ensure := func(r *Runtime, reset bool) {
			t.Helper()
			if got, err := r.EnsureNetd(t.Context()); err != nil || got != reset {
				t.Fatal(got, err)
			}
			synctest.Wait()
		}
		set := func(r *Runtime) {
			t.Helper()
			if _, err := r.Ask(t.Context(), netd.Request{Set: &netd.State{}}); err != nil {
				t.Error(err)
			}
		}
		one := testRuntime(t, e, dir, "one")
		ensure(one, false)
		n := len(e.calls)
		if ensure(one, false); len(e.calls) != n+1 {
			t.Error("not cheap:", e.calls[n:])
		}
		again := testRuntime(t, e, dir, "one") // Iwato started again
		ensure(again, false)
		if got := e.running(); len(got) != 1 {
			t.Fatal(got)
		}

		// It crashed: it is made again, and unlocked.
		_, c := e.find(one.netdName())
		c.running = false
		ensure(again, false)
		set(again)

		// An update: the old one gets each state until its connections end.
		_, old := e.find(one.netdName())
		two := testRuntime(t, e, dir, "two")
		ensure(two, false)
		if got := e.running(); len(got) != 2 {
			t.Fatal(got)
		}
		before := old.sets
		if set(two); old.sets != before+1 {
			t.Error("the old one did not get the state")
		}
		close(old.stop)
		synctest.Wait()
		if got := e.running(); !slices.Equal(got, []string{two.netdName()}) {
			t.Error(got)
		}

		// An old one that refuses a state goes at once.
		_, old = e.find(two.netdName())
		old.refuses = true
		three := testRuntime(t, e, dir, "three")
		ensure(three, false)
		set(three)
		if got := e.running(); !slices.Equal(got, []string{three.netdName()}) {
			t.Error(got)
		}
		close(old.stop)
		synctest.Wait()

		// The key is lost: everything starts anew, once.
		lost := testRuntime(t, e, t.TempDir(), "three")
		_, c = e.find(three.netdName())
		c.key = "" // it restarted
		ensure(lost, true)
		ensure(lost, false)
		set(lost)
	})
}

// TestNotOurs: what another Iwato, or someone else, made is left alone.
func TestNotOurs(t *testing.T) {
	e := newEngine()
	r := testRuntime(t, e, t.TempDir(), "one")
	e.volumes[r.stateVolume()] = map[string]string{ownerLabel: "other"}
	if err := r.ensureVolume(t.Context(), r.stateVolume()); err == nil {
		t.Error("took another's volume")
	}
	e.containers["x"] = &fakeContainer{name: r.netdName(), running: true, labels: map[string]string{ownerLabel: "other"}}
	if _, err := r.EnsureNetd(t.Context()); err == nil || e.containers["x"] == nil {
		t.Error("took another's container")
	}
	e.containers["y"] = &fakeContainer{name: r.boxName("a"), labels: map[string]string{ownerLabel: "me", nameLabel: "b"}}
	if err := r.RemoveBox(t.Context(), "a"); err == nil || e.containers["y"] == nil {
		t.Error("took another's sandbox")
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
