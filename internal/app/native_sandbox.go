package app

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"iwato/internal/native"
	"iwato/internal/netd"
	"iwato/internal/policy"
	"iwato/internal/sandboxinit"
	"iwato/internal/termbin"
)

// NewNative is the runtime for the sandboxes that list gives. configDir has
// iwato.json; forbidden are Iwato's own addresses.
func NewNative(e *Engine, configDir string, list func() []Sandbox, forbidden func() []netip.AddrPort) *Native {
	dir := filepath.Join(configDir, "native")
	n := &Native{
		rt: native.New(native.Options{Run: engineRunner{e}, Command: e.command, Docker: e.docker, Prefix: e.config.prefix(), Owner: e.config.Instance, Image: sandboxImage(), Dir: dir,
			InitBinary: termbin.Init(), NetdBinary: termbin.Netd()}),
		e: e, dir: dir, store: &policyStore{dir: filepath.Join(configDir, "policies")}, rec: newRecords(dir), sandboxes: list, forbidden: forbidden,
		timezone: e.config.Timezone, ready: make(chan struct{}),
	}
	n.workers = newWorkers(dir, nativeWorkers{n}, termbin.WorkerInit())
	return n
}

func (n *Native) rentals() *workers { return n.workers }
func (n *Native) boxID(name string) (string, error) {
	id, err := n.rec.of(name)
	return id.ID, err
}

// nativeWorkers is what the workers need of Native.
type nativeWorkers struct{ n *Native }

func (w nativeWorkers) Ask(ctx context.Context, q netd.Request) (netd.Answer, error) {
	return w.n.rt.Ask(ctx, q)
}
func (w nativeWorkers) Sync(ctx context.Context, again bool) error { return w.n.syncNetd(ctx, again) }
func (w nativeWorkers) boxes() (map[string]bool, error) {
	ids := map[string]bool{}
	for _, s := range w.n.sandboxes() {
		id, err := w.n.rec.of(s.Name)
		if err != nil {
			return nil, err
		}
		ids[id.ID] = true
	}
	return ids, nil
}

type engineRunner struct{ e *Engine }

func (r engineRunner) Run(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	const limit = 64 << 20 // netd's answers have up to 100 proposals of a sandbox
	out, err := r.e.cliWith(ctx, stdin, limit, args...)
	if err == nil && len(out) == limit {
		err = fmt.Errorf("%s %s printed too much", r.e.tool(), args[0])
	}
	return out, err
}

// nameLocks are locks by a sandbox's name.
type nameLocks struct {
	mu sync.Mutex
	m  map[string]*sync.Mutex
}

