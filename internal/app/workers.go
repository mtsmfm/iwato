package app

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"iwato/internal/netd"
	"iwato/internal/protect"
	"iwato/internal/rent"
	"iwato/internal/worker"
)

// workers rents and returns the sandboxes' workers (ADR 0053): it answers what
// the agents ask at netd's desk, and compares its book with the providers'
// lists.
type workers struct {
	path    string // "": only in memory
	init    []byte // iwato-init for the machines, gzip; nil: nothing is rented
	runtime workersRuntime
	source  func(name, key string) rent.Source
	send    func(ctx context.Context, to netip.AddrPort, init []byte, key ed25519.PublicKey) error

	mu   sync.Mutex
	last *workersKept    // another one after each change
	sent map[string]bool // the rentals that got iwato-init, or are getting it

	// renting is held for reading from a reservation until the provider's
	// answer is saved, so that a reset misses no machine.
	renting sync.RWMutex

	// extending is held from reading a rental's end until the new one is booked:
	// the provider's must not go back.
	extending sync.Mutex

	// failed are the hosts, by source, whose machine did not become a worker.
	failed map[string]time.Time // under mu

	// Under mu, by sandbox: what its agents were shown, by the name they rent it
	// by, and the workers that ended by themselves.
	offered map[string]map[string]offered
	ended   map[string][]netd.WorkerEnded

	taken map[string]bool // step's: the requests at the desk that were taken
	// By sandbox, under mu: the requests being answered, and when the last ones
	// that ask a provider came.
	busy  map[string]int
	asked map[string][]time.Time
}

type workersRuntime interface {
	Ask(context.Context, netd.Request) (netd.Answer, error)
	// Sync has netd told what State and View say.
	Sync(ctx context.Context, again bool) error
	// boxes are the ids of the sandboxes there are.
	boxes() (map[string]bool, error)
}

type workersKept struct {
	// Prefix starts the tags of this Iwato's machines at the providers.
	Prefix string            `json:"prefix"`
	Keys   map[string]string `json:"keys"` // the owner's API keys, by source
	Book   rent.Book         `json:"book"`
}

const (
	workerPort = 7000

	deskEvery    = 3 * time.Second
	compareEvery = 30 * time.Second
	// rentWait is for the agent's request, within netd's wait.
	rentWait = 80 * time.Second
	// workerReady is how long a machine may take until it is reached.
	// The boot gives apt-get 10 minutes, after an image of some GB.
	workerReady = 30 * time.Minute
	// listWait bounds a provider's list, page after page.
	listWait = 2 * time.Minute
	// failedWait is how long a host whose machine did not become a worker is
	// not rented from.
	failedWait = time.Hour
	// unclearWait is how long after an unclear answer a machine may still turn up.
	unclearWait = 10 * time.Minute
	// stopMargin is after a rental's end, by which the worker has ended itself.
	stopMargin = rent.Grace
	// mostBusy are a sandbox's requests answered at once, and mostAsked those in
	// a minute that ask a provider, whose limits the returns need too.
	mostBusy  = 4
	mostAsked = 6
	// offerWait is how long an offer that was shown can be rented, endedWait how
	// long an end is told.
	offerWait = 10 * time.Minute
	endedWait = time.Hour
	// rentTries is how many offers are tried: another may have taken one.
	rentTries = 3
)

func newWorkers(dir string, rt workersRuntime, init []byte) *workers {
	w := &workers{runtime: rt, init: init, send: worker.Send, sent: map[string]bool{}, busy: map[string]int{}, asked: map[string][]time.Time{}, failed: map[string]time.Time{}, offered: map[string]map[string]offered{}, ended: map[string][]netd.WorkerEnded{}, source: func(name, key string) rent.Source {
		switch name {
		case "runpod":
			return rent.NewRunPod(key)
		case "vast":
			return rent.NewVast(key)
		case "modal":
			return rent.NewModal(key)
		}
		return nil
	}}
	if dir != "" {
		w.path = filepath.Join(dir, "workers")
	}
	return w
}

