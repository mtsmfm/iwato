package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestTerminalStatesETag(t *testing.T) {
	rt := &screensNotifyRuntime{
		screens: map[string]termScreen{
			mainTerm: {title: "shell", topic: "Fix polling"},
		},
	}
	s := newServer(testConfig(), rt, false, "127.0.0.1:29999")
	cookie, _ := reviewLogin(t, s)
	h := s.Handler()

	get := func(inm []string, ae string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, s.origin+"/api/terminals", nil)
		r.Host = s.host
		r.AddCookie(cookie)
		for _, v := range inm {
			r.Header.Add("If-None-Match", v)
		}
		if ae != "" {
			r.Header.Set("Accept-Encoding", ae)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Unauthenticated request with If-None-Match: * must return 401, not 304.
	unauthReq := httptest.NewRequest(http.MethodGet, s.origin+"/api/terminals", nil)
	unauthReq.Host = s.host
	unauthReq.Header.Set("If-None-Match", "*")
	unauthW := httptest.NewRecorder()
	h.ServeHTTP(unauthW, unauthReq)
	if unauthW.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated If-None-Match *: code=%d, want 401", unauthW.Code)
	}

	// Initial GET without If-None-Match returns 200, Cache-Control: no-cache, Vary: Accept-Encoding and a weak ETag.
	w1 := get(nil, "")
	if w1.Code != http.StatusOK {
		t.Fatalf("first GET: code=%d body=%q", w1.Code, w1.Body.String())
	}
	etag1 := w1.Header().Get("ETag")
	if !strings.HasPrefix(etag1, `W/"`) || !strings.HasSuffix(etag1, `"`) {
		t.Fatalf("expected weak quoted ETag, got %q", etag1)
	}
	if cc := w1.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control=%q, want no-cache", cc)
	}
	if vary := w1.Header().Values("Vary"); len(vary) != 1 || vary[0] != "Accept-Encoding" {
		t.Fatalf("Vary=%v, want [Accept-Encoding]", vary)
	}
	var got struct{ Terminals []TerminalState }
	if err := json.Unmarshal(w1.Body.Bytes(), &got); err != nil || len(got.Terminals) != 1 || got.Terminals[0].Topic != "Fix polling" {
		t.Fatalf("body=%q err=%v", w1.Body.String(), err)
	}

	// Matching If-None-Match (exact, strong form, comma list with quoted comma, wildcard, multi-header) returns 304 with no body.
	strong1 := strings.TrimPrefix(etag1, "W/")
	for _, tc := range []struct {
		name string
		inm  []string
	}{
		{"exact", []string{etag1}},
		{"strong", []string{strong1}},
		{"list", []string{`"other", ` + etag1}},
		{"quoted-comma", []string{`"a,b", ` + etag1}},
		{"wildcard", []string{"*"}},
		{"second-header", []string{"invalid", etag1}},
	} {
		w := get(tc.inm, "gzip")
		if w.Code != http.StatusNotModified || w.Body.Len() != 0 {
			t.Fatalf("%s: code=%d len=%d", tc.name, w.Code, w.Body.Len())
		}
		if w.Header().Get("ETag") != etag1 || w.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s: headers etag=%q cc=%q", tc.name, w.Header().Get("ETag"), w.Header().Get("Cache-Control"))
		}
		if !strings.Contains(w.Header().Get("Vary"), "Accept-Encoding") {
			t.Fatalf("%s: missing Vary Accept-Encoding: %q", tc.name, w.Header().Get("Vary"))
		}
	}

	// Non-matching or malformed If-None-Match returns 200.
	for _, bad := range []string{`W/"0000000000000000"`, `w/` + strong1, etag1 + "junk"} {
		w := get([]string{bad}, "")
		if w.Code != http.StatusOK || w.Header().Get("ETag") != etag1 {
			t.Fatalf("bad=%q: code=%d etag=%q", bad, w.Code, w.Header().Get("ETag"))
		}
	}

	// State change yields a new ETag and 200 OK even when the previous ETag is sent.
	rt.screens[mainTerm] = termScreen{title: "shell", topic: "Done"}
	w2 := get([]string{etag1}, "")
	if w2.Code != http.StatusOK {
		t.Fatalf("after change: code=%d", w2.Code)
	}
	etag2 := w2.Header().Get("ETag")
	if etag2 == "" || etag2 == etag1 {
		t.Fatalf("expected new ETag after change: old=%q new=%q", etag1, etag2)
	}
	got.Terminals = nil
	if err := json.Unmarshal(w2.Body.Bytes(), &got); err != nil || len(got.Terminals) != 1 || got.Terminals[0].Topic != "Done" {
		t.Fatalf("updated body=%q err=%v", w2.Body.String(), err)
	}

	// Large payload still compresses via writeJSONBytes and answers 304 on the next poll.
	for i := 0; i < 8; i++ {
		rt.screens["term-"+strconv.Itoa(i)] = termScreen{title: strings.Repeat("work-", 10), topic: "task " + strconv.Itoa(i)}
	}
	wgz := get(nil, "gzip")
	if wgz.Code != http.StatusOK || wgz.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip 200: code=%d ce=%q", wgz.Code, wgz.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(bytes.NewReader(wgz.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(zr)
	if err != nil || !bytes.Contains(decoded, []byte(`"task 7"`)) {
		t.Fatalf("decoded gzip mismatch: err=%v len=%d", err, len(decoded))
	}
	wgz304 := get([]string{wgz.Header().Get("ETag")}, "gzip")
	if wgz304.Code != http.StatusNotModified || wgz304.Body.Len() != 0 {
		t.Fatalf("gzip 304: code=%d len=%d", wgz304.Code, wgz304.Body.Len())
	}
}

