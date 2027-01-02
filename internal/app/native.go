package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"iwato/internal/hostterm"
	"iwato/internal/native"
	"iwato/internal/netd"
	"iwato/internal/protect"
	"iwato/internal/sandboxinit"
	"iwato/internal/termd"
)

// Native runs the sandboxes with Iwato's own runtime (ADR 0052). Nothing uses
// it yet.
type Native struct {
	rt        nativeRuntime
	store     *policyStore
	rec       *records
	sandboxes func() []Sandbox // the configuration's
	// forbidden are Iwato's own addresses, which no sandbox reaches.
	forbidden func() []netip.AddrPort
	workers   *workers // nil: none

	mu     sync.Mutex  // one change of netd's state at a time
	behind bool        // netd may not have what is stored
	unused atomic.Bool // netd may have grants of no provider

	giving   nameLocks // one giveEnv of a sandbox at a time: the last has the newest
	envMu    sync.Mutex
	envStale map[string]bool // the running sandboxes that may not have their variables

	e         *Engine
	dir       string
	engineErr func() error // why the engine cannot be used; nil in tests

	bring   sync.Mutex // one Prepare, Reset or look of Watch at a time
	prepMu  sync.Mutex
	ready   chan struct{} // closed once Prepare ended
	prepErr error
	agreed  bool // the owner, to take over (native_takeover.go)
	prep    ImageState
	busy    map[string]string  // the state of the sandboxes being started or stopped
	seen    map[string]seenBox // the containers as last read, since the last operate
	changes int                // how often operate began or ended

	told   string // the netd that has everything; under bring
	wakeMu sync.Mutex
	woken  map[string]*woken

	operating nameLocks
	attaching nameLocks

	termMu      sync.Mutex
	terms       map[string]map[string]*hostterm.Session // by sandbox and terminal
	termStarted map[string]time.Time                    // by "sandbox/terminal"
	termVersion map[string]int                          // of the running sandboxes' daemons
	termEnded   atomic.Pointer[func(sandbox string)]

	tzMu     sync.Mutex
	timezone string // Config.Timezone, as last set

	readMu sync.Mutex
	read   map[string]*storedPolicy // the last one read of each sandbox
}

// nativeRuntime is what Native needs of internal/native.
type nativeRuntime interface {
	Ask(context.Context, netd.Request) (netd.Answer, error)
	Box(ctx context.Context, name string) (native.BoxState, error)
	SetEnv(ctx context.Context, name string, vars map[string]string) error

	Install(context.Context) error
	EnsureNetd(context.Context) error
	NetdID() string
	Collect(context.Context) error
	RemoveAll(context.Context) error

	Adopt(ctx context.Context, volume string, uid int) error
	CreateBox(context.Context, native.Box) error
	StartBox(ctx context.Context, name string, c sandboxinit.Config) error
	StopBox(ctx context.Context, name string) error
	RemoveBox(ctx context.Context, name string) error
	SetLimits(ctx context.Context, name string, cpus, memoryGiB int) (native.LimitsResult, error)

	Terminals(ctx context.Context, name string) (termd.List, error)
	Attach(ctx context.Context, name string, o termd.Open) (*hostterm.Held, error)
	KillTerminal(ctx context.Context, name, term string) error
	Files(ctx context.Context, name string) (*native.Files, error)
	DialPort(ctx context.Context, name string, port uint16) (net.Conn, error)
	RunIn(ctx context.Context, name string, o termd.Run) (*native.Process, error)
}

var _ nativeRuntime = (*native.Runtime)(nil)

// identity is what netd and the containers know a sandbox by. It is kept until
// the sandbox is deleted, also when its container is made again.
type identity struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
	CA     string `json:"ca"`
	CAKey  string `json:"ca_key"`
	UID    int    `json:"uid"` // its user's, of no other sandbox; kept after a deletion, as its home can be
	// Attached are the IDs of the attached providers, which their handles are made
	// from. nil: the sandbox has not been made yet, and its configuration has them.
	Attached map[string]string `json:"attached,omitzero"`
}

// firstUID is the first sandbox's.
const firstUID = 10001

// records are what only Iwato knows, in a protected file.
type records struct {
	path string

	mu   sync.Mutex
	last *kept // not changed, but replaced
}

type kept struct {
	HandleKey []byte                  `json:"handle_key"`        // netd.State's
	Sandboxes map[string]identity     `json:"sandboxes"`         // by name
	Providers map[string]keptProvider `json:"providers"`         // by name
	Running   map[string]bool         `json:"running,omitempty"` // the sandboxes that are to run
}

// copy is k for a change of its maps.
func (k *kept) copy() *kept {
	next := *k
	next.Sandboxes, next.Providers = maps.Clone(k.Sandboxes), maps.Clone(k.Providers)
	return &next
}

func newRecords(dir string) *records {
	return &records{path: filepath.Join(dir, "native-records")}
}

// load reads the file, under mu.
func (r *records) load() (*kept, error) {
	if r.last != nil {
		return r.last, nil
	}
	k := &kept{}
	b, err := []byte(nil), os.ErrNotExist
	if r.path != "" {
		b, err = protect.Load(r.path)
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		k.HandleKey = make([]byte, 32)
		_, _ = rand.Read(k.HandleKey)
	case err != nil:
		return nil, fmt.Errorf("the sandboxes' records: %w", err)
	default:
		if json.Unmarshal(b, k) != nil {
			return nil, errors.New("the sandboxes' records are damaged") // the error could quote a secret
		}
	}
	if k.Sandboxes == nil {
		k.Sandboxes = map[string]identity{}
	}
	if k.Providers == nil {
		k.Providers = map[string]keptProvider{}
	}
	r.last = k
	return k, nil
}

