//go:build linux

package netd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"iwato/internal/policy"
)

// State is everything Iwato tells netd. It is replaced as a whole.
type State struct {
	Sandboxes []SandboxState `json:"sandboxes"`
	// Forbidden are addresses no sandbox reaches whatever its policy: Iwato's own.
	Forbidden []netip.AddrPort `json:"forbidden,omitempty"`
	// HandleKey is what policy.DeriveHandle makes the sandboxes' handles with.
	HandleKey []byte `json:"handle_key,omitempty"`
}

// AttachmentState is a policy.Attachment.
type AttachmentState struct {
	ID          string                     `json:"id"`
	Provider    string                     `json:"provider"`
	Credentials []policy.ProfileCredential `json:"credentials"`
	Secrets     map[string]string          `json:"secrets"`          // by the credential's name
	Grants      map[string]string          `json:"grants,omitempty"` // the IDs of the grants whose access tokens the others are
}

type SandboxState struct {
	ID       string                 `json:"id"`
	Secret   string                 `json:"secret"`
	Revision uint64                 `json:"revision"` // of the policy
	Rules    map[string]policy.Rule `json:"rules"`
	// PolicyYAML is the policy as the sandbox's agents read it.
	PolicyYAML string `json:"policy_yaml,omitempty"`
	// The CA of sandboxinit.Config and its key, in PEM. Without them nothing is
	// inspected, and what needs to be is refused.
	CA    string `json:"ca,omitempty"`
	CAKey string `json:"ca_key,omitempty"`

	Attachments []AttachmentState `json:"attachments,omitempty"`
}

// Request and Answer are what Iwato and netd exchange over an `iwato-netd
// admin` exec: JSON values, an answer to each request in order. A request asks
// for one thing at most.
type Request struct {
	Set     *State    `json:"set,omitempty"`
	Grant   *Grant    `json:"grant,omitempty"`   // to keep refreshed from now on
	Refresh string    `json:"refresh,omitempty"` // the ID of one to refresh at once
	Forget  string    `json:"forget,omitempty"`  // the ID of one to delete
	Asked   string    `json:"asked,omitempty"`   // the ID of the sandbox whose proposals to answer
	Decide  *Decision `json:"decide,omitempty"`
}

type Answer struct {
	Error string `json:"error,omitempty"`
	// Dropped are the parts of each sandbox's policy that are not supported.
	Dropped     map[string][]policy.Dropped `json:"dropped,omitempty"`
	Connections map[string]int              `json:"connections"` // open, by sandbox
	Grants      map[string]GrantStatus      `json:"grants,omitempty"`
	// Waiting are the proposals the owner has not decided, by sandbox, and
	// Proposals and Blocked those of the sandbox asked for.
	Waiting   map[string]int `json:"waiting,omitempty"`
	Proposals []Proposal     `json:"proposals,omitempty"`
	Blocked   []Blocked      `json:"blocked,omitempty"`
	// KeepsGrants: this netd takes Grant, Refresh, Forget and Decide, and new
	// proposals. A new one does once
	// the one before it was told to stop.
	KeepsGrants bool `json:"keeps_grants"`
}

// admin applies states and keeps the last one in file: netd restarts without
// Iwato too.
type admin struct {
	mu      sync.Mutex
	server  *Server
	file    string
	grants  *grants
	ids     map[string]bool
	dropped map[string][]policy.Dropped
}

// load applies the state an earlier netd kept.
func (a *admin) load() error {
	f, err := os.Open(a.file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	var s State
	if err := decoder(f).Decode(&s); err != nil {
		return fmt.Errorf("%s: %w", a.file, err)
	}
	return a.apply(s)
}

func (a *admin) set(s State) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.apply(s); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return save(a.file, b)
}

