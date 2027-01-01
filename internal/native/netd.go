package native

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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
)

const (
	netdReady = 30 * time.Second // for a started netd to answer
	// netdDrain is how long an old netd may finish its connections.
	netdDrain = time.Hour
	setWait   = time.Minute // for all netds to take a state

	versionLabel = "iwato.version"

	netdStateDir = "/var/lib/iwato-netd"
)

func (r *Runtime) keyFile() string { return filepath.Join(r.Dir, "netd-key") }

// key is that of netd's files, made when there is none.
func (r *Runtime) key() ([]byte, error) {
	k, err := protect.Load(r.keyFile())
	switch {
	case err == nil && len(k) == 32:
		return k, nil
	case err == nil:
		err = errors.New("not a key")
		fallthrough
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("%s cannot be read (without it, Iwato starts over and the providers' sign-ins are lost): %w", r.keyFile(), err)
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

// version tells netd's binaries apart.
func (r *Runtime) version() string {
	sum := sha256.Sum256(r.NetdBinary)
	return hex.EncodeToString(sum[:8])
}

// EnsureNetd has this version's netd running and unlocked, and the others told
// to stop once their connections have ended. It is cheap when nothing is to be
// done. When what netd kept does not open with the key, netd starts over: its
// answers lack the grants it had.
func (r *Runtime) EnsureNetd(ctx context.Context) error {
	r.changing.Lock()
	defer r.changing.Unlock()
	id, _ := r.current()
	if id == "" || !r.serves(ctx, id) {
		var err error
		if id, err = r.startNetd(ctx); err != nil {
			return err
		}
		r.mu.Lock()
		r.netd = id
		r.mu.Unlock()
		r.retired = false
	}
	if r.retired {
		return nil
	}
	if err := r.retire(ctx, id); err != nil {
		return err
	}
	r.retired = true
	return nil
}

func (r *Runtime) current() (id string, old []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.netd, slices.Clone(r.old)
}

func (r *Runtime) serves(ctx context.Context, id string) bool {
	a, err := r.ask(ctx, id, netd.Request{})
	return err == nil && !a.Locked && !a.Stopping
}

// startNetd finds this version's netd, or starts one, and unlocks it.
func (r *Runtime) startNetd(ctx context.Context) (string, error) {
	key, err := r.key()
	if err != nil {
		return "", err
	}
	all, err := r.containers(ctx, roleNetd)
	if err != nil {
		return "", err
	}
	_, old := r.current()
	for _, c := range all {
		if !c.State.Running || c.label(versionLabel) != r.version() || slices.Contains(old, c.ID) {
			continue
		}
		if a, err := r.ask(ctx, c.ID, netd.Request{}); err != nil || a.Stopping {
			continue
		}
		// One that refuses the key is replaced as any other.
		if wrong, err := r.unlock(ctx, c.ID, key); err == nil && !wrong {
			return c.ID, nil
		}
	}
	id, err := r.createNetd(ctx)
	if err != nil {
		return "", err
	}
	wrong, err := r.unlock(ctx, id, key)
	if wrong {
		log.Print("netd's files do not open with Iwato's key: starting over with empty ones")
		if err := r.empty(ctx); err != nil {
			return "", err
		}
		if id, err = r.createNetd(ctx); err != nil {
			return "", err
		}
		if wrong, err = r.unlock(ctx, id, key); wrong {
			err = errors.New("iwato-netd refuses the key of its new files")
		}
	}
	if err != nil {
		return "", errors.Join(err, r.remove(context.WithoutCancel(ctx), id))
	}
	return id, nil
}

// unlock waits until a started netd takes the key. wrong: it is not the files'.
func (r *Runtime) unlock(ctx context.Context, id string, key []byte) (wrong bool, err error) {
	deadline := time.Now().Add(netdReady)
	for {
		a, err := r.ask(ctx, id, netd.Request{Unlock: key})
		switch {
		case err == nil && a.WrongKey:
			return true, nil
		case err == nil && a.Error == "" && !a.Locked:
			return false, nil
		case err == nil:
			err = errors.New(a.Error)
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			logs, _ := r.Run.Run(ctx, nil, "container", "logs", "--tail", "20", id)
			return false, fmt.Errorf("iwato-netd does not start: %w: %s", err, strings.TrimSpace(string(logs)))
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (r *Runtime) createNetd(ctx context.Context) (string, error) {
	// The engine makes a volume that is missing without our label.
	for _, v := range []string{r.channelVolume(), r.stateVolume()} {
		if err := r.ensureVolume(ctx, v); err != nil {
			return "", err
		}
	}
	var network struct{}
	if ok, err := r.inspect(ctx, "network", r.network(), &network); err != nil {
		return "", err
	} else if !ok {
		if _, err := r.Run.Run(ctx, nil, "network", "create", r.network()); err != nil {
			return "", err
		}
	}
	archive, err := program("iwato-netd", r.NetdBinary)
	if err != nil {
		return "", err
	}
	id, err := r.create(ctx, r.Prefix+"-netd-"+strings.ToLower(rand.Text()[:10]), roleNetd, "--label", versionLabel+"="+r.version(),
		"--network", r.network(), "--stop-timeout", strconv.Itoa(int(netdDrain/time.Second)),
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

// empty removes every netd and the volume of their files.
func (r *Runtime) empty(ctx context.Context) error {
	all, err := r.containers(ctx, roleNetd)
	if err != nil {
		return err
	}
	for _, c := range all {
		if err := r.remove(ctx, c.ID); err != nil {
			return err
		}
	}
	r.mu.Lock()
	r.netd, r.old = "", nil
	r.mu.Unlock()
	_, err = r.Run.Run(ctx, nil, "volume", "remove", r.stateVolume())
	return err
}

// retire stops the netds but id: those of other versions, also of an Iwato that
// ended meanwhile, and what is left of one that crashed.
func (r *Runtime) retire(ctx context.Context, id string) error {
	all, err := r.containers(ctx, roleNetd)
	if err != nil {
		return err
	}
	_, old := r.current()
	for _, c := range all {
		if c.ID == id || slices.Contains(old, c.ID) {
			continue
		}
		if !c.State.Running {
			if err := r.remove(ctx, c.ID); err != nil {
				return err
			}
			continue
		}
		r.mu.Lock()
		r.old = append(r.old, c.ID)
		r.mu.Unlock()
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), netdDrain+time.Minute)
			defer cancel()
			if _, err := r.Run.Run(ctx, nil, "container", "stop", "--time", strconv.Itoa(int(netdDrain/time.Second)), c.ID); err != nil {
				log.Printf("stopping the old iwato-netd: %v", err)
			}
			if err := r.drop(ctx, c.ID); err != nil {
				log.Printf("removing the old iwato-netd: %v", err)
			}
		}()
	}
	return nil
}

// drop removes an old netd, if it is still there.
func (r *Runtime) drop(ctx context.Context, id string) error {
	if _, old := r.current(); !slices.Contains(old, id) {
		return nil
	}
	if err := r.remove(ctx, id); err != nil {
		var c container
		if ok, ierr := r.inspect(ctx, "container", id, &c); ok || ierr != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.old = slices.DeleteFunc(r.old, func(o string) bool { return o == id })
	return nil
}

// Ask asks the netd that new connections go to.
func (r *Runtime) Ask(ctx context.Context, q netd.Request) (netd.Answer, error) {
	if q.Set != nil {
		return r.set(ctx, q)
	}
	id, _ := r.current()
	return r.askOne(ctx, id, q)
}

// set gives every netd the state, in the order of the calls and whether or not
// the caller still waits: the connections of an old one do not outlive the
// policy that allowed them. What an old one saves the current one saves after it.
func (r *Runtime) set(ctx context.Context, q netd.Request) (netd.Answer, error) {
	r.changing.Lock()
	defer r.changing.Unlock()
	if !r.retired {
		return netd.Answer{}, errors.New("iwato-netd is not ready") // others may run that this would not reach
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), setWait)
	defer cancel()
	id, old := r.current()
	var left error
	for _, o := range old {
		one, cancel := context.WithTimeout(ctx, setWait/4)
		q := uncounted(q)
		_, err := r.askOne(one, o, q)
		if err != nil {
			_, err = r.askOne(one, o, withoutViews(q))
		}
		if err != nil {
			log.Printf("the old iwato-netd does not take the new state, and is removed: %v", err)
			left = errors.Join(left, r.drop(ctx, o))
		}
		cancel()
	}
	a, err := r.askOne(ctx, id, q)
	return a, errors.Join(err, left)
}

// uncounted leaves out the workers whose traffic is limited: two netds would
// each count only their part of it.
func uncounted(q netd.Request) netd.Request {
	set := *q.Set
	set.Sandboxes = slices.Clone(set.Sandboxes)
	for i, s := range set.Sandboxes {
		set.Sandboxes[i].Workers = slices.DeleteFunc(slices.Clone(s.Workers), func(w netd.WorkerState) bool { return w.Most > 0 })
	}
	q.Set = &set
	return q
}

// withoutViews leaves out what only answers agents: an old netd refuses fields
// it does not know, and its connections do not depend on these.
func withoutViews(q netd.Request) netd.Request {
	set := *q.Set
	set.Sandboxes = slices.Clone(set.Sandboxes)
	for i := range set.Sandboxes {
		set.Sandboxes[i].WorkerView = nil
	}
	q.Set = &set
	return q
}

func (r *Runtime) askOne(ctx context.Context, id string, q netd.Request) (netd.Answer, error) {
	if id == "" {
		return netd.Answer{}, errors.New("iwato-netd is not running")
	}
	a, err := r.ask(ctx, id, q)
	if err == nil && a.Error != "" {
		err = errors.New(a.Error)
	}
	return a, err
}