func (l *nameLocks) lock(name string) (unlock func()) {
	l.mu.Lock()
	if l.m == nil {
		l.m = map[string]*sync.Mutex{}
	}
	if l.m[name] == nil {
		l.m[name] = &sync.Mutex{}
	}
	m := l.m[name]
	l.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// Prepare installs iwato-init, has netd running with what is stored, and starts
// the sandboxes that ran when Iwato or the engine ended. The operations wait for
// it.
func (n *Native) Prepare(ctx context.Context) {
	n.bring.Lock()
	defer n.bring.Unlock()
	n.prepMu.Lock()
	ready := n.ready
	n.prepMu.Unlock()
	err := func() error {
		if err := n.takeOver(ctx); err != nil {
			return err
		}
		n.report("native_installing", nil, "サンドボックスの実行環境を用意しています…")
		if err := n.rt.Install(ctx); err != nil {
			return err
		}
		n.report("native_starting", nil, "サンドボックスの通信の仕組みを起動しています…")
		if err := n.rt.EnsureNetd(ctx); err != nil {
			return err
		}
		return n.Sync(ctx, true)
	}()
	n.prepMu.Lock()
	n.prepErr = err
	if n.prep = (ImageState{Phase: "ready"}); err != nil {
		n.prep = prepFailed("native", "native_failed", "the sandboxes' runtime could not be prepared", err)
	}
	close(ready)
	n.prepMu.Unlock()
	if err != nil {
		log.Printf("the sandboxes' runtime is not available: %v", english(err))
		return
	}
	n.told = n.rt.NetdID()
	told := n.told
	go func() {
		n.wake(ctx, told)
		n.bring.Lock()
		defer n.bring.Unlock()
		if n.Preparation().Phase != "ready" { // a reset
			return
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if err := n.rt.Collect(ctx); err != nil {
			log.Printf("old versions of iwato-init are kept: %v", english(err))
		}
	}()
}

func (n *Native) report(code string, params map[string]any, message string) {
	n.prepMu.Lock()
	defer n.prepMu.Unlock()
	n.prep = prepState("building", "native", code, params, message)
}

func (n *Native) Preparation() ImageState {
	n.prepMu.Lock()
	defer n.prepMu.Unlock()
	if n.prep.Phase == "" {
		return prepState("checking", "native", "native_waiting", nil, "サンドボックスの実行環境の準備を待っています…")
	}
	return n.prep
}

func (n *Native) RetryPreparation(ctx context.Context) bool {
	n.prepMu.Lock()
	defer n.prepMu.Unlock()
	if n.prep.Phase != "failed" {
		return false
	}
	n.ready, n.prepErr, n.prep = make(chan struct{}), nil, ImageState{}
	go n.Prepare(ctx)
	return true
}

func (n *Native) PrepareAgain(ctx context.Context) { go n.Prepare(ctx) }

// prepared waits for Prepare.
func (n *Native) prepared(ctx context.Context) error {
	if n.engineErr != nil {
		if err := n.engineErr(); err != nil {
			return err
		}
	}
	n.prepMu.Lock()
	ready := n.ready
	n.prepMu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	n.prepMu.Lock()
	defer n.prepMu.Unlock()
	if n.prepErr != nil {
		return errCodeEn("native_unavailable", map[string]any{"detail": safeCLIError(n.prepErr)}, "サンドボックスの実行環境を使えません: "+n.prepErr.Error(), "the sandboxes' runtime is not usable: "+english(n.prepErr), n.prepErr)
	}
	return nil
}

// Watch keeps netd running and told until ctx ends. A netd that is new, as after
// a restart of the engine, gets everything, and the sandboxes start again.
func (n *Native) Watch(ctx context.Context) {
	if n.workers != nil {
		go func() {
			n.prepMu.Lock()
			ready := n.ready
			n.prepMu.Unlock()
			select {
			case <-ready:
				n.workers.Run(ctx)
			case <-ctx.Done():
			}
		}()
	}
	failing := false
	for sleepCtx(ctx, watchEvery) {
		err := n.keep(ctx)
		if (err != nil) != failing {
			if failing = err != nil; failing {
				log.Printf("iwato-netd is not reached (trying again every %s): %v", watchEvery, english(err))
			} else {
				log.Print("iwato-netd is reached again")
			}
		}
	}
}

const watchEvery = 20 * time.Second

func (n *Native) keep(ctx context.Context) error {
	if n.engineErr != nil && n.engineErr() != nil {
		return nil // told elsewhere
	}
	n.bring.Lock()
	defer n.bring.Unlock()
	if n.Preparation().Phase != "ready" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := n.rt.EnsureNetd(ctx); err != nil {
		return err
	}
	id := n.rt.NetdID()
	if err := n.Sync(ctx, id != n.told); err != nil {
		return err
	}
	n.told = id
	go n.wake(context.WithoutCancel(ctx), id)
	return nil
}

// wakeTries is how often a sandbox is tried after netd or the engine started
// again, once per look of Watch.
const wakeTries = 3

// woken is what wake did for a sandbox since the netd that runs now.
type woken struct {
	netd string
	left int // tries
	busy bool
}

// wake starts the sandboxes that are to run and do not, and attaches the
// terminals of the others, whose screens Iwato watches (notifier.go), once for
// each netd.
func (n *Native) wake(ctx context.Context, netd string) {
	var all sync.WaitGroup
	for _, w := range n.sandboxes() {
		n.wakeMu.Lock()
		if n.woken == nil {
			n.woken = map[string]*woken{}
		}
		s := n.woken[w.Name]
		if s == nil {
			s = &woken{}
			n.woken[w.Name] = s
		}
		if !s.busy && s.netd != netd {
			s.netd, s.left = netd, wakeTries
		}
		skip := s.busy || s.left == 0
		if !skip {
			s.busy, s.left = true, s.left-1
		}
		n.wakeMu.Unlock()
		if skip {
			continue
		}
		all.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			box, err := n.rt.Box(ctx, w.Name)
			switch {
			case err != nil:
			case box.Running:
				n.giveEnv(ctx, w.Name)
				err = n.resume(ctx, w)
			case box.ID != "":
				err = n.restart(ctx, w)
			}
			if err != nil {
				log.Printf("sandbox %s: not brought back: %v", w.Name, english(err))
			}
			n.wakeMu.Lock()
			defer n.wakeMu.Unlock()
			if s.busy = false; err == nil {
				s.left = 0
			}
		})
	}
	all.Wait()
}

