package app

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"iwato/internal/netd"
	"iwato/internal/rent"
)

func TestWorkerOffers(t *testing.T) {
	m := &market{prices: []float64{0.1, 0.2, 0.3}, there: map[string]rent.Machine{}}
	w := newWorkers("", quietNetd{"box": true}, []byte("init"))
	w.source = func(string, string) rent.Source { return m }
	w.send = func(context.Context, netip.AddrPort, []byte, ed25519.PublicKey) error { return nil }
	_ = w.change(func(k *workersKept) error {
		k.Keys["vast"] = "k"
		for _, box := range []string{"box", "other"} {
			k.Book.Budgets[box] = rent.Budget{Sources: map[string]rent.Money{"vast": rent.Dollars(9)}, Workers: 2, Longest: 4 * time.Hour}
		}
		return nil
	})
	code := func(err error) string {
		var r *workerRefusal
		if errors.As(err, &r) {
			return r.code
		}
		return fmt.Sprint(err)
	}
	take := func(box string, q netd.WorkerWish) (rent.Rental, error) {
		w.asked = map[string][]time.Time{}
		return w.do(t.Context(), box, netd.WorkerAsk{Kind: netd.AskRent, Rent: q})
	}
	for want, q := range map[string]netd.WorkerWish{
		"no_such_source":  {Hours: 1, Need: rent.Need{Source: "ec2"}},
		"invalid_request": {Hours: 1, Need: rent.Need{NotCountries: []string{"UK"}}},
		"too_long":        {Hours: 9},
	} {
		if _, err := w.show(t.Context(), "box", q); code(err) != want {
			t.Errorf("%s: %v", want, err)
		}
	}
	if _, err := w.show(t.Context(), "box", netd.WorkerWish{Hours: 1, Need: rent.Need{Tiers: []string{"secure"}}}); code(err) != "invalid_request" {
		t.Error("an unknown tier:", err)
	}
	if _, err := w.show(t.Context(), "box", netd.WorkerWish{Hours: 1, Need: rent.Need{MostTraffic: 0.1}}); code(err) != "invalid_request" {
		t.Error("a price of traffic that nothing counts:", err)
	}
	if m.looked != 0 {
		t.Error("a provider was asked for what is refused anyway")
	}
	list, err := w.show(t.Context(), "box", netd.WorkerWish{Hours: 2, Need: rent.Need{DiskGiB: 50}})
	if err != nil || len(list) != 3 || list[1].HourlyCost != "$0.20" || list[1].Kind != "machine" {
		t.Fatal(list, err)
	}
	second := list[1].Offer
	// Many alike do not push out one of another kind.
	for range 60 {
		m.prices = append(m.prices, 0.05)
	}
	m.last = "FR"
	if all, err := w.show(t.Context(), "box", netd.WorkerWish{Hours: 2}); err != nil || len(all) != mostOffers || all[mostOffers-1].Country != "FR" {
		t.Error(len(all), err)
	}
	m.prices, m.last = m.prices[:3], ""
	for _, c := range []struct {
		box, code string
		q         netd.WorkerWish
	}{
		{"other", "no_such_offer", netd.WorkerWish{Hours: 1, Offer: second}},
		{"box", "no_such_offer", netd.WorkerWish{Hours: 1, Offer: "1"}},
		{"box", "invalid_request", netd.WorkerWish{Hours: 3, Offer: second}},
		{"box", "invalid_request", netd.WorkerWish{Hours: 1, Offer: second, Need: rent.Need{CPUs: 8}}},
	} {
		if _, err := take(c.box, c.q); code(err) != c.code {
			t.Errorf("%+v: %v", c, err)
		}
	}
	// Another took it: no other machine is rented instead.
	m.fail = func(int) (bool, error) { return false, &rent.Refused{Status: 400} }
	if _, err := take("box", netd.WorkerWish{Hours: 1, Offer: second}); code(err) != "offer_gone" || m.rents != 1 {
		t.Error(err, m.rents)
	}
	m.fail = nil
	r, err := take("box", netd.WorkerWish{Hours: 2, Offer: second})
	if err != nil || r.Offer.ID != "1" {
		t.Fatal(r, err)
	}

	// Why it ended is told, but not of one that was returned.
	o := m.there[r.Machine]
	o.State = rent.Stopped
	m.there[r.Machine] = o
	back, err := take("box", netd.WorkerWish{Hours: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.giveBack(t.Context(), "box", back.Name); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := w.compare(t.Context(), time.Now().Add(2*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := take("box", netd.WorkerWish{Hours: 1, Offer: second}); code(err) != "offer_gone" {
		t.Error("the host that failed is rented from again:", err)
	}
	// One kind in two countries is one try.
	m.fail = func(int) (bool, error) { return false, &rent.Refused{Status: 400} }
	m.kinds, m.rents = true, 0
	if _, err := take("box", netd.WorkerWish{Hours: 1}); code(err) != "nothing_fits" || m.rents != 2 || len(m.order.Offer.Places) != 2 {
		t.Error(err, m.rents)
	}
	s := netd.SandboxState{ID: "box"}
	_ = w.tell(&s)
	if e := s.WorkerView.Ended; len(e) != 1 || e[0].Name != r.Name || !strings.Contains(e[0].Why, "before it could be reached") {
		t.Errorf("%+v", e)
	}
}
