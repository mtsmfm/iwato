package main

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"
)

// Diagnosis of the page answering late after a phone wakes (not for main).

// watchPauses logs when the process did not run for a while: Windows
// throttling or suspending it, or the PC sleeping.
func watchPauses(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now()
		if gap := now.Sub(last); gap > 3*time.Second {
			log.Printf("diag: the process did not run for %v (wall clock %v)", gap.Round(time.Millisecond), now.Round(0).Sub(last.Round(0)).Round(time.Millisecond))
		}
		last = now
	}
}

// diagRequests logs every request that came over the tailnet (TLS: the
// admin node), when it arrived and how long it took. Not WebDAV: a secret
// URL's path is its key (dav.Track logs WebDAV redacted).
func diagRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || strings.HasPrefix(r.URL.Path, "/dav/") {
			next.ServeHTTP(w, r)
			return
		}
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			log.Printf("diag: %s %s from %s (websocket)", r.Method, r.URL.Path, r.RemoteAddr)
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("diag: %s %s from %s %v", r.Method, r.URL.Path, r.RemoteAddr, time.Since(start).Round(time.Millisecond))
	})
}