// apply takes s as a whole or not at all.
func (a *admin) apply(s State) error {
	ids, dropped := map[string]bool{}, map[string][]policy.Dropped{}
	var boxes []Sandbox
	for _, b := range s.Sandboxes {
		if b.ID == "" || b.Secret == "" || ids[b.ID] {
			return fmt.Errorf("sandbox %q has no id or secret, or is there twice", b.ID)
		}
		ids[b.ID] = true
		p, d := policy.CompileSnapshot(b.Rules, policy.SnapshotOptions{Revision: b.Revision, ForbiddenAddrs: s.Forbidden})
		if len(d) > 0 {
			dropped[b.ID] = d
		}
		box := Sandbox{ID: b.ID, Secret: b.Secret, Policy: p, PolicyYAML: b.PolicyYAML}
		if b.CA != "" {
			var err error
			if box.ca, err = newAuthority(b.CA, b.CAKey); err != nil {
				return fmt.Errorf("sandbox %q's CA: %w", b.ID, err)
			}
		}
		var attached []policy.Attachment
		providers := map[string]bool{}
		for _, at := range b.Attachments {
			if len(s.HandleKey) < 32 || at.ID == "" || at.Provider == "" || providers[at.Provider] {
				return fmt.Errorf("sandbox %q: provider %q has no id or handle key, or is there twice", b.ID, at.Provider)
			}
			providers[at.Provider] = true
			live := map[string]func() string{}
			for name, id := range at.Grants {
				live[name] = func() string { return a.grants.token(id) }
			}
			attached = append(attached, policy.Attachment{Live: live, AttachmentID: at.ID, Provider: at.Provider, Profile: &policy.Profile{Credentials: at.Credentials}, Secrets: at.Secrets})
		}
		box.creds, _ = policy.BuildCredentialTable(s.HandleKey, attached)
		boxes = append(boxes, box)
	}
	for id := range a.ids {
		if !ids[id] {
			a.server.Remove(id)
			a.server.advisor.remove(id)
		}
	}
	for _, b := range boxes {
		a.server.Set(b)
	}
	a.ids, a.dropped = ids, dropped
	return nil
}

func (a *admin) do(q Request) error {
	n := 0
	for _, is := range []bool{q.Set != nil, q.Grant != nil, q.Refresh != "", q.Forget != "", q.Asked != "", q.Decide != nil} {
		if is {
			n++
		}
	}
	switch {
	case n > 1:
		return errors.New("more than one thing in a request")
	case q.Set != nil:
		return a.set(*q.Set)
	case q.Grant != nil:
		return a.grants.add(*q.Grant)
	case q.Refresh != "":
		return a.grants.refresh(q.Refresh, true)
	case q.Forget != "":
		return a.grants.forget(q.Forget)
	case q.Decide != nil:
		return a.server.advisor.decide(*q.Decide)
	}
	return nil
}

func (a *admin) answer(err error) Answer {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := Answer{Dropped: a.dropped, Connections: a.server.connections(), Grants: a.grants.status(), KeepsGrants: a.grants.isOwner()}
	r.Waiting = map[string]int{}
	for id := range a.ids {
		ps, _, _ := a.server.advisor.proposals(id)
		for _, p := range ps {
			if p.Status == pending {
				r.Waiting[id]++
			}
		}
	}
	if err != nil {
		r.Error = err.Error()
	}
	return r
}

func (a *admin) serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			log.Printf("the admin socket: %v", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go func() {
			defer c.Close()
			in, out := decoder(c), json.NewEncoder(c)
			for {
				var q Request
				err := in.Decode(&q)
				if errors.Is(err, io.EOF) {
					return
				}
				if err != nil {
					_ = out.Encode(a.answer(err))
					return
				}
				r := a.answer(a.do(q))
				if q.Asked != "" && r.Error == "" {
					if r.Proposals, _, err = a.server.advisor.proposals(q.Asked); err != nil {
						r.Error = err.Error()
					}
					r.Blocked = a.server.advisor.denials(q.Asked)
				}
				if out.Encode(r) != nil {
					return
				}
			}
		}()
	}
}

// decoder refuses fields this netd does not know: one could be a limit that a
// newer Iwato put in a rule.
func decoder(r io.Reader) *json.Decoder {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	return d
}

func save(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".state-") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
