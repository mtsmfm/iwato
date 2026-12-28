package native

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"iwato/internal/netd"
	"iwato/internal/netproto"
	"iwato/internal/protect"
	"iwato/internal/sandboxinit"
)

const (
	netdReady = 30 * time.Second // for a started netd to answer
	// netdDrain is how long an old netd may finish its connections.
	netdDrain = time.Hour

	netdStateDir = "/var/lib/iwato-netd"
)

func (r *Runtime) keyFile() string { return filepath.Join(r.Dir, "netd-key") }

// key is that of netd's files, made when there is none.
func (r *Runtime) key() ([]byte, error) {
	k, err := protect.Load(r.keyFile())
	if err == nil && len(k) == 32 {
		return k, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("the key of netd's files cannot be read, and a new one is made: %v", err)
	}
	k = make([]byte, 32)
	_, _ = rand.Read(k)
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return nil, err
	}
	return k, protect.Save(r.keyFile(), k)
}

// network is netd's way out.
func (r *Runtime) network() string { return r.Prefix + "-net" }

// netdName tells netd's versions apart.
func (r *Runtime) netdName() string {
	sum := sha256.Sum256(r.NetdBinary)
	return r.Prefix + "-netd-" + hex.EncodeToString(sum[:6])
}

// EnsureNetd has this version's netd running and unlocked, and told the older
// ones to stop once their connections have ended. reset: what netd kept could
// not be opened and is gone, the OAuth grants with it. It is cheap when nothing
// is to be done.
func (r *Runtime) EnsureNetd(ctx context.Context) (reset bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.netd != "" {
		if a, err := r.ask(ctx, r.netd, netd.Request{}); err == nil && !a.Locked {
			return false, nil
		}
	}
	key, err := r.key()
	if err != nil {
		return false, err
	}
	var network struct{}
	if ok, err := r.inspect(ctx, "network", r.network(), &network); err != nil {
		return false, err
	} else if !ok {
		if _, err := r.Run.Run(ctx, nil, "network", "create", r.network()); err != nil {
			return false, err
		}
	}
	id, wrong, err := r.startNetd(ctx, key)
	if err != nil {
		return false, err
	}
	if wrong {
		log.Print("netd's files do not open with Iwato's key: starting with empty ones")
		if id, err = r.startOver(ctx, key); err != nil {
			return false, err
		}
		reset = true
	}
	r.netd = id
	return reset, r.retire(ctx)
}