// load reads what is kept, under mu.
func (w *workers) load() (*workersKept, error) {
	if w.last != nil {
		return w.last, nil
	}
	k := &workersKept{}
	b, err := []byte(nil), os.ErrNotExist
	if w.path != "" {
		b, err = protect.Load(w.path)
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		k.Prefix = "iwato-" + strings.ToLower(rand.Text()[:8]) + "-"
	case err != nil:
		return nil, fmt.Errorf("the workers' records: %w", err)
	default:
		if json.Unmarshal(b, k) != nil || k.Prefix == "" { // without one every machine would be Iwato's
			return nil, errors.New("the workers' records are damaged") // the error could quote a key
		}
	}
	k.Book = k.Book.Copy()
	// One from before ADR 0060 does not tell how much is for which source.
	maps.DeleteFunc(k.Book.Budgets, func(_ string, b rent.Budget) bool { return len(b.Sources) == 0 })
	w.last = k
	return k, nil
}

func (w *workers) get() (workersKept, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	k, err := w.load()
	if err != nil {
		return workersKept{}, err
	}
	return *k, nil // replaced, not changed
}

func (w *workers) kept() *workersKept {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

// change saves what f makes of a copy.
func (w *workers) change(f func(*workersKept) error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	k, err := w.load()
	if err != nil {
		return err
	}
	next := &workersKept{Prefix: k.Prefix, Keys: map[string]string{}, Book: k.Book.Copy()}
	for s, key := range k.Keys {
		next.Keys[s] = key
	}
	if err := f(next); err != nil {
		return err
	}
	if w.path != "" {
		b, err := json.Marshal(next)
		if err == nil {
			err = os.MkdirAll(filepath.Dir(w.path), 0o700)
		}
		if err == nil {
			err = protect.Save(w.path, b)
		}
		if err != nil {
			return err
		}
	}
	w.last = next
	return nil
}

// tell fills in what netd is told of a sandbox.
func (w *workers) tell(s *netd.SandboxState) error {
	k, err := w.get()
	if err != nil {
		return err
	}
	b, ok := k.Book.Budgets[s.ID]
	rentals := k.Book.Of(s.ID)
	if !ok && len(rentals) == 0 {
		return nil
	}
	s.WorkerView = &netd.WorkerView{Left: leftAt(k.Book, s.ID), MostAtOnce: b.Workers, MostHours: b.Longest.Hours(), Images: shownImages(), Workers: []netd.WorkerShown{}, Ended: w.endedOf(s.ID)}
	for _, r := range rentals {
		s.WorkerView.Workers = append(s.WorkerView.Workers, *shown(r))
		if r.Address.IsValid() && !r.Ending {
			s.Workers = append(s.Workers, netd.WorkerState{Name: r.Name, Address: r.Address, Owner: r.Owner, Ends: r.Ends, Most: mostCarried(r), Carried: r.Carried})
		}
	}
	return nil
}

// leftAt is what is left at each source the sandbox has a budget for.
func leftAt(b rent.Book, box string) string {
	var left []string
	for _, s := range slices.Sorted(maps.Keys(b.Budgets[box].Sources)) {
		left = append(left, max(b.Left(box, s), 0).String()+" at "+s)
	}
	return cmp.Or(strings.Join(left, ", "), "$0.00")
}

func shown(r rent.Rental) *netd.WorkerShown {
	state := netd.WorkerPreparing
	if r.Ending {
		state = netd.WorkerEnding
	} else if r.Seen {
		state = netd.WorkerReady
	}
	o := r.Offer
	return &netd.WorkerShown{Name: r.Name, Host: r.Name + ".iwato.internal", State: state, Image: r.Image, CPUs: o.CPUs, MemoryGiB: o.MemoryGiB, DiskGiB: o.DiskGiB,
		GPUs: o.GPUs, GPUModel: o.GPUModel, GPUMemory: o.GPUMemory, Interruptible: o.Interruptible, Ends: r.Ends, HourlyCost: o.Rate.String(), Source: r.Source, Country: o.Country, Tier: o.Known.Tier, TrafficGB: r.TrafficGB, CarriedGB: gigabytes(r.Carried)}
}

// mostCarried leaves room for measuring the line and renewing the lease.
func mostCarried(r rent.Rental) int64 {
	if r.TrafficGB == 0 {
		return 0
	}
	return int64(r.TrafficGB*1e9) + 100e6
}

func gigabytes(bytes int64) float64 { return math.Ceil(float64(bytes)/1e7) / 100 }

// Run goes on until ctx ends.
func (w *workers) Run(ctx context.Context) {
	// Apart: neither a slow provider nor a missing netd holds up the other.
	go repeat(ctx, compareEvery, func() error { return w.compare(ctx, time.Now()) })
	repeat(ctx, deskEvery, func() error { return w.step(ctx) })
}

func repeat(ctx context.Context, every time.Duration, f func() error) {
	failing := false
	for sleepCtx(ctx, every) {
		err := f()
		if (err != nil) != failing {
			if failing = err != nil; failing {
				log.Printf("workers (trying again every %s): %v", every, english(err))
			}
		}
	}
}

// step looks at the desk.
func (w *workers) step(ctx context.Context) error {
	k, err := w.get()
	if err != nil {
		return err
	}
	if len(k.Book.Budgets) > 0 || len(k.Book.Rentals) > 0 {
		a, err := w.runtime.Ask(ctx, netd.Request{Desk: true})
		if err != nil {
			return err
		}
		w.seen(a.Workers)
		w.carried(a.Carried, 50e6)
		taken := map[string]bool{}
		for box, asks := range a.Desk {
			for _, ask := range asks {
				if w.taken[ask.ID] {
					taken[ask.ID] = true
				} else if w.begin(box) {
					taken[ask.ID] = true
					go func() {
						defer w.finish(box)
						w.answer(ctx, box, ask)
					}()
				}
			}
		}
		w.taken = taken
	}
	return nil
}

// begin and finish count the requests of a sandbox being answered: one that
// hangs up and asks again gets no more of them.
func (w *workers) begin(box string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.busy[box] >= mostBusy {
		return false
	}
	w.busy[box]++
	return true
}

func (w *workers) finish(box string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.busy[box]--; w.busy[box] == 0 {
		delete(w.busy, box)
	}
}

// often refuses a sandbox that has a provider asked too often.
func (w *workers) often(box string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	last := slices.DeleteFunc(slices.Clone(w.asked[box]), func(t time.Time) bool { return now.Sub(t) > time.Minute })
	if len(last) >= mostAsked {
		return &workerRefusal{"try_again", "too many requests: wait a minute"}
	}
	w.asked[box] = append(last, now)
	return nil
}

func (w *workers) seen(connected map[string]map[string]bool) {
	k, err := w.get()
	if err != nil {
		return
	}
	for id, r := range k.Book.Rentals {
		if !r.Seen && connected[r.Box][r.Name] {
			if err := w.change(func(k *workersKept) error { return k.Book.Update(id, func(r *rent.Rental) { r.Seen = true }) }); err != nil {
				log.Printf("workers: %v", err)
			}
		}
	}
}

// recount has what was carried written down to the last byte.
func (w *workers) recount(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	a, err := w.runtime.Ask(ctx, netd.Request{})
	if err == nil && a.CarriedError != "" {
		err = errors.New(a.CarriedError)
	}
	if err == nil {
		w.carried(a.Carried, 1)
	}
	return err
}

// carried writes down what was carried to and from the workers, once it is step
// bytes more.
func (w *workers) carried(by map[string]int64, step int64) {
	k, err := w.get()
	if err != nil {
		return
	}
	for id, r := range k.Book.Rentals {
		if n := by[netd.CarriedKey(r.Owner)]; r.TrafficGB > 0 && n >= r.Carried+step {
			if err := w.change(func(k *workersKept) error { return k.Book.Update(id, func(r *rent.Rental) { r.Carried = n }) }); err != nil {
				log.Printf("workers: %v", err)
			}
		}
	}
}

func (w *workers) answer(ctx context.Context, box string, ask netd.WorkerAsk) {
	ctx, cancel := context.WithTimeout(ctx, rentWait)
	defer cancel()
	d := netd.WorkerDone{Sandbox: box, ID: ask.ID}
	before := w.kept()
	var r rent.Rental
	var err error
	if ask.Kind == netd.AskOffers {
		d.Offers, err = w.show(ctx, box, ask.Rent)
	} else {
		r, err = w.do(ctx, box, ask)
	}
	var refused *workerRefusal
	switch {
	case err == nil && ask.Kind == netd.AskOffers:
	case err == nil:
		d.Worker = shown(r)
	case errors.As(err, &refused):
		d.Code, d.Detail = refused.code, refused.detail
	default:
		log.Printf("workers: %s: %v", ask.Kind, english(err)) // the owner's: it may name the provider
		d.Code, d.Detail = "failed", "Iwato could not do it; its log says why"
	}
	late := context.WithoutCancel(ctx)
	// "no_such_worker": netd still shows one that is gone.
	if w.kept() != before || refused != nil && refused.code == "no_such_worker" {
		if err := w.runtime.Sync(late, true); err != nil {
			log.Printf("workers: telling iwato-netd: %v", english(err))
		}
	}
	if _, err := w.runtime.Ask(late, netd.Request{Done: &d}); err != nil {
		log.Printf("workers: answering: %v", english(err))
	}
}

// workerRefusal is a no with what the agent is told.
type workerRefusal struct{ code, detail string }

func (e *workerRefusal) Error() string { return e.code + ": " + e.detail }

func (w *workers) do(ctx context.Context, box string, ask netd.WorkerAsk) (rent.Rental, error) {
	if ask.Kind == netd.AskRent {
		return w.rent(ctx, box, ask.Rent)
	}
	if ask.Kind == netd.AskExtend {
		w.extending.Lock()
		defer w.extending.Unlock()
	}
	k, err := w.get()
	if err != nil {
		return rent.Rental{}, err
	}
	if ask.Kind == netd.AskReturn {
		return w.giveBackOne(ctx, k, box, ask.Name)
	}
	of := k.Book.Of(box)
	i := slices.IndexFunc(of, func(r rent.Rental) bool { return r.Name == ask.Name && !r.Ending })
	if i < 0 {
		return rent.Rental{}, &workerRefusal{"no_such_worker", "there is no such worker (any more)"}
	}
	r := of[i]
	switch ask.Kind {
	case netd.AskExtend:
		ends := r.Ends.Add(hours(ask.Rent.Hours))
		if err := budgeted(k.Book, box, k.Book.Copy().Extend(r.ID, ends, ask.Rent.TrafficGB)); err != nil {
			return r, err
		}
		if err := w.often(box); err != nil {
			return r, err
		}
		if s := w.sourceOf(k, r); s != nil && r.Machine != "" && ends != r.Ends {
			// First: the machine may stop later than what is paid for, not sooner.
			if err := s.Keep(ctx, r.Machine, ends.Add(stopMargin)); err != nil {
				return r, budgeted(k.Book, box, err)
			}
		}
		if err := w.change(func(k *workersKept) error {
			return budgeted(k.Book, box, k.Book.Extend(r.ID, ends, ask.Rent.TrafficGB))
		}); err != nil {
			return r, err
		}
		r.Ends = ends
		if r.TrafficGB > 0 {
			r.TrafficGB += ask.Rent.TrafficGB
		}
		return r, nil
	}
	return r, fmt.Errorf("an unknown request %q", ask.Kind)
}

func hours(h float64) time.Duration {
	return time.Duration(math.Min(h, 24*365) * float64(time.Hour))
}

// budgeted words the book's refusals for the agent.
func budgeted(b rent.Book, box string, err error) error {
	switch {
	case errors.Is(err, rent.ErrOverBudget):
		return &workerRefusal{"over_budget", fmt.Sprintf("left of the budget: %s; ask for less time or traffic, a cheaper machine or another source, or ask the owner to add to it", leftAt(b, box))}
	case errors.Is(err, rent.ErrNotCounted):
		return &workerRefusal{"invalid_request", "this worker's traffic is not limited"}
	case errors.Is(err, rent.ErrNoLonger):
		return &workerRefusal{"too_long", "the source ends this worker sooner, and that cannot be moved"}
	case errors.Is(err, rent.ErrTooMany):
		return &workerRefusal{"too_many_workers", fmt.Sprintf("at most %d at once: return one first", b.Budgets[box].Workers)}
	case errors.Is(err, rent.ErrTooLong):
		return &workerRefusal{"too_long", fmt.Sprintf("a rental is at most %g hours", b.Budgets[box].Longest.Hours())}
	}
	return err
}

// giveBack is the owner's.
func (w *workers) giveBack(ctx context.Context, box, name string) error {
	k, err := w.get()
	if err == nil {
		_, err = w.giveBackOne(ctx, k, box, name)
	}
	return err
}

func (w *workers) giveBackOne(ctx context.Context, k workersKept, box, name string) (rent.Rental, error) {
	of := k.Book.Of(box)
	i := slices.IndexFunc(of, func(r rent.Rental) bool { return r.Name == name })
	if i < 0 {
		return rent.Rental{}, &workerRefusal{"no_such_worker", "there is no such worker (any more)"}
	}
	r := of[i]
	if r.Ending {
		return r, nil // compare goes on until it is gone
	}
	r.Ending = true
	if err := w.change(func(k *workersKept) error { return k.Book.Update(r.ID, func(r *rent.Rental) { r.Ending = true }) }); err != nil {
		return r, err
	}
	if s := w.sourceOf(k, r); s != nil && r.Machine != "" {
		if err := s.End(ctx, r.Machine); err != nil {
			log.Printf("workers: returning %s (it is tried again): %v", r.ID, err)
		}
	}
	return r, nil
}

func (w *workers) sourceOf(k workersKept, r rent.Rental) rent.Source {
	if key := k.Keys[r.Source]; key != "" {
		return w.source(r.Source, key)
	}
	return nil
}

type sourcedOffer struct {
	source string
	rent.Offer
}

// offers are those of every source with something left of the budget, the
// cheapest first.
func (w *workers) offers(ctx context.Context, k workersKept, box string, n rent.Need) ([]sourcedOffer, error) {
	var mu sync.Mutex
	var out []sourcedOffer
	var failed []error
	var wait sync.WaitGroup
	for name, key := range k.Keys {
		if n.Source != "" && n.Source != name || k.Book.Left(box, name) <= 0 {
			continue
		}
		wait.Go(func() {
			offers, err := w.source(name, key).Offers(ctx, n)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed = append(failed, fmt.Errorf("%s: %w", name, err))
			}
			for _, o := range offers {
				out = append(out, sourcedOffer{name, o})
			}
		})
	}
	wait.Wait()
	slices.SortFunc(out, func(a, b sourcedOffer) int {
		return cmp.Or(cmp.Compare(n.Cost(a.Offer), n.Cost(b.Offer)), cmp.Compare(a.Rate, b.Rate), cmp.Compare(a.source, b.source), cmp.Compare(a.ID, b.ID))
	})
	if len(out) == 0 {
		return nil, errors.Join(failed...)
	}
	for _, err := range failed {
		log.Printf("workers: %v", err)
	}
	return slices.DeleteFunc(out, func(o sourcedOffer) bool { return w.failing(o.source, o.Offer) }), nil
}

