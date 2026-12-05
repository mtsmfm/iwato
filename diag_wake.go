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

// handleDiagPage logs what a page did around a wake (web/app.js diagEvent):
// each event at the page's clock, and per batch the page's clock when sent
// against the server's on arrival (their difference is the clock skew plus
// the time on the way).
func (s *Server) handleDiagPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	if !s.require(w, r, true) {
		return
	}
	var body struct {
		Page   string `json:"page"`
		Sent   int64  `json:"sent"`
		Events []struct {
			T int64  `json:"t"`
			E string `json:"e"`
			D string `json:"d"`
		} `json:"events"`
	}
	if decodeLimit(w, r, &body, 64<<10) != nil || len(body.Events) > 200 {
		fail(w, 400, "invalid diag report")
		return
	}
	clock := func(ms int64) string { return time.UnixMilli(ms).Format("15:04:05.000") }
	page := diagClean(body.Page, 8)
	now := time.Now()
	log.Printf("diag: page %s sent %d events at %s (page clock), arrived %s (%+dms)", page, len(body.Events), clock(body.Sent), now.Format("15:04:05.000"), now.UnixMilli()-body.Sent)
	for _, e := range body.Events {
		log.Printf("diag: page %s %s %s %s", page, clock(e.T), diagClean(e.E, 32), diagClean(e.D, 200))
	}
	jsonResponse(w, 200, map[string]any{"ok": true})
}

// diagClean keeps a page's text to one printable line of at most n bytes.
func diagClean(v string, n int) string {
	v = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, v)
	if len(v) > n {
		v = strings.ToValidUTF8(v[:n], "")
	}
	return v
}
