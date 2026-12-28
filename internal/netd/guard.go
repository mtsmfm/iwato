//go:build linux

package netd

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"time"

	"iwato/internal/hostcheck"
)

const (
	guardMinAge  = 30 * 24 * time.Hour
	guardKeep    = 6 * time.Hour
	guardRetry   = time.Minute // after a lookup that failed
	guardEntries = 2000

	guardLookup = 4 * time.Second // for one name
	guardWait   = 6 * time.Second // for a host, which passes then

	// guardLookups is how many lookups one sandbox has going on, so that it
	// delays no other.
	guardLookups = 16
)

// guard checks the hosts that only the open network allows (ADR 0051): those
// known for malware or phishing, and domains registered lately, are refused.
// What cannot be looked up passes.
type guard struct {
	look interface {
		Filter(ctx context.Context, domain string) string
		Registered(ctx context.Context, domain string) (time.Time, error)
	}
	mu    sync.Mutex
	known map[string]*verdict
}

type verdict struct {
	done   chan struct{} // closed once the rest is set
	reason string        // to refuse it, or ""
	until  time.Time
}

func newGuard() *guard {
	return &guard{look: hostcheck.NewLookups(), known: map[string]*verdict{}}
}

// check is why host is refused, or "". slots are its sandbox's.
func (g *guard) check(ctx context.Context, slots chan struct{}, host string) (string, error) {
	domain, public := hostcheck.RegisteredDomain(host)
	if domain == "" || !public {
		return "the open network has only hosts of public domains; propose a rule for " + host, nil
	}
	limited, cancel := context.WithTimeout(ctx, guardWait)
	defer cancel()
	reason, err := g.ask(limited, slots, domain, true)
	if err == nil && reason == "" && host != domain {
		// Someone else's on a shared domain, as *.github.io.
		reason, err = g.ask(limited, slots, host, false)
	}
	if err != nil && ctx.Err() == nil {
		return "", nil
	}
	return reason, err
}

func (g *guard) ask(ctx context.Context, slots chan struct{}, name string, registered bool) (string, error) {
	v := g.find(name)
	if v == nil {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		var mine bool
		if v, mine = g.claim(name); mine {
			// Others may wait for it too: it does not end with this connection.
			go func() {
				defer func() { <-slots }()
				g.lookUp(v, name, registered)
			}()
		} else {
			<-slots
		}
	}
	select {
	case <-v.done:
		return v.reason, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (g *guard) find(name string) *verdict {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.current(name)
}

// current is what is known or being looked up, under mu.
func (g *guard) current(name string) *verdict {
	v := g.known[name]
	if v == nil {
		return nil
	}
	select {
	case <-v.done:
		if !time.Now().Before(v.until) {
			return nil
		}
	default:
	}
	return v
}

// claim is current, or a new verdict that is the caller's to look up.
func (g *guard) claim(name string) (v *verdict, mine bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if v := g.current(name); v != nil {
		return v, false
	}
	if len(g.known) >= guardEntries {
		g.drop(func(v *verdict) bool { return !time.Now().Before(v.until) })
	}
	if len(g.known) >= guardEntries {
		g.drop(func(v *verdict) bool { return v.reason == "" })
	}
	if len(g.known) >= guardEntries {
		clear(g.known)
	}
	v = &verdict{done: make(chan struct{})}
	g.known[name] = v
	return v, true
}

// drop forgets those looked up that which picks, under mu.
func (g *guard) drop(which func(*verdict) bool) {
	maps.DeleteFunc(g.known, func(_ string, v *verdict) bool {
		select {
		case <-v.done:
			return which(v)
		default:
			return false
		}
	})
}

func (g *guard) lookUp(v *verdict, name string, registered bool) {
	defer close(v.done)
	ctx, cancel := context.WithTimeout(context.Background(), guardLookup)
	defer cancel()
	type date struct {
		since time.Time
		err   error
	}
	dates := make(chan date, 1)
	if registered {
		go func() {
			since, err := g.look.Registered(ctx, name)
			dates <- date{since, err}
		}()
	} else {
		dates <- date{err: hostcheck.ErrNoDate}
	}
	filter := g.look.Filter(ctx, name)
	if filter == hostcheck.Blocked { // however slow the registry is
		v.reason, v.until = name+" is on Cloudflare's list of malware and phishing (1.1.1.2)", time.Now().Add(guardKeep)
		return
	}
	d := <-dates
	keep := guardKeep
	switch {
	case d.err == nil && time.Since(d.since) < guardMinAge:
		v.reason = fmt.Sprintf("%s was registered less than 30 days ago (%s)", name, d.since.Format(time.DateOnly))
	case filter == hostcheck.Unknown || d.err != nil && d.err != hostcheck.ErrNoDate:
		keep = guardRetry
	}
	v.until = time.Now().Add(keep)
}
