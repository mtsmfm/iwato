package app

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"iwato/internal/netd"
	"iwato/internal/protect"
	"iwato/internal/rent"
)

// market is a provider with one offer at each price.
type market struct {
	prices []float64
	// traffic are the prices of a GB, where there are any.
	traffic []float64
	there   map[string]rent.Machine // by id
	kept    time.Time
	rents   int
	order   rent.Order // the last
	looked  int
	fail    func(n int) (made bool, err error) // of the nth Rent
	down    error                              // of List
	keep    func()                             // before Keep's end
	kinds   bool                               // offer each in two countries
	last    string                             // the country of the dearest
}

func (m *market) Offers(context.Context, rent.Need) (out []rent.Offer, err error) {
	m.looked++
	for i, p := range m.prices {
		out = append(out, rent.Offer{ID: fmt.Sprint(i), Host: fmt.Sprint("h", i), Rate: rent.Dollars(p)})
		if i < len(m.traffic) {
			out[i].Traffic = rent.Dollars(m.traffic[i])
		}
	}
	if m.kinds {
		for i := range out {
			out[i].Kind, out[i].Country, out[i].Places = true, "CA", []string{"CA-1"}
		}
		more := slices.Clone(out)
		for i := range more {
			more[i].Country, more[i].Places = "RO", []string{"RO-1"}
		}
		out = append(out, more...)
	}
	if m.last != "" {
		out = append(out, rent.Offer{ID: "last", Country: m.last, Rate: rent.Dollars(1)})
	}
	return out, nil
}

