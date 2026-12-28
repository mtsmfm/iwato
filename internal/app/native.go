package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"iwato/internal/native"
	"iwato/internal/netd"
	"iwato/internal/policy"
	"iwato/internal/protect"
)

// Native runs the sandboxes with Iwato's own runtime (ADR 0052). Nothing uses
// it yet.
type Native struct {
	rt        nativeRuntime
	store     *policyStore
	ids       *identities
	sandboxes func() []Sandbox // the configuration's
	// providers are all there are, and those attached to each sandbox.
	providers func(context.Context) ([]ProviderInfo, map[string][]string, error)
	// forbidden are Iwato's own addresses, which no sandbox reaches.
	forbidden func() []netip.AddrPort

	mu     sync.Mutex // one change of netd's state at a time
	behind bool       // netd may not have what is stored

	readMu sync.Mutex
	read   map[string]*storedPolicy // the last one read of each sandbox
}

// nativeRuntime is what Native needs of internal/native.
type nativeRuntime interface {
	Ask(context.Context, netd.Request) (netd.Answer, error)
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
}

// firstUID is the first sandbox's.
const firstUID = 10001

// identities are the sandboxes', in a file only Iwato can read.
type identities struct {
	path string

	mu   sync.Mutex
	kept *keptIdentities
}

type keptIdentities struct {
	HandleKey []byte              `json:"handle_key"` // netd.State's
	Sandboxes map[string]identity `json:"sandboxes"`  // by name
}

func newIdentities(dir string) *identities {
	return &identities{path: filepath.Join(dir, "sandbox-identities")}
}

// load reads the file, under mu.
func (i *identities) load() (*keptIdentities, error) {
	if i.kept != nil {
		return i.kept, nil
	}
	k := &keptIdentities{Sandboxes: map[string]identity{}}
	b, err := protect.Load(i.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		k.HandleKey = make([]byte, 32)
		_, _ = rand.Read(k.HandleKey)
	case err != nil:
		return nil, fmt.Errorf("the sandboxes' identities: %w", err)
	default:
		if err := json.Unmarshal(b, k); err != nil {
			return nil, fmt.Errorf("the sandboxes' identities: %w", err)
		}
	}
	i.kept = k
	return k, nil
}

func (i *identities) save(k *keptIdentities) error {
	b, err := json.Marshal(k)
	if err == nil {
		err = protect.Save(i.path, b)
	}
	if err == nil {
		i.kept = k
	}
	return err
}

func (i *identities) handleKey() ([]byte, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	k, err := i.load()
	if err != nil {
		return nil, err
	}
	return k.HandleKey, nil
}

// of is the sandbox's identity, made when it has none.
func (i *identities) of(name string) (identity, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	k, err := i.load()
	if err != nil {
		return identity{}, err
	}
	id := k.Sandboxes[name]
	if id.ID != "" {
		return id, nil
	}
	id.ID, id.Secret = strings.ToLower(rand.Text()), rand.Text()
	if id.CA, id.CAKey, err = native.NewCA(); err != nil {
		return identity{}, err
	}
	if id.UID == 0 {
		id.UID = firstUID
		for _, x := range k.Sandboxes {
			id.UID = max(id.UID, x.UID+1)
		}
	}
	next := &keptIdentities{HandleKey: k.HandleKey, Sandboxes: maps.Clone(k.Sandboxes)}
	next.Sandboxes[name] = id
	return id, i.save(next)
}

func (i *identities) forget(name string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	k, err := i.load()
	if err != nil {
		return err
	}
	next := &keptIdentities{HandleKey: k.HandleKey, Sandboxes: maps.Clone(k.Sandboxes)}
	next.Sandboxes[name] = identity{UID: k.Sandboxes[name].UID}
	return i.save(next)
}

// state is what netd is told: the stored policy of every sandbox, or changed
// in place of its own.
func (n *Native) state(changed *storedPolicy) (*netd.State, error) {
	s := &netd.State{}
	if n.forbidden != nil {
		s.Forbidden = n.forbidden()
	}
	var err error
	if s.HandleKey, err = n.ids.handleKey(); err != nil {
		return nil, err
	}
	var names []string
	for _, w := range n.sandboxes() {
		names = append(names, w.Name)
	}
	if changed != nil && !slices.Contains(names, changed.name) {
		names = append(names, changed.name) // being made
	}
	for _, name := range names {
		p := changed
		if p == nil || p.name != name {
			if p, err = n.stored(name); err != nil {
				return nil, fmt.Errorf("the policy of %s: %w", name, err)
			}
		}
		id, err := n.ids.of(name)
		if err != nil {
			return nil, err
		}
		text, err := encodeStorePolicy(&policy.SandboxPolicy{NetworkPolicies: p.rules})
		if err != nil {
			return nil, err
		}
		s.Sandboxes = append(s.Sandboxes, netd.SandboxState{ID: id.ID, Secret: id.Secret, CA: id.CA, CAKey: id.CAKey, Revision: uint64(p.version), Rules: p.rules, PolicyYAML: string(text)})
	}
	return s, nil
}

// send tells netd, under mu.
func (n *Native) send(ctx context.Context, changed *storedPolicy) error {
	s, err := n.state(changed)
	if err != nil {
		return err
	}
	n.behind = true
	if _, err := n.rt.Ask(ctx, netd.Request{Set: s}); err != nil {
		return err
	}
	n.behind = changed != nil // until it is stored
	return nil
}

// Sync sends netd what is stored, when again or when it may not have it.
func (n *Native) Sync(ctx context.Context, again bool) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !again && !n.behind {
		return nil
	}
	return n.send(ctx, nil)
}

// ownerWait is how long a new netd may take to keep the proposals.
const ownerWait = 10 * time.Second

// decide tells netd the owner's decisions. A netd that has just replaced
// another cannot keep them yet.
func (n *Native) decide(ctx context.Context, w Sandbox, ds ...netd.Decision) error {
	id, err := n.ids.of(w.Name)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, ownerWait)
	defer cancel()
	for _, d := range ds {
		d.Sandbox = id.ID
		for {
			a, err := n.rt.Ask(ctx, netd.Request{Decide: &d})
			if err == nil {
				break
			}
			if a.KeepsGrants || a.Error == "" {
				return err
			}
			select {
			case <-ctx.Done():
				return err
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	return nil
}