// operate marks the sandbox as being started or stopped, one at a time.
func (n *Native) operate(name, state string) (done func()) {
	unlock := n.operating.lock(name)
	n.prepMu.Lock()
	defer n.prepMu.Unlock()
	if n.busy == nil {
		n.busy = map[string]string{}
	}
	n.busy[name] = state
	delete(n.seen, name)
	n.changes++
	return func() {
		n.prepMu.Lock()
		delete(n.busy, name)
		n.changes++
		n.prepMu.Unlock()
		unlock()
	}
}

func (n *Native) restart(ctx context.Context, w Sandbox) error {
	defer n.operate(w.Name, "starting")()
	if k, err := n.rec.get(); err != nil || !k.Running[w.Name] { // it can have been stopped meanwhile
		return err
	}
	return n.start(ctx, w)
}

func (n *Native) Start(ctx context.Context, w Sandbox) error {
	if err := n.prepared(ctx); err != nil {
		return err
	}
	defer n.operate(w.Name, "starting")()
	err := n.start(ctx, w)
	if errors.Is(ctx.Err(), context.Canceled) {
		return errors.New("起動を待つのをやめました")
	}
	return err
}

func (n *Native) start(ctx context.Context, w Sandbox) error {
	box, err := n.rt.Box(ctx, w.Name)
	if err != nil {
		return err
	}
	if box.ID == "" {
		// Changing a large home's owner takes long: the rest has its own time.
		asked := ctx
		untimed, cancel := context.WithCancel(context.WithoutCancel(asked))
		defer cancel()
		defer context.AfterFunc(asked, func() {
			if errors.Is(asked.Err(), context.Canceled) {
				cancel()
			}
		})()
		if err := n.adopt(untimed, w); err != nil {
			return err
		}
		timed, done := context.WithTimeout(untimed, opTimeout("start"))
		defer done()
		ctx = timed
		if err := n.make(ctx, w); err != nil {
			return err
		}
	} else if err := n.syncNetd(ctx, false); err != nil {
		return err
	}
	id, err := n.rec.of(w.Name)
	if err != nil {
		return err
	}
	w = n.withLimits(w)
	if err := n.rt.StartBox(ctx, w.Name, sandboxinit.Config{Sandbox: id.ID, Secret: id.Secret, CA: id.CA, CPUs: w.CPUs, MemoryGiB: w.MemoryGiB}); err != nil {
		if box.Running { // before this start
			return err
		}
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		return errors.Join(err, n.rt.StopBox(stop, w.Name))
	}
	if err := n.rec.run(w.Name, true); err != nil {
		log.Printf("sandbox %s: it will not start by itself: %v", w.Name, english(err))
	}
	// Before the owner opens a terminal: the agents read these when they start.
	n.giveEnv(ctx, w.Name)
	n.placeAgentFiles(ctx, w.Name)
	return nil
}

// adopt gives the sandbox's user what is in its volumes, which can be of
// another user (OpenShell's).
func (n *Native) adopt(ctx context.Context, w Sandbox) error {
	id, err := n.rec.of(w.Name)
	if err != nil {
		return err
	}
	for _, p := range w.volumePaths() {
		v := persistVolume(n.e.config, w, p)
		if had, err := n.e.inspect(ctx, "volume", v); err != nil {
			return err
		} else if had == nil {
			continue
		} else if err := n.e.checkOwner(had, v); err != nil {
			return err
		}
		if err := n.rt.Adopt(ctx, v, id.UID); err != nil {
			return err
		}
	}
	return nil
}

// make creates the sandbox's container. What Iwato keeps of the sandbox (its
// providers and policy) is of the first one.
func (n *Native) make(ctx context.Context, w Sandbox) error {
	image := cmp.Or(w.Image, sandboxImage())
	if n.e.imageID(ctx, image) == "" {
		if _, err := n.e.run(ctx, "image", "pull", image); err != nil {
			return err
		}
	}
	b := native.Box{Name: w.Name, Image: image, Home: homeDir, Env: sandboxEnv(w), GPU: w.GPU}
	id, err := n.rec.of(w.Name)
	if err != nil {
		return err
	}
	b.UID = id.UID
	for _, p := range w.volumePaths() {
		v := persistVolume(n.e.config, w, p)
		if err := n.e.volume(ctx, v, map[string]string{sandboxKey: w.Name, pathKey: p}); err != nil {
			return err
		}
		b.Volumes = append(b.Volumes, native.Volume{Name: v, Path: p})
	}
	if id.Attached == nil {
		if err := n.changeKept(ctx, func(k *kept) error {
			id := k.Sandboxes[w.Name]
			id.Attached = map[string]string{}
			for _, name := range w.Providers {
				if _, ok := k.Providers[name]; ok {
					id.Attached[name] = rand.Text()
				}
			}
			k.Sandboxes[w.Name] = id
			return nil
		}); err != nil {
			return err
		}
	}
	list, attached, err := n.ListProviders(ctx)
	if err != nil {
		return err
	}
	if _, err := n.changePolicy(ctx, w, PolicyNote{Kind: "create", Message: "The sandbox's first policy"}, func(cur *storedPolicy) (map[string]policy.Rule, error) {
		if cur.version > 0 {
			return nil, errNoChange
		}
		return withProviderInitialRules(initialNetworkPolicies(w), list, attached[w.Name])
	}); err != nil {
		return err
	}
	if err := n.Sync(ctx, true); err != nil {
		return err
	}
	if err := n.rt.CreateBox(ctx, b); err != nil {
		return err
	}
	// The engine gave a new home what the image has there, of the image's user.
	if err := n.adopt(ctx, w); err != nil {
		return errors.Join(err, n.rt.RemoveBox(context.WithoutCancel(ctx), w.Name)) // the next start does it again
	}
	return nil
}

