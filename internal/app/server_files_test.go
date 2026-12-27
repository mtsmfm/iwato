package app

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// The page's files are revalidated, not downloaded again: each encoding has
// its own ETag, and a match answers 304 (FileServer reads the ETag set
// before it).
func TestPageFilesRevalidate(t *testing.T) {
	s := newServer(testConfig(), &reviewRuntime{}, false, "127.0.0.1:29999")
	want, err := webFiles.ReadFile("app.js")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := webFiles.ReadFile("embed.go"); err == nil {
		t.Fatal("web/embed.go must not be embedded")
	}
	// Every non-.go file under web/ must be matched by web/embed.go.
	webDir := filepath.Join(repoRoot(), "web")
	if err := filepath.WalkDir(webDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(webDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(rel, ".go") {
			return nil
		}
		if _, err := fs.Stat(webFiles, rel); err != nil {
			t.Errorf("web/%s is missing from web/embed.go: %v", rel, err)
		}
		return nil
	}); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	get := func(gz bool, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", s.origin+"/app.js", nil)
		r.Host = s.host
		if gz {
			r.Header.Set("Accept-Encoding", "gzip, deflate, br")
		}
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	for _, gz := range []bool{false, true} {
		w := get(gz, "")
		body := w.Body.Bytes()
		if gz {
			if w.Header().Get("Content-Encoding") != "gzip" {
				t.Fatal("not gzipped")
			}
			zr, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			body, _ = io.ReadAll(zr)
		}
		etag := w.Header().Get("ETag")
		if w.Code != 200 || !bytes.Equal(body, want) || etag == "" || w.Header().Get("Cache-Control") != "no-cache" {
			t.Fatal(gz, w.Code, etag, w.Header().Get("Cache-Control"), len(body))
		}
		if w := get(gz, etag); w.Code != 304 || w.Body.Len() != 0 {
			t.Fatal("not revalidated", gz, w.Code)
		}
		if w := get(!gz, etag); w.Code != 200 {
			t.Fatal("one encoding's ETag matched the other's", gz, w.Code)
		}
	}
}

func TestFontFilesGzipAndRevalidate(t *testing.T) {
	s := newServer(testConfig(), &reviewRuntime{}, false, "127.0.0.1:29999")
	h := s.Handler()
	const font = "/vendor/fonts/iwato-mono-2.0.0-regular-base.woff2"

	// Missing fonts stay 404 and uncached, even when gzip is requested.
	rm := httptest.NewRequest("GET", s.origin+"/vendor/fonts/missing.woff2", nil)
	rm.Host = s.host
	rm.Header.Set("Accept-Encoding", "gzip")
	wm := httptest.NewRecorder()
	h.ServeHTTP(wm, rm)
	if wm.Code != 404 || strings.Contains(wm.Header().Get("Cache-Control"), "max-age") || wm.Header().Get("Content-Encoding") != "" {
		t.Fatalf("missing font: code=%d cc=%q ce=%q", wm.Code, wm.Header().Get("Cache-Control"), wm.Header().Get("Content-Encoding"))
	}

	// Uncompressed .ttf fonts still get cached gzip and respect q=0.
	ttfData := bytes.Repeat([]byte("TTF-TEST-PAYLOAD-0123456789"), 200)
	ttfHandler := fontFiles(fstest.MapFS{"vendor/fonts/test.ttf": {Data: ttfData}})
	ttfGet := func(ae, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://example/vendor/fonts/test.ttf", nil)
		if ae != "" {
			r.Header.Set("Accept-Encoding", ae)
		}
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		ttfHandler.ServeHTTP(w, r)
		return w
	}
	ttfRaw := ttfGet("", "")
	ttfGz := ttfGet("gzip, deflate, br", "")
	if ttfRaw.Code != 200 || ttfRaw.Header().Get("Content-Encoding") != "" || ttfRaw.Header().Get("Content-Type") != "font/ttf" {
		t.Fatalf("ttf raw: code=%d ce=%q ct=%q", ttfRaw.Code, ttfRaw.Header().Get("Content-Encoding"), ttfRaw.Header().Get("Content-Type"))
	}
	if ttfGz.Code != 200 || ttfGz.Header().Get("Content-Encoding") != "gzip" || ttfGz.Header().Get("ETag") == ttfRaw.Header().Get("ETag") {
		t.Fatalf("ttf gz: code=%d ce=%q etag=%q", ttfGz.Code, ttfGz.Header().Get("Content-Encoding"), ttfGz.Header().Get("ETag"))
	}
	if w := ttfGet("gzip;q=0", ""); w.Code != 200 || w.Header().Get("Content-Encoding") != "" || !bytes.Equal(w.Body.Bytes(), ttfData) {
		t.Fatalf("ttf q=0 was gzipped: code=%d ce=%q", w.Code, w.Header().Get("Content-Encoding"))
	}

	want, err := webFiles.ReadFile(strings.TrimPrefix(font, "/"))
	if err != nil {
		t.Skip("fonts not restored (scripts/fetch-vendor.py)")
	}
	get := func(ae, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", s.origin+font, nil)
		r.Host = s.host
		if ae != "" {
			r.Header.Set("Accept-Encoding", ae)
		}
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	raw := get("", "")
	if raw.Code != 200 || !bytes.Equal(raw.Body.Bytes(), want) {
		t.Fatalf("raw font: code=%d len=%d want=%d", raw.Code, raw.Body.Len(), len(want))
	}
	if raw.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" ||
		raw.Header().Get("Content-Encoding") != "" ||
		raw.Header().Get("Content-Type") != "font/woff2" {
		t.Fatalf("raw headers: cc=%q ce=%q ct=%q",
			raw.Header().Get("Cache-Control"), raw.Header().Get("Content-Encoding"), raw.Header().Get("Content-Type"))
	}
	etag := raw.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}

	// WOFF2 is already Brotli-compressed and must not be double-gzipped.
	gz := get("gzip, deflate, br", "")
	if gz.Code != 200 || !bytes.Equal(gz.Body.Bytes(), want) ||
		gz.Header().Get("Content-Encoding") != "" ||
		gz.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" ||
		gz.Header().Get("Content-Type") != "font/woff2" ||
		gz.Header().Get("ETag") != etag {
		t.Fatalf("woff2 with gzip accept: code=%d ce=%q cc=%q ct=%q etag=%q",
			gz.Code, gz.Header().Get("Content-Encoding"), gz.Header().Get("Cache-Control"),
			gz.Header().Get("Content-Type"), gz.Header().Get("ETag"))
	}

	// Revalidation answers 304 for both raw and gzip-accepting clients.
	if w := get("", etag); w.Code != 304 || w.Body.Len() != 0 {
		t.Fatalf("raw 304 failed: code=%d len=%d", w.Code, w.Body.Len())
	}
	if w := get("gzip", etag); w.Code != 304 || w.Body.Len() != 0 {
		t.Fatalf("gz 304 failed: code=%d len=%d", w.Code, w.Body.Len())
	}
}

func TestAPIJSONGzip(t *testing.T) {
	cfg := testConfig()
	for i := 0; i < 6; i++ {
		cfg.Sandboxes = append(cfg.Sandboxes, Sandbox{Name: "sb-" + strconv.Itoa(i), CPUs: 4, MemoryGiB: 8})
	}
	s := newServer(cfg, &reviewRuntime{}, false, "127.0.0.1:29999")
	cookie, _ := reviewLogin(t, s)
	h := s.Handler()

	do := func(path, ae string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", s.origin+path, nil)
		r.Host = s.host
		r.AddCookie(cookie)
		if ae != "" {
			r.Header.Set("Accept-Encoding", ae)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Large JSON (>= 256 B): compressed when client accepts gzip.
	raw := do("/api/sandboxes", "")
	if raw.Code != 200 || raw.Header().Get("Content-Encoding") != "" || raw.Body.Len() < jsonGzipThreshold {
		t.Fatalf("raw api: code=%d ce=%q len=%d", raw.Code, raw.Header().Get("Content-Encoding"), raw.Body.Len())
	}
	gz := do("/api/sandboxes", "gzip, deflate")
	if gz.Code != 200 || gz.Header().Get("Content-Encoding") != "gzip" ||
		!strings.Contains(gz.Header().Get("Vary"), "Accept-Encoding") ||
		gz.Header().Get("Content-Length") != strconv.Itoa(gz.Body.Len()) ||
		gz.Body.Len() >= raw.Body.Len() {
		t.Fatalf("gz api: code=%d ce=%q vary=%q cl=%q gz=%d raw=%d",
			gz.Code, gz.Header().Get("Content-Encoding"), gz.Header().Get("Vary"),
			gz.Header().Get("Content-Length"), gz.Body.Len(), raw.Body.Len())
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(zr)
	if err != nil || !bytes.Equal(decoded, raw.Body.Bytes()) {
		t.Fatalf("decoded api mismatch: err=%v got=%q want=%q", err, decoded, raw.Body.Bytes())
	}

	// q=0 disables gzip.
	no := do("/api/sandboxes", "gzip;q=0")
	if no.Code != 200 || no.Header().Get("Content-Encoding") != "" || !bytes.Equal(no.Body.Bytes(), raw.Body.Bytes()) {
		t.Fatalf("q=0 api: code=%d ce=%q", no.Code, no.Header().Get("Content-Encoding"))
	}

	// Small JSON (< 256 B) skips gzip even when Accept-Encoding: gzip is set.
	small := do("/api/session", "gzip")
	if small.Code != 200 || small.Header().Get("Content-Encoding") != "" || small.Body.Len() >= jsonGzipThreshold {
		t.Fatalf("small api: code=%d ce=%q len=%d", small.Code, small.Header().Get("Content-Encoding"), small.Body.Len())
	}
	var sess map[string]string
	if err := json.Unmarshal(small.Body.Bytes(), &sess); err != nil || sess["csrf"] == "" {
		t.Fatalf("small api body: err=%v body=%q", err, small.Body.String())
	}

	// Incompressible >= 256 B JSON falls back to raw instead of expanding.
	const alphabet = "!#$%'()*+,-./0123456789:;=?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[]^_`abcdefghijklmnopqrstuvwxyz{|}~"
	var rnd strings.Builder
	var x uint64 = 0x123456789abcdef1
	for i := 0; i < 248; i++ {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		rnd.WriteByte(alphabet[x%uint64(len(alphabet))])
	}
	wi := httptest.NewRecorder()
	jsonResponse(gzipJSONWriter{wi}, 200, map[string]string{"data": rnd.String()})
	if wi.Code != 200 || wi.Header().Get("Content-Encoding") != "" || wi.Body.Len() < jsonGzipThreshold {
		t.Fatalf("incompressible json was gzipped: code=%d ce=%q len=%d", wi.Code, wi.Header().Get("Content-Encoding"), wi.Body.Len())
	}

	// 204 No Content skips gzip encoding.
	w204 := httptest.NewRecorder()
	jsonResponse(gzipJSONWriter{w204}, http.StatusNoContent, nil)
	if w204.Code != http.StatusNoContent || w204.Header().Get("Content-Encoding") != "" {
		t.Fatalf("204 had Content-Encoding=%q", w204.Header().Get("Content-Encoding"))
	}
}
