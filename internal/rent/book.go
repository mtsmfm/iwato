// Package rent rents the machines of workers within the owner's budgets
// (ADR 0053): what was reserved and spent (Book), and the providers (Source).
package rent

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net/netip"
	"slices"
	"time"

	"iwato/internal/worker"
)

// Money is in millionths of a US dollar.
type Money int64

func Dollars(d float64) Money { return Money(math.Ceil(d * 1e6)) }

func (m Money) String() string { return fmt.Sprintf("$%.2f", float64(m)/1e6) }

// For is the cost of a time at m an hour.
func (m Money) For(d time.Duration) Money {
	return Money(math.Ceil(float64(m) * d.Hours()))
}

// Grace is how long a machine may go on after its rental's end until it has
// ended itself. It is reserved too, so that what a rental really costs is
// covered, however short it is.
const Grace = 30 * time.Minute

// Budget is what the owner allows a sandbox.
type Budget struct {
	Sources map[string]Money `json:"sources"` // of all its rentals at each (ADR 0060)
	Workers int              `json:"workers"` // at once
	Longest time.Duration    `json:"longest"` // of one rental
}

// Rental is a worker of a sandbox, from before the provider is asked until the
// provider confirms that the machine is gone.
type Rental struct {
	ID     string `json:"id"` // tags the machine at the provider
	Box    string `json:"box"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Offer  Offer  `json:"offer"`
	Image  string `json:"image"` // its name for the agents
	// Machine is the provider's id, "" while it is not known whether the
	// machine was made.
	Machine string         `json:"machine,omitempty"`
	Address netip.AddrPort `json:"address,omitzero"`
	Owner   worker.Owner   `json:"owner"`
	Seen    bool           `json:"seen,omitempty"` // it was reached once

	Since    time.Time `json:"since"`
	Ends     time.Time `json:"ends"`
	Reserved Money     `json:"reserved"`
	// TrafficGB may be carried, 0 when that is not counted; SetupGB is as in
	// Need. Carried are the bytes iwato-netd counted.
	TrafficGB float64 `json:"traffic_gb,omitempty"`
	SetupGB   float64 `json:"setup_gb,omitempty"`
	Carried   int64   `json:"carried,omitempty"`
	// Ending: it is to be returned, whatever its end.
	Ending bool `json:"ending,omitempty"`
}

// Book is the budgets and the rentals. Its keeper saves it after each change
// and before asking a provider for anything that costs money.
type Book struct {
	Budgets map[string]Budget `json:"budgets"`
	Spent   map[string]Money  `json:"spent"` // by the rentals that ended, by SpentKey
	Rentals map[string]Rental `json:"rentals"`
}

func (b Book) Copy() Book {
	c := Book{Budgets: map[string]Budget{}, Spent: map[string]Money{}, Rentals: map[string]Rental{}}
	maps.Copy(c.Budgets, b.Budgets)
	maps.Copy(c.Spent, b.Spent)
	maps.Copy(c.Rentals, b.Rentals)
	return c
}

// Of are a sandbox's rentals by name.
func (b Book) Of(box string) []Rental {
	var out []Rental
	for _, r := range b.Rentals {
		if r.Box == box {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(x, y Rental) int { return x.Since.Compare(y.Since) })
	return out
}

func SpentKey(box, source string) string { return box + "/" + source }

// Left is what a sandbox may still reserve at a source.
func (b Book) Left(box, source string) Money {
	left := b.Budgets[box].Sources[source] - b.Spent[SpentKey(box, source)]
	for _, r := range b.Of(box) {
		if r.Source == source {
			left -= r.Reserved
		}
	}
	return left
}

// Affords tells whether an offer could be reserved for the need.
func (b Book) Affords(box, source string, n Need, o Offer) bool {
	r := Rental{Offer: o, TrafficGB: n.TrafficGB, SetupGB: n.SetupGB}
	return r.cost(n.For+Grace, n.TrafficGB) <= b.Left(box, source)
}

var (
	ErrOverBudget = errors.New("over the budget")
	ErrTooMany    = errors.New("as many workers as allowed are rented")
	ErrTooLong    = errors.New("longer than allowed")
	// ErrNotCounted: nothing limits the rental's traffic.
	ErrNotCounted = errors.New("its traffic is not counted")
	errUnknown    = errors.New("no such rental")
)

// Allows refuses what no offer of the source ("": of any) could be reserved for.
func (b Book) Allows(box, source string, long time.Duration) error {
	budget := b.Budgets[box]
	left := b.Left(box, source)
	if source == "" {
		for s := range budget.Sources {
			left = max(left, b.Left(box, s))
		}
	}
	switch {
	case long <= 0 || long > budget.Longest:
		return ErrTooLong
	case len(b.Of(box)) >= budget.Workers:
		return ErrTooMany
	case left <= 0:
		return ErrOverBudget
	}
	return nil
}

// cost of a rental for a time, when as much is carried.
func (r Rental) cost(long time.Duration, carriedGB float64) Money {
	c := r.Offer.Rate.For(long)
	if r.TrafficGB > 0 {
		// What was carried is known in bytes: a little of it still counts.
		c += r.Offer.traffic(max(carriedGB, 1e-9), r.SetupGB)
	}
	return c
}

// Reserve adds r for a time, named, or changes nothing.
func (b Book) Reserve(r Rental, long time.Duration) (Rental, error) {
	if err := b.Allows(r.Box, r.Source, long); err != nil {
		return r, err
	}
	of := b.Of(r.Box)
	if _, there := b.Rentals[r.ID]; there || r.ID == "" {
		return r, errors.New("a rental needs an id of its own")
	}
	r.Ends, r.Reserved = r.Since.Add(long), r.cost(long+Grace, r.TrafficGB)
	if r.Offer.Rate <= 0 || r.Reserved <= 0 { // no price, or one past what Money holds
		return r, errors.New("the offer has no price")
	}
	if r.Reserved > b.Left(r.Box, r.Source) {
		return r, ErrOverBudget
	}
	for n := 1; ; n++ {
		r.Name = fmt.Sprintf("worker-%d", n)
		if !slices.ContainsFunc(of, func(o Rental) bool { return o.Name == r.Name }) {
			break
		}
	}
	b.Rentals[r.ID] = r
	return r, nil
}

// Extend moves a rental's end, or lets more be carried.
func (b Book) Extend(id string, ends time.Time, trafficGB float64) error {
	r, ok := b.Rentals[id]
	if !ok || r.Ending {
		return errUnknown
	}
	long := ends.Sub(r.Since)
	if long > b.Budgets[r.Box].Longest {
		return ErrTooLong
	}
	if trafficGB > 0 && r.TrafficGB == 0 {
		return ErrNotCounted
	}
	if trafficGB > 0 {
		r.TrafficGB += trafficGB
	}
	more := r.cost(long+Grace, r.TrafficGB) - r.Reserved
	if more < 0 || more == 0 && trafficGB == 0 { // traffic can be free
		return errors.New("not more than it has")
	}
	if more > b.Left(r.Box, r.Source) {
		return ErrOverBudget
	}
	r.Ends, r.Reserved = ends, r.Reserved+more
	b.Rentals[id] = r
	return nil
}

// Dearer tells whether its machine, m, costs more than it was rented for, but
// for rounding.
func (r Rental) Dearer(m Machine) bool {
	traffic := r.Offer.Traffic
	if r.TrafficGB == 0 {
		traffic = max(traffic, Dollars(vastTraffic)) // no more than that was promised
	}
	return m.Rate > r.Offer.Rate+r.Offer.Rate/100 || m.Traffic > traffic+traffic/100
}

// Update changes what f changes, but not whose it is or what it costs.
func (b Book) Update(id string, f func(*Rental)) error {
	r, ok := b.Rentals[id]
	if !ok {
		return errUnknown
	}
	next := r
	f(&next)
	next.ID, next.Box, next.Name, next.Since, next.Ends, next.Reserved, next.TrafficGB = r.ID, r.Box, r.Name, r.Since, r.Ends, r.Reserved, r.TrafficGB
	b.Rentals[id] = next
	return nil
}

// Settle takes away a rental whose machine is confirmed gone, or was never
// made: only what it cost is spent, at most what was reserved, as gone may be
// long after its end.
func (b Book) Settle(id string, gone time.Time, made bool) error {
	r, ok := b.Rentals[id]
	if !ok {
		return errUnknown
	}
	if made {
		// The time apart: what is over its part must not take the traffic's.
		long := min(max(gone.Sub(r.Since), time.Minute), r.Ends.Sub(r.Since)+Grace)
		b.Spent[SpentKey(r.Box, r.Source)] += min(r.cost(long, float64(r.Carried)/1e9), r.Reserved)
	}
	delete(b.Rentals, id)
	return nil
}
