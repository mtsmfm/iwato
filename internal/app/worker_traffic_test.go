package app

import (
	"context"
	"testing"
	"time"

	"iwato/internal/netd"
	"iwato/internal/rent"
)

// carryingNetd tells what was carried.
type carryingNetd struct {
	quietNetd
	n    int64
	key  string
	lost bool
}

func (c *carryingNetd) Ask(context.Context, netd.Request) (netd.Answer, error) {
	a := netd.Answer{Carried: map[string]int64{c.key: c.n, "another": 9e9}}
	if c.lost {
		a.CarriedError = "lost"
	}
	return a, nil
}

func TestWorkerTraffic(t *testing.T) {
	m := &market{prices: []float64{0.1, 0.2}, traffic: []float64{0.05, 0}, there: map[string]rent.Machine{}}
	c := &carryingNetd{quietNetd: quietNetd{"box": true}}
	w := newWorkers("", c, []byte("init"))
	w.source = func(string, string) rent.Source { return m }
	_ = w.change(func(k *workersKept) error {
		k.Keys["vast"] = "k"
		k.Book.Budgets["box"] = rent.Budget{Sources: map[string]rent.Money{"vast": rent.Dollars(9)}, Workers: 2, Longest: 4 * time.Hour}
		return nil
	})
	// The one with the cheaper hour is the dearer one with its traffic.
	list, err := w.show(t.Context(), "box", netd.WorkerWish{Hours: 1, Need: rent.Need{TrafficGB: 10}})
	if err != nil || len(list) != 2 || list[0].HourlyCost != "$0.20" || list[1].Traffic != "$0.050" || list[1].Expected != "$0.73" {
		t.Fatal(list, err)
	}
	r, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskRent, Rent: netd.WorkerWish{Hours: 1, Offer: list[1].Offer}})
	if err != nil || r.TrafficGB != 10 {
		t.Fatal(r, err)
	}
	if r, err = w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskExtend, Name: r.Name, Rent: netd.WorkerWish{Need: rent.Need{TrafficGB: 5}}}); err != nil || r.TrafficGB != 15 || !m.kept.IsZero() {
		t.Error(r, err)
	}
	if _, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskReturn, Name: r.Name}); err != nil {
		t.Error(err)
	}
	// It is settled once what it carried is known.
	c.n, c.key, c.lost = 2e9, netd.CarriedKey(r.Owner), true
	if err := w.compare(t.Context(), time.Now().Add(2*time.Minute)); err == nil {
		t.Error("settled without its traffic")
	}
	c.lost = false
	if err := w.compare(t.Context(), time.Now().Add(2*time.Minute)); err != nil {
		t.Error(err)
	}
	k, _ := w.get()
	if s := k.Book.Spent["box/vast"]; len(k.Book.Rentals) != 0 || s < rent.Dollars(0.15) || s > rent.Dollars(0.17) { // (2 * 1.2 + 0.63) GB at 0.05
		t.Error("spent", s, k.Book.Rentals)
	}

	// Free traffic is limited as well: its price could change.
	if r, err = w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskRent, Rent: netd.WorkerWish{Hours: 1, Offer: list[0].Offer}}); err != nil || r.Offer.Traffic != 0 || r.TrafficGB != 10 {
		t.Error(r, err)
	}
	if _, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskReturn, Name: r.Name}); err != nil {
		t.Error(err)
	}
	if err := w.compare(t.Context(), time.Now().Add(2*time.Minute)); err != nil {
		t.Error(err)
	}

	// What does not fit the budget does not hide what does, and one that asks
	// more for its traffic than it was offered for is returned.
	m.prices, m.traffic = []float64{2, 0.5}, []float64{0, 0.13}
	_ = w.change(func(k *workersKept) error {
		k.Book.Budgets["box"] = rent.Budget{Sources: map[string]rent.Money{"vast": k.Book.Spent["box/vast"] + rent.Dollars(2.5)}, Workers: 2, Longest: 4 * time.Hour}
		return nil
	})
	if r, err = w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskRent, Rent: netd.WorkerWish{Hours: 1, Need: rent.Need{TrafficGB: 10}}}); err != nil || r.Offer.ID != "1" {
		t.Fatal(r, err)
	}
	a := m.there[r.Machine]
	a.Traffic = rent.Dollars(0.2)
	m.there[r.Machine] = a
	if err := w.compare(t.Context(), time.Now()); err != nil || len(m.there) != 0 {
		t.Error("a dearer one is kept", err)
	}
}
