package app

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"iwato/internal/netd"
	"iwato/internal/rent"
)

// The agents choose among machines Iwato lists (ADR 0055). They rent only what
// they were shown, so that a source's own conditions hold for it too.

type offered struct {
	sourcedOffer
	need rent.Need // it was listed for
	at   time.Time
}

const (
	mostOffers = 40
	// mostAlike are those of one source, country and GPU that come before the
	// rest: the cheapest ones alone could all be of one kind.
	mostAlike = 2
)

// show lists offers and keeps them for a while.
func (w *workers) show(ctx context.Context, box string, wish netd.WorkerWish) ([]netd.WorkerOffer, error) {
	if wish.Offer != "" {
		return nil, &workerRefusal{"invalid_request", "offer is for renting"}
	}
	k, err := w.ready(box, &wish)
	if err != nil {
		return nil, err
	}
	image, err := imageFor(wish.Image, wish.Need)
	if err != nil {
		return nil, err
	}
	wish.SetupGB = image.gb + toolsGB
	all, err := w.offers(ctx, k, box, wish.Need)
	if err != nil {
		return nil, err
	}
	found := len(all)
	all = slices.DeleteFunc(all, func(o sourcedOffer) bool { return !k.Book.Affords(box, o.source, wish.Need, o.Offer) })
	if found > 0 && len(all) == 0 {
		return nil, budgeted(k.Book, box, rent.ErrOverBudget)
	}
	out, alike, now := []netd.WorkerOffer{}, map[string]int{}, time.Now()
	w.mu.Lock()
	defer w.mu.Unlock()
	kept := w.offered[box]
	if kept == nil {
		kept = map[string]offered{}
		w.offered[box] = kept
	}
	maps.DeleteFunc(kept, func(_ string, o offered) bool { return now.Sub(o.at) > offerWait })
	var first, rest []sourcedOffer
	for _, o := range all {
		if !wish.WantsGPU() {
			o.GPUs, o.GPUModel, o.GPUMemory = 0, "", 0 // nobody looked whether the images can use it
		}
		like := fmt.Sprintf("%s/%s/%s/%s", o.source, o.Country, o.GPUModel, o.Known.Tier)
		if alike[like]++; alike[like] > mostAlike {
			rest = append(rest, o)
		} else {
			first = append(first, o)
		}
	}
	all = slices.Concat(first, rest)
	all = all[:min(len(all), mostOffers)]
	slices.SortStableFunc(all, func(a, b sourcedOffer) int { return cmp.Compare(wish.Cost(a.Offer), wish.Cost(b.Offer)) })
	for _, o := range all {
		name := strings.ToLower(rand.Text()[:10])
		kept[name] = offered{o, wish.Need, now}
		s := shownOffer(o)
		s.Offer, s.Expected = name, wish.Cost(o.Offer).String()
		out = append(out, s)
	}
	return out, nil
}

// anywhere makes one offer of a kind's in several countries, which the source
// then chooses from.
func anywhere(offers []sourcedOffer) (out []sourcedOffer) {
	for _, o := range offers {
		i := slices.IndexFunc(out, func(p sourcedOffer) bool { return o.Kind && p.source == o.source && p.ID == o.ID })
		if i < 0 {
			out = append(out, o)
			continue
		}
		out[i].Country += " or " + o.Country
		out[i].Places = slices.Concat(out[i].Places, o.Places)
	}
	return out
}

func shownOffer(o sourcedOffer) netd.WorkerOffer {
	kind := "machine"
	if o.Kind {
		kind = "type"
	}
	return netd.WorkerOffer{Source: o.source, Kind: kind, Country: o.Country, HourlyCost: o.Rate.String(), Traffic: fmt.Sprintf("$%.3f", float64(o.Traffic)/1e6),
		CPUs: o.CPUs, MemoryGiB: o.MemoryGiB, DiskGiB: o.DiskGiB, GPUs: o.GPUs, GPUModel: o.GPUModel, GPUMemory: o.GPUMemory, Interruptible: o.Interruptible, Known: o.Known}
}

// offer is one that was shown to the sandbox.
func (w *workers) offer(box string, wish netd.WorkerWish) (offered, error) {
	w.mu.Lock()
	o, ok := w.offered[box][wish.Offer]
	w.mu.Unlock()
	switch {
	case !ok || time.Since(o.at) > offerWait:
		return o, &workerRefusal{"no_such_offer", fmt.Sprintf("an offer can be rented for %d minutes: list them again", int(offerWait.Minutes()))}
	case w.failing(o.source, o.Offer):
		return o, &workerRefusal{"offer_gone", "its host has just failed: choose another"}
	case !wish.Need.IsZero():
		return o, &workerRefusal{"invalid_request", "an offer is rented as it was listed: give only offer, image, hours and reason"}
	case hours(wish.Hours) > o.need.For:
		return o, &workerRefusal{"invalid_request", fmt.Sprintf("it was listed for %g hours: list again for more", o.need.For.Hours())}
	}
	return o, nil
}

// gone is why a machine is no longer there, as far as Iwato can tell.
func gone(r rent.Rental, now time.Time) string {
	switch {
	case !now.Before(r.Ends):
		return "its rental was over"
	case r.Machine == "":
		return "the provider did not make it"
	case !r.Seen:
		return "it stopped at the provider before it could be reached; its host is left out for an hour"
	case r.Offer.Interruptible:
		return "the provider took it away, as it may with an interruptible one, or its own program stopped"
	}
	return "it stopped at the provider: its host failed, or its own program stopped"
}

// end remembers a worker that ended without being returned.
func (w *workers) end(r rent.Rental, now time.Time, why string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ended[r.Box] = append(w.ended[r.Box], netd.WorkerEnded{Name: r.Name, At: now.UTC(), Why: why, WorkerOffer: shownOffer(sourcedOffer{r.Source, r.Offer})})
}

// endedOf are the latest first.
func (w *workers) endedOf(box string) []netd.WorkerEnded {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ended[box] = slices.DeleteFunc(slices.Clone(w.ended[box]), func(e netd.WorkerEnded) bool { return time.Since(e.At) > endedWait })
	out := slices.Clone(w.ended[box])
	slices.SortStableFunc(out, func(a, b netd.WorkerEnded) int { return cmp.Compare(b.At.UnixNano(), a.At.UnixNano()) })
	return out
}
