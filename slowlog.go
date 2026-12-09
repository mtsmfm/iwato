package main

import (
	"context"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Lines for when Iwato answers late (a phone waking, the PC pausing):
// requests over the tailnet that took long, pauses of the process, and the
// page's own events around a slow reconnect (web/app.js pageLog).

const slowRequest = 2 * time.Second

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
			log.Printf("process: did not run for %v (wall clock %v)", gap.Round(time.Millisecond), now.Round(0).Sub(last.Round(0)).Round(time.Millisecond))
		}
		last = now
	}
}

var transferPath = regexp.MustCompile(`^/api/sandboxes/[^/]+/editor/(?:upload|download|media)$`)

// slowRequests logs requests over the tailnet (TLS: the admin node) that
// took over slowRequest. Not WebDAV (a secret URL's path is its key;
// dav.Track logs it redacted), not WebSockets (they stay open) and not the
// files tab's transfers (as long as the file is big).
func slowRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || strings.HasPrefix(r.URL.Path, "/dav/") || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || transferPath.MatchString(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		next.ServeHTTP(w, r)
		if d := time.Since(start); d > slowRequest {
			log.Printf("http: %s %s from %s took %v", r.Method, r.URL.Path, r.RemoteAddr, d.Round(time.Millisecond))
		}
	})
}

// handlePageLog logs the events a page kept before and after a slow
// reconnect, at the page's clock; per report also the page's clock when sent
// against Iwato's on arrival (their difference is the clock skew plus the
// time on the way).
func (s *Server) handlePageLog(w http.ResponseWriter, r *http.Request) {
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
	if decodeLimit(w, r, &body, 32<<10) != nil || !presencePagePattern.MatchString(body.Page) || len(body.Events) > 50 {
		fail(w, 400, "invalid page log")
		return
	}
	clock := func(ms int64) string { return time.UnixMilli(ms).Format("15:04:05.000") }
	page := body.Page[:8]
	now := time.Now()
	log.Printf("page %s: %d events, sent %s (page clock), arrived %s (%+dms)", page, len(body.Events), clock(body.Sent), now.Format("15:04:05.000"), now.UnixMilli()-body.Sent)
	for _, e := range body.Events {
		log.Printf("page %s: %s %s %s", page, clock(e.T), oneLine(e.E, 32), oneLine(e.D, 200))
	}
	jsonResponse(w, 200, map[string]any{"ok": true})
}

// oneLine keeps a page's text to one printable line of at most n bytes.
func oneLine(v string, n int) string {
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