// steadyFor is how long a container that cannot be read counts as it last was:
// a busy computer makes the engine slow, and the sandbox runs on.
const steadyFor = time.Minute

type seenBox struct {
	native.BoxState
	at time.Time
}

// steady keeps what was read of a container, and is that when err says that it
// could not be read. changes is n.changes from before the reading.
func (n *Native) steady(name string, changes int, box native.BoxState, err error, now time.Time) (native.BoxState, error) {
	n.prepMu.Lock()
	defer n.prepMu.Unlock()
	if err != nil {
		log.Printf("sandbox %s: its state could not be read: %s", name, safeCLIError(err))
		if last, ok := n.seen[name]; ok && now.Sub(last.at) < steadyFor {
			return last.BoxState, nil
		}
		return box, err
	}
	if changes == n.changes { // else it can be from before a start or a stop
		if n.seen == nil {
			n.seen = map[string]seenBox{}
		}
		n.seen[name] = seenBox{box, now}
	}
	return box, nil
}

func (n *Native) Status(ctx context.Context, w Sandbox) Status {
	s := Status{Name: w.Name, State: "not-created"}
	n.prepMu.Lock()
	ready, busy, changes := n.ready, n.busy[w.Name], n.changes
	n.prepMu.Unlock()
	select {
	case <-ready:
	default:
		s.Detail = n.Preparation().Message
		return s
	}
	if busy != "" {
		s.State = busy
		return s
	}
	err := n.prepared(ctx)
	var box native.BoxState
	if err == nil {
		box, err = n.rt.Box(ctx, w.Name)
		box, err = n.steady(w.Name, changes, box, err, time.Now())
	}
	switch {
	case err != nil:
		s.State, s.Detail = "error", err.Error()
		return s
	case box.ID == "":
		return s
	case box.Running:
		s.State = "running"
	default:
		s.State = "stopped"
	}
	if w.Image == "" && box.ImageID != "" {
		now := n.e.imageID(ctx, sandboxImage())
		s.ImageOutdated = now != "" && now != box.ImageID
	}
	return s
}

func (n *Native) Stop(ctx context.Context, w Sandbox) error {
	if err := n.prepared(ctx); err != nil {
		return err
	}
	defer n.operate(w.Name, "stopping")()
	if err := n.rec.run(w.Name, false); err != nil {
		return err
	}
	n.dropTerminals(w.Name)
	return n.rt.StopBox(ctx, w.Name)
}

// Delete removes the container; with purge also the volumes.
func (n *Native) Delete(ctx context.Context, w Sandbox, purge bool) error {
	if err := n.prepared(ctx); err != nil {
		return err
	}
	defer n.operate(w.Name, "stopping")()
	return n.delete(ctx, w, purge)
}

func (n *Native) delete(ctx context.Context, w Sandbox, purge bool) error {
	if err := n.rec.run(w.Name, false); err != nil {
		return err
	}
	n.dropTerminals(w.Name)
	if err := n.rt.RemoveBox(ctx, w.Name); err != nil || !purge {
		return err
	}
	for _, p := range w.volumePaths() {
		if err := n.e.removeVolume(ctx, persistVolume(n.e.config, w, p)); err != nil {
			return err
		}
	}
	return nil
}

// ApplyLimits gives a running sandbox the configuration's limits.
func (n *Native) ApplyLimits(ctx context.Context, w Sandbox) (native.LimitsResult, error) {
	if err := n.prepared(ctx); err != nil {
		return native.LimitsResult{}, err
	}
	defer n.operating.lock(w.Name)()
	w = n.withLimits(w)
	return n.rt.SetLimits(ctx, w.Name, w.CPUs, w.MemoryGiB)
}

