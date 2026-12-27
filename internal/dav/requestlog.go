package dav

import (
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

// Track logs a request still running at stallAfter then (a client such
// as Windows' WebClient waits on it), and one that took over slowAfter
// when it ends.
var (
	stallAfter = 30 * time.Second
	slowAfter  = 5 * time.Second
)

// RedactPath hides a secret URL's token, the first segment after /dav/
// when it is longer than a sandbox name can be.
func RedactPath(p string) string {
	rest, ok := strings.CutPrefix(p, "/dav/")
	if !ok {
		return p
	}
	first, after, cut := strings.Cut(rest, "/")
	if len(first) <= 32 {
		return p
	}
	if cut {
		return "/dav/<secret>/" + after
	}
	return "/dav/<secret>"
}

// statusWriter records the status; a response written without
// WriteHeader is a 200.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Track serves r with next and logs what a client may get stuck on, with
// the client's port (which connection), Depth, status and time: a request
// still running after stallAfter, one over slowAfter, and every error but
// 404 (clients probe for desktop.ini and the like). A 401 is one: Windows'
// WebClient refuses the whole server after one on http.
func Track(w http.ResponseWriter, r *http.Request, next func(http.ResponseWriter, *http.Request)) {
	start := time.Now()
	req := r.Method + " " + RedactPath(r.URL.Path)
	if d := r.Header.Get("Depth"); d != "" {
		req += " depth=" + strings.ToValidUTF8(d[:min(len(d), 10)], "?")
	}
	if _, port, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		req = port + " " + req
	}
	req = strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f {
			return '?'
		}
		return c
	}, req)
	after := stallAfter
	stall := time.AfterFunc(after, func() {
		log.Printf("files: %s still running after %s", req, after)
	})
	sw := &statusWriter{ResponseWriter: w}
	defer func() {
		stall.Stop()
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		took := time.Since(start).Round(time.Millisecond)
		if (status >= 400 && status != http.StatusNotFound) || took > slowAfter {
			log.Printf("files: %s -> %d in %s", req, status, took)
		}
	}()
	next(sw, r)
}
