//go:build uitest

package app

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"iwato/internal/netd"
	"iwato/internal/rent"
)

// fakeShop is a provider and an iwato-netd that rent nothing. A key that ends
// in "bad" is refused. The first budget gets a worker for an hour, as if an
// agent had asked.
type fakeShop struct {
	workers *workers
	rented  bool
	mu      sync.Mutex
	there   map[string]rent.Machine
}

func newFakeWorkers() *workers {
	shop := &fakeShop{there: map[string]rent.Machine{}}
	w := newWorkers("", shop, []byte("init"))
	w.send = func(context.Context, netip.AddrPort, []byte, ed25519.PublicKey) error { return nil }
	shop.workers = w
	w.source = func(_, key string) rent.Source { return fakeSource{shop, key} }
	return w
}

func (*fakeShop) Ask(context.Context, netd.Request) (netd.Answer, error) { return netd.Answer{}, nil }
func (s *fakeShop) Sync(ctx context.Context, _ bool) error {
	k, err := s.workers.get()
	for box := range k.Book.Budgets {
		if !s.rented {
			s.rented = true
			_, err = s.workers.do(ctx, box, netd.WorkerAsk{Kind: netd.AskRent, Rent: netd.WorkerWish{Hours: 1}})
		}
	}
	return err
}
func (*fakeShop) boxes() (map[string]bool, error) { return nil, nil }

type fakeSource struct {
	*fakeShop
	key string
}

func (s fakeSource) Offers(_ context.Context, n rent.Need) ([]rent.Offer, error) {
	return []rent.Offer{{ID: "1", Rate: rent.Dollars(0.34), CPUs: 16, MemoryGiB: 62, DiskGiB: max(n.DiskGiB, 20), GPUs: 1, GPUMemory: 24, GPUModel: "RTX 4090"}}, nil
}
func (s fakeSource) Rent(_ context.Context, o rent.Order) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.there[o.Tag] = rent.Machine{ID: o.Tag, Tag: o.Tag, State: rent.Running, Address: netip.MustParseAddrPort("203.0.113.5:4000")}
	return o.Tag, nil
}
func (s fakeSource) List(context.Context, string) (out []rent.Machine, err error) {
	if strings.HasSuffix(s.key, "bad") {
		return nil, &rent.Refused{Status: http.StatusUnauthorized, Text: "Invalid user key"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.there {
		out = append(out, m)
	}
	return out, nil
}
func (s fakeSource) Keep(context.Context, string, time.Time) error { return nil }
func (s fakeSource) End(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.there, id)
	return nil
}

func (d *Fake) rentals() *workers                 { return d.workers }
func (d *Fake) boxID(name string) (string, error) { return name, nil }
