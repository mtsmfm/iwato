//go:build uitest

package app

import (
	"context"
	"strings"
	"time"

	"iwato/internal/hostcheck"
)

// fakeHostLookups stand in for the resolver and RDAP: fakeMalwareHost is
// blocked and registered 6 days ago, a domain with "unknown" in its name
// gets no answers, and every other domain is old and clean.
type fakeHostLookups struct{}

const fakeMalwareHost = "cdn-x7k2q.top"

func (fakeHostLookups) Filter(_ context.Context, domain string) string {
	switch {
	case domain == fakeMalwareHost:
		return "blocked"
	case strings.Contains(domain, "unknown"):
		return "unknown"
	}
	return "clean"
}

func (fakeHostLookups) Registered(_ context.Context, domain string) (time.Time, error) {
	switch {
	case domain == fakeMalwareHost:
		return time.Now().Add(-6 * 24 * time.Hour), nil
	case strings.Contains(domain, "unknown"):
		return time.Time{}, hostcheck.ErrNoDate
	}
	return time.Date(2008, 3, 1, 0, 0, 0, 0, time.UTC), nil
}