type sandboxETagRuntime struct {
	reviewRuntime
	mu     sync.Mutex
	states map[string]string
}

func (r *sandboxETagRuntime) Status(_ context.Context, w Sandbox) Status {
	r.mu.Lock()
	st := r.states[w.Name]
	r.mu.Unlock()
	if st == "" {
		st = "stopped"
	}
	return Status{Name: w.Name, State: st}
}

func TestSandboxesETag(t *testing.T) {
	rt := &sandboxETagRuntime{states: map[string]string{"dev": "stopped"}}
	s := newServer(testConfig(), rt, false, "127.0.0.1:29999")
	cookie, csrf := reviewLogin(t, s)
	h := s.Handler()

	get := func(inm []string, ae string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, s.origin+"/api/sandboxes", nil)
		r.Host = s.host
		r.AddCookie(cookie)
		for _, v := range inm {
			r.Header.Add("If-None-Match", v)
		}
		if ae != "" {
			r.Header.Set("Accept-Encoding", ae)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Unauthenticated request with If-None-Match: * must return 401, not 304.
	unauthReq := httptest.NewRequest(http.MethodGet, s.origin+"/api/sandboxes", nil)
	unauthReq.Host = s.host
	unauthReq.Header.Set("If-None-Match", "*")
	unauthW := httptest.NewRecorder()
	h.ServeHTTP(unauthW, unauthReq)
	if unauthW.Code != http.StatusUnauthorized || unauthW.Header().Get("ETag") != "" {
		t.Fatalf("unauthenticated If-None-Match *: code=%d etag=%q, want 401", unauthW.Code, unauthW.Header().Get("ETag"))
	}

	// Initial GET returns 200, Cache-Control: no-store, Vary: Accept-Encoding, and a weak ETag.
	w1 := get(nil, "")
	if w1.Code != http.StatusOK {
		t.Fatalf("first GET: code=%d body=%q", w1.Code, w1.Body.String())
	}
	etag1 := w1.Header().Get("ETag")
	if !strings.HasPrefix(etag1, `W/"`) || !strings.HasSuffix(etag1, `"`) {
		t.Fatalf("expected weak quoted ETag, got %q", etag1)
	}
	if cc := w1.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control=%q, want no-store", cc)
	}
	if vary := w1.Header().Values("Vary"); len(vary) != 1 || vary[0] != "Accept-Encoding" {
		t.Fatalf("Vary=%v, want [Accept-Encoding]", vary)
	}
	var got struct{ Sandboxes []Status }
	if err := json.Unmarshal(w1.Body.Bytes(), &got); err != nil || len(got.Sandboxes) != 1 || got.Sandboxes[0].State != "stopped" {
		t.Fatalf("body=%q err=%v", w1.Body.String(), err)
	}

	// Matching If-None-Match returns 304 with empty body and matching headers.
	w304 := get([]string{etag1}, "gzip")
	if w304.Code != http.StatusNotModified || w304.Body.Len() != 0 {
		t.Fatalf("304: code=%d len=%d", w304.Code, w304.Body.Len())
	}
	if w304.Header().Get("ETag") != etag1 || w304.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("304 headers: etag=%q cc=%q", w304.Header().Get("ETag"), w304.Header().Get("Cache-Control"))
	}
	if !strings.Contains(w304.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("304 missing Vary Accept-Encoding: %q", w304.Header().Get("Vary"))
	}

	// Sandbox state change yields 200 with a new ETag even when the previous ETag is sent.
	rt.mu.Lock()
	rt.states["dev"] = "running"
	rt.mu.Unlock()
	w2 := get([]string{etag1}, "")
	if w2.Code != http.StatusOK {
		t.Fatalf("after state change: code=%d", w2.Code)
	}
	etag2 := w2.Header().Get("ETag")
	if etag2 == "" || etag2 == etag1 {
		t.Fatalf("expected new ETag after state change: old=%q new=%q", etag1, etag2)
	}
	got.Sandboxes = nil
	if err := json.Unmarshal(w2.Body.Bytes(), &got); err != nil || len(got.Sandboxes) != 1 || got.Sandboxes[0].State != "running" {
		t.Fatalf("updated body=%q err=%v", w2.Body.String(), err)
	}

	// Sandbox config change (creating a sandbox) yields a new ETag and 200.
	if c := reviewRequest(s, "POST", "/api/sandboxes", `{"name":"web"}`, s.origin, "same-origin", s.host, cookie, csrf).Code; c != http.StatusOK {
		t.Fatalf("create sandbox: code=%d", c)
	}
	w3 := get([]string{etag2}, "")
	if w3.Code != http.StatusOK {
		t.Fatalf("after create: code=%d", w3.Code)
	}
	etag3 := w3.Header().Get("ETag")
	if etag3 == "" || etag3 == etag2 {
		t.Fatalf("expected new ETag after create: old=%q new=%q", etag2, etag3)
	}

	// Large payload compresses via writeJSONBytes and answers 304 on the next gzip poll.
	for i := 0; i < 6; i++ {
		if c := reviewRequest(s, "POST", "/api/sandboxes", `{"name":"sb-`+strconv.Itoa(i)+`","cpus":4,"memoryGiB":8}`, s.origin, "same-origin", s.host, cookie, csrf).Code; c != http.StatusOK {
			t.Fatalf("create sb-%d: code=%d", i, c)
		}
	}
	wgz := get(nil, "gzip")
	if wgz.Code != http.StatusOK || wgz.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip 200: code=%d ce=%q", wgz.Code, wgz.Header().Get("Content-Encoding"))
	}
	zr, err := gzip.NewReader(bytes.NewReader(wgz.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(zr)
	if err != nil || !bytes.Contains(decoded, []byte(`"sb-5"`)) {
		t.Fatalf("decoded gzip mismatch: err=%v len=%d", err, len(decoded))
	}
	wgz304 := get([]string{wgz.Header().Get("ETag")}, "gzip")
	if wgz304.Code != http.StatusNotModified || wgz304.Body.Len() != 0 {
		t.Fatalf("gzip 304: code=%d len=%d", wgz304.Code, wgz304.Body.Len())
	}
}
