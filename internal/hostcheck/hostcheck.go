// Package hostcheck asks the internet's services what they know of a domain:
// for the owner's approval, and for netd before it lets an open network's
// sandbox connect.
package hostcheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

const (
	Blocked = "blocked"
	Clean   = "clean"
	Unknown = "unknown"

	lookupWait = 4 * time.Second
)

// ErrNoDate is a registry's that has no RDAP or leaves the date out.
var ErrNoDate = errors.New("no registration date")

// RegisteredDomain is the domain a registry has on record for name: the
// label before its ICANN suffix ("" when there is none). Private suffixes
// (ngrok.io, github.io) do not count: their subdomains are not registered.
// public is whether the suffix is a registry's: nas.lan has a domain too.
func RegisteredDomain(name string) (domain string, public bool) {
	suffix, icann := publicsuffix.PublicSuffix(name)
	for !icann && strings.Contains(suffix, ".") {
		suffix, icann = publicsuffix.PublicSuffix(suffix[strings.Index(suffix, ".")+1:])
	}
	if suffix == name || !strings.HasSuffix(name, "."+suffix) {
		return "", icann
	}
	rest := strings.TrimSuffix(name, "."+suffix)
	return rest[strings.LastIndex(rest, ".")+1:] + "." + suffix, icann
}

// Lookups asks Cloudflare's malware-filtering resolver (1.1.1.2, over
// DNS over HTTPS) and the registries' RDAP servers (found through IANA's
// bootstrap file).
type Lookups struct {
	client    *http.Client
	dohURL    string
	bootstrap string
	mu        sync.Mutex
	rdap      map[string]string // TLD → RDAP base URL
	rdapUntil time.Time
}

func NewLookups() *Lookups {
	return &Lookups{
		client:    &http.Client{Timeout: lookupWait, CheckRedirect: checkRedirect},
		dohURL:    "https://security.cloudflare-dns.com/dns-query",
		bootstrap: "https://data.iana.org/rdap/dns.json",
	}
}

func (n *Lookups) get(ctx context.Context, u, accept string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	res, err := n.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 1<<20))
}

// checkRedirect: a registry may send on to another server of the internet's.
func checkRedirect(r *http.Request, via []*http.Request) error {
	if _, public := RegisteredDomain(r.URL.Hostname()); !public || r.URL.Scheme != "https" || len(via) > 3 {
		return errors.New("redirected to where it is not followed")
	}
	return nil
}

// Filter is the resolver's verdict: Blocked, Clean or Unknown.
func (n *Lookups) Filter(ctx context.Context, domain string) string {
	b, err := n.get(ctx, n.dohURL+"?type=A&name="+url.QueryEscape(domain), "application/dns-json")
	if err != nil {
		return Unknown
	}
	return dohVerdict(b)
}

// dohVerdict reads a DNS JSON answer: the filtering resolver answers a
// blocked domain with 0.0.0.0. A name that does not exist is not blocked.
func dohVerdict(b []byte) string {
	var a struct {
		Status *int
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		}
	}
	if json.Unmarshal(b, &a) != nil || a.Status == nil {
		return Unknown
	}
	if *a.Status != 0 && *a.Status != 3 {
		return Unknown
	}
	for _, x := range a.Answer {
		if x.Type == 1 && x.Data == "0.0.0.0" {
			return Blocked
		}
	}
	return Clean
}

// Registered is when domain was registered, ErrNoDate when its registry does
// not say.
func (n *Lookups) Registered(ctx context.Context, domain string) (time.Time, error) {
	base, err := n.rdapBase(ctx, domain[strings.LastIndex(domain, ".")+1:])
	if err != nil {
		return time.Time{}, err
	}
	if base == "" {
		return time.Time{}, ErrNoDate
	}
	b, err := n.get(ctx, strings.TrimSuffix(base, "/")+"/domain/"+url.PathEscape(domain), "application/rdap+json")
	if err != nil {
		return time.Time{}, err
	}
	return rdapRegistration(b)
}

// rdapBase is the RDAP server for a TLD from IANA's bootstrap file, read
// once a day (after a failure, again after a minute).
func (n *Lookups) rdapBase(ctx context.Context, tld string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if time.Now().After(n.rdapUntil) {
		b, err := n.get(ctx, n.bootstrap, "application/json")
		var m map[string]string
		if err == nil {
			m, err = rdapBootstrap(b)
		}
		if err != nil {
			n.rdapUntil = time.Now().Add(time.Minute)
		} else {
			n.rdap, n.rdapUntil = m, time.Now().Add(24*time.Hour)
		}
	}
	if n.rdap == nil {
		return "", errors.New("no list of RDAP servers")
	}
	return n.rdap[tld], nil
}

// rdapBootstrap maps each TLD of IANA's DNS bootstrap file to its first
// HTTPS server.
func rdapBootstrap(b []byte) (map[string]string, error) {
	var f struct {
		Services [][][]string `json:"services"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, s := range f.Services {
		if len(s) != 2 {
			continue
		}
		for _, u := range s[1] {
			if strings.HasPrefix(u, "https://") {
				for _, tld := range s[0] {
					out[strings.ToLower(tld)] = u
				}
				break
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("empty RDAP bootstrap")
	}
	return out, nil
}

// rdapRegistration is a domain object's registration event.
func rdapRegistration(b []byte) (time.Time, error) {
	var d struct {
		Events []struct {
			Action string `json:"eventAction"`
			Date   string `json:"eventDate"`
		} `json:"events"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return time.Time{}, err
	}
	for _, e := range d.Events {
		if e.Action != "registration" {
			continue
		}
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, e.Date); err == nil {
				return t, nil
			}
		}
	}
	return time.Time{}, ErrNoDate
}