// ready refuses what cannot be rented whatever is offered, before a provider is asked.
func (w *workers) ready(box string, wish *netd.WorkerWish) (workersKept, error) {
	k, err := w.get()
	if err != nil {
		return k, err
	}
	if len(k.Keys) == 0 || w.init == nil {
		return k, &workerRefusal{"no_source", "the owner has not set up a place to rent from in Iwato's settings"}
	}
	if !wish.Need.Sound() {
		return k, &workerRefusal{"nothing_fits", "no machine is like that"}
	}
	if !wish.Need.CountriesSound() {
		return k, &workerRefusal{"invalid_request", "a country is its two capital letters, as in JP"}
	}
	if !wish.Need.TiersSound() {
		return k, &workerRefusal{"invalid_request", "tiers are of: " + strings.Join(rent.Tiers, ", ")}
	}
	if wish.MostTraffic > 0 && wish.TrafficGB == 0 {
		return k, &workerRefusal{"invalid_request", "max_traffic_cost_per_gb goes with traffic_gb: how much will be copied, both ways"}
	}
	if s := wish.Need.Source; s != "" && k.Keys[s] == "" {
		return k, &workerRefusal{"no_such_source", "source is one of: " + strings.Join(slices.Sorted(maps.Keys(k.Keys)), ", ")}
	}
	wish.For = hours(wish.Hours)
	if err := budgeted(k.Book, box, k.Book.Allows(box, wish.Need.Source, wish.For)); err != nil {
		return k, err
	}
	return k, w.often(box)
}