func (m *market) Rent(_ context.Context, o rent.Order) (string, error) {
	m.rents++
	m.order = o
	made, err := true, error(nil)
	if m.fail != nil {
		made, err = m.fail(m.rents)
	}
	id := fmt.Sprintf("m%d", m.rents)
	if made {
		m.there[id] = rent.Machine{ID: id, Tag: o.Tag, State: rent.Running, Rate: o.Offer.Rate, Address: netip.MustParseAddrPort("203.0.113.5:4000")}
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

func (m *market) List(_ context.Context, prefix string) (out []rent.Machine, err error) {
	for _, o := range m.there {
		if strings.HasPrefix(o.Tag, prefix) {
			out = append(out, o)
		}
	}
	return out, m.down
}
func (m *market) Keep(_ context.Context, _ string, t time.Time) error {
	if m.keep != nil {
		m.keep()
	}
	m.kept = t
	return nil
}
func (m *market) End(_ context.Context, id string) error { delete(m.there, id); return nil }

type quietNetd map[string]bool

func (quietNetd) Ask(context.Context, netd.Request) (netd.Answer, error) { return netd.Answer{}, nil }
func (quietNetd) Sync(context.Context, bool) error                       { return nil }
func (b quietNetd) boxes() (map[string]bool, error)                      { return b, nil }

func TestWorkersRent(t *testing.T) {
	boxes := quietNetd{"box": true}
	m := &market{prices: []float64{2, 1}, there: map[string]rent.Machine{}}
	w := newWorkers("", boxes, []byte("init"))
	w.send = func(context.Context, netip.AddrPort, []byte, ed25519.PublicKey) error { return nil }
	w.source = func(string, string) rent.Source { return m }
	_ = w.change(func(k *workersKept) error {
		k.Keys["runpod"] = "k"
		k.Book.Budgets["box"] = rent.Budget{Sources: map[string]rent.Money{"runpod": rent.Dollars(13)}, Workers: 3, Longest: 5 * time.Hour}
		return nil
	})
	rentFor := func(h float64) (rent.Rental, error) {
		return w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskRent, Rent: netd.WorkerWish{Hours: h}})
	}
	code := func(err error) string {
		var r *workerRefusal
		if errors.As(err, &r) {
			return r.code
		}
		return fmt.Sprint(err)
	}
	left := func(want float64) {
		t.Helper()
		k, _ := w.get()
		if got := k.Book.Left("box", "runpod"); got != rent.Dollars(want) {
			t.Errorf("%s is left, not %s", got, rent.Dollars(want))
		}
	}
	compare := func(after time.Duration) {
		t.Helper()
		if err := w.compare(t.Context(), time.Now().Add(after)); err != nil && !errors.Is(err, m.down) {
			t.Error(err)
		}
	}
	told := func() netd.SandboxState {
		s := netd.SandboxState{ID: "box"}
		_ = w.tell(&s)
		return s
	}

	if _, err := rentFor(6); code(err) != "too_long" {
		t.Error(err)
	}
	// The cheapest was taken by another: the next one.
	m.fail = func(n int) (bool, error) {
		if n == 1 {
			return false, &rent.Refused{Status: 400}
		}
		return true, nil
	}
	r, err := rentFor(2)
	if err != nil || r.Offer.Rate != rent.Dollars(2) || r.Name != "worker-1" {
		t.Fatal(r, err)
	}
	left(8)
	compare(0)
	if s := told(); len(s.Workers) != 1 || s.Workers[0].Address.Port() != 4000 || s.WorkerView.Left != "$8.00 at runpod" {
		t.Errorf("%+v", s)
	}

	// An unclear outcome keeps the money until the machine is found or not.
	m.fail = func(n int) (bool, error) { return n == 3, errors.New("cut") }
	if _, err := rentFor(1); err != nil {
		t.Error(err)
	}
	if _, err := rentFor(1); err != nil {
		t.Error(err)
	}
	left(5)
	if _, err := rentFor(1); code(err) != "too_many_workers" {
		t.Error(err)
	}
	compare(0)
	if s := told(); len(s.Workers) != 2 {
		t.Errorf("the machine of an unclear answer: %+v", s.Workers)
	}
	left(5)
	m.down = errors.New("down")
	compare(11 * time.Minute)
	left(5)
	m.down = nil
	compare(11 * time.Minute)
	left(6.5)

	// Extended, returned: what was not used is given back.
	if r, err = w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskExtend, Name: "worker-1", Rent: netd.WorkerWish{Hours: 2}}); err != nil || m.kept != r.Ends.Add(stopMargin) {
		t.Error(r, err)
	}
	kept := m.kept
	if _, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskExtend, Name: "worker-1", Rent: netd.WorkerWish{Hours: 1e5}}); code(err) != "too_long" || m.kept != kept {
		t.Error("a refused extension moved the machine's end", err)
	}
	left(2.5)
	if _, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskReturn, Name: "worker-1"}); err != nil || len(m.there) != 1 {
		t.Error(err, m.there)
	}
	left(2.5) // until the provider's list confirms it
	compare(time.Hour)
	k, _ := w.get()
	if spent := k.Book.Spent["box/runpod"]; spent < rent.Dollars(2) || spent > rent.Dollars(2.01) {
		t.Errorf("an hour at $2 cost %s", spent)
	}

	// What nobody knows is returned, and what a deleted sandbox had.
	m.there["lost"] = rent.Machine{ID: "lost", Tag: k.Prefix + "lost"}
	m.there["mine"] = rent.Machine{ID: "mine", Tag: "the owner's"}
	delete(boxes, "box")
	compare(0)
	if len(m.there) != 1 || m.there["mine"].ID == "" {
		t.Errorf("left at the provider: %v", m.there)
	}
	m.there["unclear"] = rent.Machine{ID: "unclear", Tag: k.Prefix + "unclear"}
	returning, removing := w.reset(t.Context(), func() error { return nil })
	if k, _ := w.get(); returning != nil || removing != nil || len(m.there) != 1 || len(k.Keys) != 0 {
		t.Errorf("after a reset: %v, %v, %v at the provider, %d keys", returning, removing, m.there, len(k.Keys))
	}
}