// startNetd starts this version and unlocks it. wrong: the key is not the
// files'.
func (r *Runtime) startNetd(ctx context.Context, key []byte) (id string, wrong bool, err error) {
	name := r.netdName()
	var c container
	ok, err := r.inspect(ctx, "container", name, &c)
	if err != nil {
		return "", false, err
	}
	if ok && c.label(ownerLabel) != r.Owner {
		return "", false, fmt.Errorf("the container %s is not this Iwato's", name)
	}
	if ok && !c.State.Running {
		// Its creation may have been cut short.
		if err := r.remove(ctx, c.ID); err != nil {
			return "", false, err
		}
		ok = false
	}
	if id = c.ID; !ok {
		if id, err = r.createNetd(ctx, name); err != nil {
			return "", false, err
		}
	}
	deadline := time.Now().Add(netdReady)
	for {
		a, err := r.ask(ctx, id, netd.Request{Unlock: key})
		switch {
		case err == nil && a.WrongKey:
			return id, true, nil
		case err == nil && a.Error == "" && !a.Locked:
			return id, false, nil
		case err == nil:
			err = errors.New(a.Error)
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			logs, _ := r.Run.Run(ctx, nil, "container", "logs", "--tail", "20", id)
			return "", false, fmt.Errorf("iwato-netd does not start: %w: %s", err, strings.TrimSpace(string(logs)))
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (r *Runtime) createNetd(ctx context.Context, name string) (string, error) {
	archive, err := program("iwato-netd", r.NetdBinary)
	if err != nil {
		return "", err
	}
	id, err := r.create(ctx, name, roleNetd, "--network", r.network(), "--stop-timeout", strconv.Itoa(int(netdDrain/time.Second)),
		"--mount", mount(r.channelVolume(), false, netproto.Dir), "--mount", mount(r.stateVolume(), false, netdStateDir),
		"--entrypoint", "/iwato-netd", r.Image)
	if err != nil {
		return "", err
	}
	if _, err = r.Run.Run(ctx, archive, "container", "cp", "-", id+":/"); err == nil {
		_, err = r.Run.Run(ctx, nil, "container", "start", id)
	}
	if err != nil {
		return "", errors.Join(err, r.remove(context.WithoutCancel(ctx), id))
	}
	return id, nil
}

// startOver replaces the volume of netd's files. No netd may use it.
func (r *Runtime) startOver(ctx context.Context, key []byte) (string, error) {
	all, err := r.containers(ctx, roleNetd)
	if err != nil {
		return "", err
	}
	for _, c := range all {
		if err := r.remove(ctx, c.ID); err != nil {
			return "", err
		}
	}
	r.netd, r.old = "", nil
	if _, err := r.Run.Run(ctx, nil, "volume", "remove", r.stateVolume()); err != nil {
		return "", err
	}
	if err := r.ensureVolume(ctx, r.stateVolume()); err != nil {
		return "", err
	}
	id, wrong, err := r.startNetd(ctx, key)
	if wrong {
		err = errors.New("iwato-netd refuses the key of its new files")
	}
	return id, err
}

// retire stops the other netds: those of other versions, also of an Iwato that
// ended meanwhile.
func (r *Runtime) retire(ctx context.Context) error {
	all, err := r.containers(ctx, roleNetd)
	if err != nil {
		return err
	}
	for _, c := range all {
		if c.ID == r.netd || slices.Contains(r.old, c.ID) {
			continue
		}
		if !c.State.Running {
			if err := r.remove(ctx, c.ID); err != nil {
				return err
			}
			continue
		}
		r.old = append(r.old, c.ID)
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), netdDrain+time.Minute)
			defer cancel()
			if _, err := r.Run.Run(ctx, nil, "container", "stop", "--time", strconv.Itoa(int(netdDrain/time.Second)), c.ID); err != nil {
				log.Printf("stopping the old iwato-netd: %v", err)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			r.drop(ctx, c.ID)
		}()
	}
	return nil
}

// drop removes an old netd, under mu.
func (r *Runtime) drop(ctx context.Context, id string) {
	if !slices.Contains(r.old, id) {
		return
	}
	if err := r.remove(ctx, id); err != nil {
		log.Printf("removing the old iwato-netd: %v", err)
	}
	r.old = slices.DeleteFunc(r.old, func(o string) bool { return o == id })
}

// Ask asks the netd that new connections go to.
func (r *Runtime) Ask(ctx context.Context, q netd.Request) (netd.Answer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.netd == "" {
		return netd.Answer{}, errors.New("iwato-netd is not running")
	}
	if q.Set != nil {
		// The connections of an old one do not outlive the policy that allowed
		// them. What it saves the current one saves again after it.
		for _, id := range slices.Clone(r.old) {
			if a, err := r.ask(ctx, id, q); err != nil || a.Error != "" {
				log.Printf("the old iwato-netd does not take the new state, and is removed: %v %s", err, a.Error)
				r.drop(context.WithoutCancel(ctx), id)
			}
		}
	}
	a, err := r.ask(ctx, r.netd, q)
	if err == nil && a.Error != "" {
		err = errors.New(a.Error)
	}
	return a, err
}

// ask is one request over an exec: secrets go by standard input.
func (r *Runtime) ask(ctx context.Context, id string, q netd.Request) (a netd.Answer, err error) {
	b, err := json.Marshal(q)
	if err != nil {
		return a, err
	}
	out, err := r.Run.Run(ctx, b, "container", "exec", "-i", "--user", asUser(sandboxinit.NetdID), id, "/iwato-netd", "admin")
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(out, &a); err != nil {
		return a, fmt.Errorf("iwato-netd's answer: %w", err)
	}
	return a, nil
}
