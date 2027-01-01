//go:build linux

package netd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"iwato/internal/policy"
	"iwato/internal/termd"
)

// admin applies states and keeps the last one in file: netd restarts without
// Iwato too.
type admin struct {
	mu      sync.Mutex
	vault   *vault        // nil until unlocked
	opened  chan struct{} // closed then
	stop    context.Context
	server  *Server
	file    string
	grants  *grants
	ids     map[string]bool
	dropped map[string][]policy.Dropped
}

func (a *admin) unlock(key []byte) error {
	v, err := newVault(key)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault != nil {
		return nil
	}
	if err := a.load(v); err != nil {
		return err
	}
	a.vault, a.grants.vault = v, v
	close(a.opened)
	return nil
}

// load applies the state an earlier netd kept, and fails when v does not open it.
func (a *admin) load(v *vault) error {
	b, err := os.ReadFile(a.file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if b, err = v.open("state", b); err != nil {
		return fmt.Errorf("the kept state: %w", err)
	}
	var s State
	if err = decoder(bytes.NewReader(b)).Decode(&s); err == nil {
		err = a.apply(s)
	}
	if err != nil {
		// Iwato sends it again; until then no sandbox has a network.
		log.Printf("the kept state: %v", err)
	}
	return nil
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
	return save(a.file, a.vault.seal("state", b))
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
		box := Sandbox{ID: b.ID, Secret: b.Secret, Policy: p, PolicyYAML: b.PolicyYAML, Workers: b.Workers, WorkerView: b.WorkerView}
		names := map[string]bool{}
		for _, w := range b.Workers {
			if !termd.ValidName(w.Name) || names[w.Name] || !w.Address.IsValid() {
				return fmt.Errorf("sandbox %q: the worker %q has no valid name or address, or is there twice", b.ID, w.Name)
			}
			names[w.Name] = true
		}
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
	for _, is := range []bool{q.Unlock != nil, q.Set != nil, q.Grant != nil, q.Refresh != "", q.Forget != "", q.Asked != "", q.Decide != nil, q.Desk, q.Done != nil} {
		if is {
			n++
		}
	}
	switch {
	case n > 1:
		return errors.New("more than one thing in a request")
	case q.Unlock != nil:
		return a.unlock(q.Unlock)
	case n > 0 && a.locked():
		return errors.New("netd is locked")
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
	case q.Done != nil:
		a.server.desk.answer(*q.Done)
	}
	return nil
}

func (a *admin) locked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.vault == nil
}

func (a *admin) answer(err error) Answer {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		r := Answer{Locked: true, WrongKey: errors.Is(err, errSealed)}
		if err != nil {
			r.Error = err.Error()
		}
		return r
	}
	r := Answer{Dropped: a.dropped, Connections: a.server.connections(), Workers: a.server.workers(), Grants: a.grants.status(), KeepsGrants: a.grants.isOwner(), Stopping: a.stop != nil && a.stop.Err() != nil}
	carried, failed := a.server.carried()
	if r.Carried = carried; failed != nil {
		r.CarriedError = failed.Error()
	}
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
				if q.Desk && r.Error == "" {
					r.Desk = a.server.desk.take()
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