// withLimits is w with the configuration's limits, which can have changed since
// w was read. Under w's operating lock, the last ones saved are applied last.
func (n *Native) withLimits(w Sandbox) Sandbox {
	for _, now := range n.sandboxes() {
		if now.Name == w.Name {
			w.CPUs, w.MemoryGiB = now.CPUs, now.MemoryGiB
		}
	}
	return w
}

func (n *Native) Exists(ctx context.Context, w Sandbox) (bool, error) {
	if err := n.prepared(ctx); err != nil {
		return false, err
	}
	box, err := n.rt.Box(ctx, w.Name)
	return box.ID != "", err
}

func (n *Native) Volumes(ctx context.Context) ([]Volume, error) { return n.e.volumes(ctx) }

func (n *Native) RemoveVolume(ctx context.Context, name string) error {
	return n.e.removeVolume(ctx, name)
}

func (n *Native) GPUAvailable(ctx context.Context) bool { return n.e.gpuAvailable(ctx) }

// Reset deletes the sandboxes with their volumes, netd, the image and what Iwato
// keeps of them.
func (n *Native) Reset(ctx context.Context, sandboxes []Sandbox, step func(code string, params map[string]any, text string)) []resetWarn {
	n.bring.Lock()
	defer n.bring.Unlock()
	n.prepMu.Lock()
	select {
	case <-n.ready: // the operations wait for the next preparation
		n.ready = make(chan struct{})
	default:
	}
	n.prepErr, n.prep = nil, prepState("building", "native", "resetting", nil, "リセットしています…")
	n.prepMu.Unlock()
	var warnings []resetWarn
	warnTo := func(code string, params map[string]any, what string, err error) {
		warnings = append(warnings, failedTo(code, params, what, err)...)
	}
	if _, err := os.Stat(n.openShellDir()); err == nil { // its containers use the volumes
		err := os.WriteFile(filepath.Join(n.openShellDir(), takenOverFile), nil, 0o600) // for the next start, when some of it fails
		if err == nil {
			err = n.removeOpenShell(ctx)
		}
		if err == nil {
			err = os.RemoveAll(n.openShellDir())
		}
		warnTo("native", nil, "could not remove OpenShell", err)
	}
	step("sandboxes", nil, "deleting the sandboxes")
	for _, sb := range sandboxes {
		step("sandbox", map[string]any{"name": sb.Name}, "deleting sandbox "+sb.Name)
		warnTo("sandbox", map[string]any{"name": sb.Name}, "could not delete sandbox "+sb.Name, func() error {
			defer n.operate(sb.Name, "stopping")()
			return n.delete(ctx, sb, true)
		}())
	}
	step("native", nil, "deleting the sandboxes' runtime")
	warnTo("native", nil, "could not delete all of the sandboxes' runtime", n.rt.RemoveAll(ctx))
	// Once no container mounts them.
	step("volumes", nil, "deleting the volumes left")
	if vols, err := n.e.volumes(ctx); err != nil {
		warnTo("volume_list", nil, "could not list the volumes", err)
	} else {
		for _, v := range vols {
			warnTo("volume", map[string]any{"name": v.Name}, "could not delete volume "+v.Name, n.e.removeVolume(ctx, v.Name))
		}
	}
	step("images", nil, "deleting the images")
	warnings = append(warnings, n.e.removeOwnImages(ctx, filepath.Dir(n.dir))...)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.rec.mu.Lock()
	n.rec.last = nil
	returning, err := n.workers.reset(ctx, func() error { return os.RemoveAll(n.dir) })
	n.rec.mu.Unlock()
	warnTo("workers", nil, "could not return the rented workers", returning)
	warnTo("folder", map[string]any{"folder": filepath.Base(n.dir)}, "could not delete "+n.dir, err)
	n.readMu.Lock()
	n.read = nil
	n.readMu.Unlock()
	n.termMu.Lock()
	n.terms, n.termStarted, n.termVersion = nil, nil, nil
	n.termMu.Unlock()
	return warnings
}

// run notes whether the sandbox is to run, also after a restart of the engine.
func (r *records) run(name string, yes bool) error {
	k, err := r.get()
	if err != nil || k.Running[name] == yes {
		return err
	}
	return r.change(func(k *kept) error {
		k.Running = maps.Clone(k.Running)
		if k.Running == nil {
			k.Running = map[string]bool{}
		}
		if k.Running[name] = yes; !yes {
			delete(k.Running, name)
		}
		return nil
	})
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