func (w *workers) rent(ctx context.Context, box string, wish netd.WorkerWish) (rent.Rental, error) {
	var chosen *offered
	if wish.Offer != "" {
		o, err := w.offer(box, wish)
		if err != nil {
			return rent.Rental{}, err
		}
		chosen, wish.Need = &o, o.need
	}
	image, err := imageFor(wish.Image, wish.Need)
	if err != nil {
		return rent.Rental{}, err
	}
	wish.SetupGB = image.gb + toolsGB
	k, err := w.ready(box, &wish)
	if err != nil {
		return rent.Rental{}, err
	}
	var offers []sourcedOffer
	if chosen != nil {
		offers = []sourcedOffer{chosen.sourcedOffer}
	} else if offers, err = w.offers(ctx, k, box, wish.Need); err != nil {
		return rent.Rental{}, err
	}
	offers = anywhere(offers)
	w.renting.RLock()
	defer w.renting.RUnlock()
	refusal := error(&workerRefusal{"nothing_fits", "no machine like that is offered at the moment; ask for less, or try later"})
	tries := 0
	for _, o := range offers {
		if tries == rentTries || ctx.Err() != nil {
			break
		}
		r := rent.Rental{ID: k.Prefix + strings.ToLower(rand.Text()), Box: box, Source: o.source, Offer: o.Offer, Image: image.name, Since: time.Now().UTC(), TrafficGB: wish.TrafficGB, SetupGB: wish.SetupGB}
		var config worker.Config
		if r.Owner, config, err = worker.Pair(workerPort); err != nil {
			return r, err
		}
		config.Closed = o.Closed
		key := k.Keys[o.source]
		if err := w.change(func(k *workersKept) (err error) {
			if k.Keys[o.source] != key {
				return errors.New("the place to rent from was changed meanwhile")
			}
			r, err = k.Book.Reserve(r, hours(wish.Hours))
			return budgeted(k.Book, box, err)
		}); err != nil {
			if no := (*workerRefusal)(nil); errors.As(err, &no) && no.code == "over_budget" {
				refusal = err
				continue // the next may reserve less: the order is by what is expected
			}
			return r, err
		}
		tries++
		machine, err := w.source(o.source, key).Rent(ctx, rent.Order{Tag: r.ID, Offer: o.Offer, Image: image.ref,
			Args: worker.Boot(workerPort, w.init, r.Owner.Worker), Env: map[string]string{"IWATO_WORKER": config.Text()}, Port: workerPort, Lease: r.Ends.Add(stopMargin)})
		var no *rent.Refused
		if errors.As(err, &no) || errors.Is(err, rent.ErrPreparing) {
			log.Printf("workers: %s: %v", o.source, err)
			if err := w.change(func(k *workersKept) error { return k.Book.Settle(r.ID, time.Now(), false) }); err != nil {
				return r, err
			}
			if no == nil {
				return r, &workerRefusal{"try_again", "the source prepares this image the first time it is used, which takes some minutes: ask again in 2 minutes"}
			}
			refusal = &workerRefusal{"nothing_fits", "the machines offered could not be rented; try again later, or ask for something else"}
			if chosen != nil {
				refusal = &workerRefusal{"offer_gone", "it could not be rented, most often because another has taken it: choose another, or list the offers again"}
			}
			continue
		}
		if err != nil {
			// It may be there: compare finds it by its tag, or gives the money back.
			log.Printf("workers: %s: the outcome is not clear: %v", o.source, err)
			return r, nil
		}
		r.Machine = machine
		return r, w.change(func(k *workersKept) error {
			return k.Book.Update(r.ID, func(r *rent.Rental) { r.Machine = machine })
		})
	}
	return rent.Rental{}, refusal
}