// TestWorkersFlood: an agent cannot use up the provider's limits, which the
// returns need, nor may a key be changed for one that has not the machines.
func TestWorkersFlood(t *testing.T) {
	m := &market{prices: []float64{1}, there: map[string]rent.Machine{}}
	w := newWorkers("", quietNetd{"box": true}, []byte("init"))
	w.source = func(_, key string) rent.Source {
		if key == "other" {
			return &market{}
		}
		return m
	}
	_ = w.change(func(k *workersKept) error {
		k.Keys["vast"] = "k"
		k.Book.Budgets["box"] = rent.Budget{Sources: map[string]rent.Money{"vast": rent.Dollars(2)}, Workers: 1, Longest: time.Hour}
		return nil
	})
	ask := func(q netd.WorkerWish) error {
		_, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskRent, Rent: q})
		return err
	}
	for range 20 {
		if ask(netd.WorkerWish{Hours: 2}) == nil || ask(netd.WorkerWish{Hours: 1, Need: rent.Need{DiskGiB: 1 << 60}}) == nil {
			t.Fatal("rented")
		}
	}
	if m.looked != 0 {
		t.Errorf("%d searches for what is refused anyway", m.looked)
	}
	m.fail = func(int) (bool, error) { return false, &rent.Refused{Status: 400} }
	for range 20 {
		_ = ask(netd.WorkerWish{Hours: 1})
	}
	if m.looked != mostAsked {
		t.Errorf("%d searches in a minute", m.looked)
	}
	m.fail, w.asked = nil, map[string][]time.Time{}
	if err := ask(netd.WorkerWish{Hours: 1}); err != nil {
		t.Fatal(err)
	}
	if w.setKey(t.Context(), "vast", "other") == nil {
		t.Error("the key was replaced by one that does not have the machine")
	}
	there := m.there
	m.there = map[string]rent.Machine{} // just rented, so not listed yet
	if w.setKey(t.Context(), "vast", "other") == nil {
		t.Error("the key was replaced while a machine may still show up")
	}
	m.there = there
	if err := w.setKey(t.Context(), "vast", "k2"); err != nil {
		t.Error(err)
	}
	m.down = &rent.Refused{Status: 401} // revoked at the provider
	if err := w.setKey(t.Context(), "vast", "other"); err != nil {
		t.Error("a key that no longer works cannot be replaced:", err)
	}
	for range mostBusy {
		w.begin("box")
	}
	if w.begin("box") || !w.begin("another") {
		t.Error("the requests being answered are not counted by sandbox")
	}
}

func TestWorkersFailedHost(t *testing.T) {
	m := &market{prices: []float64{0.1, 0.2}, there: map[string]rent.Machine{}}
	w := newWorkers("", quietNetd{"box": true}, []byte("init"))
	w.source = func(string, string) rent.Source { return m }
	w.send = func(context.Context, netip.AddrPort, []byte, ed25519.PublicKey) error { return nil }
	_ = w.change(func(k *workersKept) error {
		k.Keys["vast"] = "k"
		k.Book.Budgets["box"] = rent.Budget{Sources: map[string]rent.Money{"vast": rent.Dollars(9)}, Workers: 1, Longest: 4 * time.Hour}
		return nil
	})
	do := func(kind, name string, hours float64) rent.Rental {
		t.Helper()
		r, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: kind, Name: name, Rent: netd.WorkerWish{Hours: hours}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	compare := func(after time.Duration) {
		t.Helper()
		if err := errors.Join(w.compare(t.Context(), time.Now().Add(after)), w.compare(t.Context(), time.Now().Add(after))); err != nil {
			t.Fatal(err)
		}
	}
	// One returned before it was ready is no failure; one that stopped is.
	if r := do(netd.AskRent, "", 1); r.Offer.Host != "h0" {
		t.Fatal(r.Offer)
	}
	do(netd.AskReturn, "worker-1", 0)
	compare(2 * time.Minute)
	r := do(netd.AskRent, "", 1)
	if r.Offer.Host != "h0" {
		t.Error("a host was left out for a machine that was returned")
	}
	o := m.there[r.Machine]
	o.State = rent.Stopped
	m.there[r.Machine] = o
	compare(2 * time.Minute)
	if r = do(netd.AskRent, "", 1); r.Offer.Host != "h1" {
		t.Error("the host that failed was rented from again")
	}
	// Two extensions at once: the machine's end is not before the book's.
	asked, both := make(chan bool, 2), make(chan bool)
	m.keep = func() { asked <- true; time.Sleep(50 * time.Millisecond) }
	go func() {
		defer close(both)
		_, _ = w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskExtend, Name: r.Name, Rent: netd.WorkerWish{Hours: 2}})
	}()
	<-asked
	_, _ = w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskExtend, Name: r.Name, Rent: netd.WorkerWish{Hours: 0.5}})
	<-both
	k, _ := w.get()
	if got := k.Book.Rentals[r.ID].Ends; got.Sub(r.Ends) != 150*time.Minute || m.kept.Before(got) {
		t.Errorf("booked until %v, the machine until %v", got.Sub(r.Ends), m.kept.Sub(r.Ends))
	}
}

