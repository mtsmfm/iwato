package app

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"iwato/internal/hostcheck"
)

// The approval's host checks (ADR 0022): warnings, never blocks. They run
// on the host with short timeouts and are cached; a lookup that fails says
// "unknown" and nothing waits for it. Only the registrable domain is ever
// looked up: an agent chooses the names it proposes or is denied, and the
// rest of a name would reach that domain's own DNS servers before any
// approval, with whatever secret the agent put there.

// HostCheck is what Iwato found about a host. Filter is the malware-
// filtering resolver's answer for Domain, the registrable domain
// ("blocked", "clean", "unknown", or "skipped" for an address or a name
// without one); Registered is Domain's registration time by RDAP (0:
// unknown, RDAP "found", "unknown" or "skipped").
type HostCheck struct {
	Host       string `json:"host"`
	Domain     string `json:"domain,omitempty"`
	Exfil      string `json:"exfil,omitempty"`
	Filter     string `json:"filter"`
	Registered int64  `json:"registered,omitempty"`
	RDAP       string `json:"rdap"`
}

// exfilServices are services made to receive or expose arbitrary data:
// request catchers, tunnels, out-of-band testing, pastes and file drops.
// A host matches one or a subdomain of one.
var exfilServices = []string{
	"webhook.site",
	"requestbin.com", "requestbin.net", "requestcatcher.com",
	"m.pipedream.net",
	"ngrok.io", "ngrok-free.app", "ngrok.app",
	"oast.fun", "oast.me", "oast.pro", "oast.live", "oast.site", "oast.online", "interact.sh",
	"burpcollaborator.net",
	"pastebin.com", "transfer.sh", "file.io", "0x0.st", "temp.sh",
}

// exfilService is the listed service host belongs to ("" when none). A
// wildcard host (*.ngrok.io) matches by what follows the wildcard.
func exfilService(host string) string {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	h = h[strings.LastIndex(h, "*")+1:]
	h = strings.TrimPrefix(h, ".")
	for _, s := range exfilServices {
		if h == s || strings.HasSuffix(h, "."+s) {
			return s
		}
	}
	return ""
}

// hostLookups are the network lookups: the filtering resolver's verdict
// and the registration time.
type hostLookups interface {
	Filter(ctx context.Context, domain string) string
	Registered(ctx context.Context, domain string) (time.Time, error)
}

// hostChecker checks hosts and caches the results.
type hostChecker struct {
	look  hostLookups
	mu    sync.Mutex
	cache map[string]hostCheckEntry
}

type hostCheckEntry struct {
	check HostCheck
	until time.Time
}

const (
	hostCheckTTL     = 6 * time.Hour
	hostCheckRetry   = 10 * time.Minute
	hostCheckEntries = 2000
)

func newHostChecker(look hostLookups) *hostChecker {
	return &hostChecker{look: look, cache: map[string]hostCheckEntry{}}
}

// Check answers from the cache or looks the host up (both lookups at once).
func (c *hostChecker) Check(ctx context.Context, host string) HostCheck {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	c.mu.Lock()
	if e, ok := c.cache[host]; ok && time.Now().Before(e.until) {
		c.mu.Unlock()
		return e.check
	}
	c.mu.Unlock()
	out := HostCheck{Host: host, Exfil: exfilService(host), Filter: "skipped", RDAP: "skipped"}
	if net.ParseIP(host) == nil {
		name := host[strings.LastIndex(host, "*")+1:]
		name = strings.TrimPrefix(name, ".")
		out.Domain, _ = hostcheck.RegisteredDomain(name)
		var wg sync.WaitGroup
		if out.Domain != "" {
			wg.Go(func() { out.Filter = c.look.Filter(ctx, out.Domain) })
			wg.Go(func() {
				out.RDAP = "unknown"
				if t, err := c.look.Registered(ctx, out.Domain); err == nil {
					out.RDAP, out.Registered = "found", t.Unix()
				}
			})
		}
		wg.Wait()
	}
	ttl := hostCheckTTL
	if out.Filter == "unknown" || out.RDAP == "unknown" {
		ttl = hostCheckRetry
	}
	c.mu.Lock()
	if len(c.cache) >= hostCheckEntries {
		clear(c.cache)
	}
	c.cache[host] = hostCheckEntry{check: out, until: time.Now().Add(ttl)}
	c.mu.Unlock()
	return out
}

// handleHostCheck is GET /api/hostcheck?host=HOST.
func (s *Server) handleHostCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	if !s.require(w, r, false) {
		return
	}
	host := r.URL.Query().Get("host")
	if !hostPattern.MatchString(host) {
		fail(w, 400, "invalid host")
		return
	}
	ctx, cancel := timeout(r.Context(), 6*time.Second)
	defer cancel()
	s.hostChecksOnce.Do(func() {
		if s.hostChecks == nil {
			look := hostcheck.NewLookups()
			go look.Keep(context.Background())
			s.hostChecks = newHostChecker(look)
		}
	})
	jsonResponse(w, 200, s.hostChecks.Check(ctx, host))
}
