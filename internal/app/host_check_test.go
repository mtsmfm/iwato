package app

import (
	"context"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"iwato/internal/hostcheck"
)

func TestExfilService(t *testing.T) {
	for host, want := range map[string]string{
		"webhook.site":             "webhook.site",
		"abc.webhook.site.":        "webhook.site",
		"eo1234.m.pipedream.net":   "m.pipedream.net",
		"pipedream.net":            "",
		"*.ngrok-free.app":         "ngrok-free.app",
		"x.oast.fun":               "oast.fun",
		"notwebhook.site":          "",
		"pastebin.com.example.org": "",
		"api.github.com":           "",
	} {
		if got := exfilService(host); got != want {
			t.Errorf("%s: %q, want %q", host, got, want)
		}
	}
}

// countingLookups counts the lookups per name; the two run at once.
type countingLookups struct {
	mu    sync.Mutex
	calls int
	names map[string]bool
}

func (c *countingLookups) asked(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.names == nil {
		c.names = map[string]bool{}
	}
	c.names[name] = true
}

func (c *countingLookups) Filter(_ context.Context, domain string) string {
	c.asked(domain)
	return "unknown"
}

func (c *countingLookups) Registered(_ context.Context, domain string) (time.Time, error) {
	c.asked(domain)
	return time.Time{}, hostcheck.ErrNoDate
}

// Only the registrable domain is looked up (the rest of a name could carry
// a secret to that domain's DNS servers), addresses skip what does not
// apply, and results are cached.
func TestHostCheckerLookups(t *testing.T) {
	look := &countingLookups{}
	c := newHostChecker(look)
	got := c.Check(context.Background(), "API.Example.co.uk")
	if got.Domain != "example.co.uk" || got.Filter != "unknown" || got.RDAP != "unknown" || look.calls != 2 {
		t.Fatal(got, look.calls)
	}
	c.Check(context.Background(), "api.example.co.uk")
	if look.calls != 2 {
		t.Fatal("not cached")
	}
	if got := c.Check(context.Background(), "*.x.ngrok.io"); got.Domain != "ngrok.io" || got.Filter != "unknown" || got.RDAP != "unknown" || got.Exfil != "ngrok.io" {
		t.Fatal(got)
	}
	for _, host := range []string{"100.64.0.1", "localhost", "com"} {
		if got := c.Check(context.Background(), host); got.Filter != "skipped" || got.RDAP != "skipped" {
			t.Fatal(got)
		}
	}
	c.Check(context.Background(), "secret.attacker.com")
	c.Check(context.Background(), "secret.attacker.github.io")
	if got := slices.Sorted(maps.Keys(look.names)); !slices.Equal(got, []string{"attacker.com", "example.co.uk", "github.io", "ngrok.io"}) {
		t.Fatal(got)
	}
}
