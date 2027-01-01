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
	n int64
}

func (c *carryingNetd) Ask(context.Context, netd.Request) (netd.Answer, error) {
	return netd.Answer{Carried: map[string]map[string]int64{"box": {"worker-1": c.n}}}, nil
}

func TestWorkerTraffic(t *testing.T) {
	m := &market{prices: []float64{0.1, 0.2}, traffic: []float64{0.05, 0}, there: map[string]rent.Machine{}}
	c := &carryingNetd{quietNetd: quietNetd{"box": true}}
	w := newWorkers("", c, []byte("init"))
	w.source = func(string, string) rent.Source { return m }
	_ = w.change(func(k *workersKept) error {
		k.Keys["vast"] = "k"
		k.Book.Budgets["box"] = rent.Budget{Total: rent.Dollars(9), Workers: 2, Longest: 4 * time.Hour}
		return nil
	})
	// The one with the cheaper hour is the dearer one with its traffic.
	list, err := w.show(t.Context(), "box", netd.WorkerWish{Hours: 1, Need: rent.Need{TrafficGB: 10}})
	if err != nil || len(list) != 2 || list[0].HourlyCost != "$0.20" || list[1].Traffic != "$0.050" || list[1].Expected != "$0.72" {
		t.Fatal(list, err)
	}
	r, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskRent, Rent: netd.WorkerWish{Hours: 1, Offer: list[1].Offer}})
	if err != nil || r.TrafficGB != 10 {
		t.Fatal(r, err)
	}
	if r, err = w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskExtend, Name: r.Name, Rent: netd.WorkerWish{Need: rent.Need{TrafficGB: 5}}}); err != nil || r.TrafficGB != 15 || !m.kept.IsZero() {
		t.Error(r, err)
	}
	c.n = 2e9
	if _, err := w.do(t.Context(), "box", netd.WorkerAsk{Kind: netd.AskReturn, Name: r.Name}); err != nil {
		t.Error(err)
	}
	if k, _ := w.get(); k.Book.Of("box")[0].Carried != 2e9 {
		t.Error("what was carried last is not counted")
	}
}