func (r *records) get() (*kept, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.load()
}

// change saves what f makes of a copy, only in memory without a path.
func (r *records) change(f func(*kept) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, err := r.load()
	if err != nil {
		return err
	}
	next := k.copy()
	if err := f(next); err != nil {
		return err
	}
	if r.path == "" {
		r.last = next
		return nil
	}
	b, err := json.Marshal(next)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(r.path), 0o700)
	}
	if err == nil {
		err = protect.Save(r.path, b)
	}
	if err == nil {
		r.last = next
	}
	return err
}

// of is the sandbox's identity, made when it has none.
func (r *records) of(name string) (identity, error) {
	k, err := r.get()
	if err != nil {
		return identity{}, err
	}
	id := k.Sandboxes[name]
	if id.ID != "" {
		return id, nil
	}
	err = r.change(func(k *kept) error {
		id = k.Sandboxes[name]
		if id.ID != "" {
			return nil
		}
		id.ID, id.Secret = strings.ToLower(rand.Text()), rand.Text()
		var err error
		if id.CA, id.CAKey, err = native.NewCA(); err != nil {
			return err
		}
		if id.UID == 0 {
			id.UID = firstUID
			for _, x := range k.Sandboxes {
				id.UID = max(id.UID, x.UID+1)
			}
		}
		k.Sandboxes[name] = id
		return nil
	})
	return id, err
}

func (r *records) forget(name string) error {
	return r.change(func(k *kept) error { k.Sandboxes[name] = identity{UID: k.Sandboxes[name].UID}; return nil })
}

// state is what netd is told: the stored policy of every sandbox, or changed
// in place of its own, and k, or what is kept without it.
func (n *Native) state(changed *storedPolicy, k *kept) (*netd.State, error) {
	s := &netd.State{}
	if n.forbidden != nil {
		s.Forbidden = n.forbidden()
	}
	var names []string
	for _, w := range n.sandboxes() {
		names = append(names, w.Name)
	}
	if changed != nil && !slices.Contains(names, changed.name) {
		names = append(names, changed.name) // being made
	}
	ids := map[string]identity{}
	var err error
	for _, name := range names {
		if ids[name], err = n.rec.of(name); err != nil {
			return nil, err
		}
	}
	if k == nil {
		if k, err = n.rec.get(); err != nil {
			return nil, err
		}
	}
	s.HandleKey = k.HandleKey
	for _, name := range names {
		p := changed
		if p == nil || p.name != name {
			if p, err = n.stored(name); err != nil {
				return nil, fmt.Errorf("the policy of %s: %w", name, err)
			}
		}
		text, err := encodeStorePolicy(p.rules)
		if err != nil {
			return nil, err
		}
		id := k.Sandboxes[name]
		if id.ID == "" {
			id = ids[name]
		}
		box := netd.SandboxState{ID: id.ID, Secret: id.Secret, CA: id.CA, CAKey: id.CAKey, Revision: uint64(p.version), Rules: p.rules, PolicyYAML: string(text), Attachments: k.attachments(id)}
		if n.workers != nil {
			if err := n.workers.tell(&box); err != nil {
				return nil, err
			}
		}
		s.Sandboxes = append(s.Sandboxes, box)
	}
	return s, nil
}

// send tells netd, under mu.
func (n *Native) send(ctx context.Context, changed *storedPolicy, k *kept) error {
	s, err := n.state(changed, k)
	if err != nil {
		return err
	}
	n.behind = true
	if _, err := n.rt.Ask(ctx, netd.Request{Set: s}); err != nil {
		return err
	}
	n.behind = changed != nil || k != nil // until it is stored
	return nil
}

// Sync sends netd what is stored, when again or when it may not have it, and
// does what else was left undone. It is to be called every now and then.
func (n *Native) Sync(ctx context.Context, again bool) error {
	err := n.syncNetd(ctx, again)
	// After netd: a sandbox that does not answer takes the time that is left.
	n.envMu.Lock()
	stale := slices.Collect(maps.Keys(n.envStale))
	n.envMu.Unlock()
	for _, name := range stale {
		n.giveEnv(ctx, name)
	}
	return err
}

func (n *Native) syncNetd(ctx context.Context, again bool) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if again || n.behind {
		n.unused.Store(true)
		if err := n.send(ctx, nil, nil); err != nil {
			return err
		}
	}
	if n.unused.Load() {
		n.dropGrants(ctx)
	}
	return nil
}

// ownerWait is how long a new netd may take to keep the grants and proposals.
const ownerWait = 10 * time.Second

// insist asks again while a netd that has just replaced another cannot write yet.
func (n *Native) insist(ctx context.Context, q netd.Request) (netd.Answer, error) {
	wait, cancel := context.WithTimeout(ctx, ownerWait)
	defer cancel()
	for {
		a, err := n.rt.Ask(ctx, q)
		if err == nil || a.KeepsGrants || a.Error == "" {
			return a, err
		}
		select {
		case <-wait.Done():
			return a, err
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// decide tells netd the owner's decisions.
func (n *Native) decide(ctx context.Context, w Sandbox, ds ...netd.Decision) error {
	id, err := n.rec.of(w.Name)
	if err != nil {
		return err
	}
	for _, d := range ds {
		d.Sandbox = id.ID
		if _, err := n.insist(ctx, netd.Request{Decide: &d}); err != nil {
			return err
		}
	}
	return nil
}