func list(ctx context.Context, s rent.Source, prefix string) ([]rent.Machine, error) {
	ctx, cancel := context.WithTimeout(ctx, listWait)
	defer cancel()
	return s.List(ctx, prefix)
}

func (w *workers) failing(source string, o rent.Offer) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	at, ok := w.failed[source+"/"+o.Host]
	return ok && time.Since(at) < failedWait
}

// fail remembers the host of a machine that did not become a worker, whatever
// the reason: for an hour, another host does as well.
func (w *workers) fail(r rent.Rental) {
	log.Printf("workers: a machine at %s did not become a worker (its host: %q)", r.Source, r.Offer.Host)
	if r.Offer.Host == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failed[r.Source+"/"+r.Offer.Host] = time.Now()
}

// reset returns the machines and forgets everything, the keys too, once remove
// has deleted the files.
func (w *workers) reset(ctx context.Context, remove func() error) (returning, removing error) {
	w.renting.Lock()
	defer w.renting.Unlock()
	k, err := w.get()
	failed := []error{err}
	for name, key := range k.Keys {
		s := w.source(name, key)
		machines, err := list(ctx, s, k.Prefix) // the book may not know of one yet
		failed = append(failed, err)
		for _, m := range machines {
			failed = append(failed, s.End(ctx, m.ID))
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last = nil
	return errors.Join(failed...), remove()
}

// start gives a rental's machine its iwato-init, unless that is under way. The
// next comparison tries again.
func (w *workers) start(ctx context.Context, id string, to netip.AddrPort, key ed25519.PublicKey) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sent[id] {
		return
	}
	w.sent[id] = true
	go func() {
		if w.send(ctx, to, w.init, key) != nil { // most often the machine is still preparing
			w.mu.Lock()
			defer w.mu.Unlock()
			delete(w.sent, id)
		}
	}()
}

// compare brings the book and the providers' lists together: it learns the
// machines' addresses, ends those that are to end, and settles those gone.
func (w *workers) compare(ctx context.Context, now time.Time) error {
	before, err := w.get()
	if err != nil || len(before.Keys) == 0 {
		return err
	}
	boxes, err := w.runtime.boxes()
	if err != nil {
		return err
	}
	var failed []error
	changed := false
	for name, key := range before.Keys {
		s := w.source(name, key)
		// After the list, not before: what is rented meanwhile is not in it.
		known, err := w.get()
		if err != nil {
			return err
		}
		machines, err := list(ctx, s, before.Prefix)
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", name, err)) // nothing is settled without a list
			continue
		}
		there := map[string]rent.Machine{}
		for _, m := range machines {
			there[m.Tag] = m
			if _, ok := known.Book.Rentals[m.Tag]; !ok {
				latest, err := w.get()
				if err != nil {
					return err
				}
				if _, ok := latest.Book.Rentals[m.Tag]; !ok {
					log.Printf("workers: returning a machine of no sandbox at %s", name)
					failed = append(failed, s.End(ctx, m.ID))
				}
			}
		}
		for id, r := range known.Book.Rentals {
			if r.Source != name {
				continue
			}
			m, is := there[id]
			if !is && r.TrafficGB > 0 && r.Machine != "" {
				if err := w.recount(ctx); err != nil { // settled once its cost is known
					failed = append(failed, err)
					continue
				}
			}
			if !is {
				if r.Machine == "" && now.Sub(r.Since) < unclearWait || r.Machine != "" && now.Sub(r.Since) < time.Minute {
					continue // it may not be listed yet
				}
				if r.Machine != "" && !r.Seen && !r.Ending {
					w.fail(r)
				}
				if !r.Ending {
					w.end(r, now, gone(r, now))
				}
				changed = true
				failed = append(failed, w.change(func(k *workersKept) error { return k.Book.Settle(id, now, r.Machine != "") }))
				continue
			}
			lost := !r.Seen && (m.State == rent.Stopped || now.Sub(r.Since) > workerReady)
			if lost && !r.Ending {
				w.fail(r)
			}
			over := r.Dearer(m)
			end := r.Ending || lost || m.State == rent.Stopped || !now.Before(r.Ends) || !boxes[r.Box] || over
			if end && !r.Ending {
				switch {
				case m.State == rent.Stopped:
					w.end(r, now, gone(r, now))
				case lost:
					w.end(r, now, fmt.Sprintf("it could not be reached in %d minutes", int(workerReady.Minutes())))
				case over:
					w.end(r, now, "the provider asks more for it than it was offered for")
				default:
					w.end(r, now, "its rental was over")
				}
			}
			if r.Machine != m.ID || m.Address.IsValid() && r.Address != m.Address || end != r.Ending {
				changed = true
				failed = append(failed, w.change(func(k *workersKept) error {
					return k.Book.Update(id, func(r *rent.Rental) {
						r.Machine, r.Ending = m.ID, r.Ending || end
						if m.Address.IsValid() {
							r.Address = m.Address
						}
					})
				}))
			}
			if end {
				failed = append(failed, s.End(ctx, m.ID))
			} else if m.Address.IsValid() && !r.Seen {
				w.start(ctx, id, m.Address, r.Owner.Worker)
			}
		}
	}
	if changed {
		failed = append(failed, w.runtime.Sync(ctx, true))
	}
	return errors.Join(failed...)
}