// A source's money is its own: the cheaper one's is used up, and the other goes on.
func TestWorkersBudgetBySource(t *testing.T) {
	shops := map[string]*market{"runpod": {prices: []float64{1}, there: map[string]rent.Machine{}}, "vast": {prices: []float64{2}, there: map[string]rent.Machine{}}}
	w := newWorkers("", quietNetd{"box": true}, []byte("init"))
	w.source = func(name, _ string) rent.Source { return shops[name] }
	set := func(runpod, vast float64) {
		_ = w.change(func(k *workersKept) error {
			k.Keys = map[string]string{"runpod": "k", "vast": "k"}
			k.Book.Budgets["box"] = rent.Budget{Sources: map[string]rent.Money{"runpod": rent.Dollars(runpod), "vast": rent.Dollars(vast)}, Workers: 9, Longest: 4 * time.Hour}
			return nil
		})
	}
	take := func(source string) string {
		r, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskRent, Rent: netd.WorkerWish{Hours: 1, Need: rent.Need{Source: source}}})
		if no := (*workerRefusal)(nil); errors.As(err, &no) {
			return no.code
		}
		return r.Source
	}
	set(2, 3)
	if list, err := w.show(t.Context(), "box", netd.WorkerWish{Hours: 1.5}); err != nil || len(list) != 1 || list[0].Source != "runpod" {
		t.Error("offers past what is left at their source:", list, err)
	}
	for i, want := range [][2]string{{"", "runpod"}, {"runpod", "over_budget"}, {"", "vast"}, {"", "over_budget"}} {
		if got := take(want[0]); got != want[1] {
			t.Errorf("%d: %s, not %s", i, got, want[1])
		}
	}
	looked := shops["runpod"].looked
	w.asked = map[string][]time.Time{}
	if set(0, 9); take("") != "vast" || shops["runpod"].looked != looked {
		t.Error("a source without a budget was asked")
	}
	w = newWorkers("", quietNetd{"box": true}, nil)
	set(2, 3)
	if err := w.setKey(t.Context(), "runpod", ""); err != nil {
		t.Fatal(err)
	}
	if k, _ := w.get(); leftAt(k.Book, "box") != "$3.00 at vast" {
		t.Error("the budget for a source without a key stays:", leftAt(k.Book, "box"))
	}
}

func TestWorkersOldBudget(t *testing.T) {
	dir := t.TempDir()
	w := newWorkers(dir, quietNetd{}, nil)
	_ = w.change(func(*workersKept) error { return nil })
	old := `{"prefix":"p-","keys":{"vast":"k"},"book":{"budgets":{"box":{"total":9000000,"workers":1,"longest":3600000000000}},"spent":{"box":4000000},"rentals":{"p-1":{"id":"p-1","box":"box","source":"vast","reserved":1}}}}`
	if err := protect.Save(w.path, []byte(old)); err != nil {
		t.Fatal(err)
	}
	k, err := newWorkers(dir, quietNetd{}, nil).get()
	if err != nil || len(k.Book.Budgets) != 0 || len(k.Book.Rentals) != 1 || k.Keys["vast"] != "k" {
		t.Error("not only the budget is dropped:", k.Book, err)
	}
}

func TestWorkersPreparingImage(t *testing.T) {
	m := &market{prices: []float64{1, 1}, there: map[string]rent.Machine{}, fail: func(int) (bool, error) { return false, rent.ErrPreparing }}
	w := newWorkers("", quietNetd{"box": true}, []byte("init"))
	w.source = func(string, string) rent.Source { return m }
	_ = w.change(func(k *workersKept) error {
		k.Keys["modal"] = "k"
		k.Book.Budgets["box"] = rent.Budget{Sources: map[string]rent.Money{"modal": rent.Dollars(9)}, Workers: 1, Longest: time.Hour}
		return nil
	})
	_, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskRent, Rent: netd.WorkerWish{Hours: 1}})
	var no *workerRefusal
	if k, _ := w.get(); !errors.As(err, &no) || no.code != "try_again" || m.rents != 1 || len(k.Book.Rentals) != 0 || k.Book.Left("box", "modal") != rent.Dollars(9) {
		t.Error(err, m.rents, k.Book)
	}
}
