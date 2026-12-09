package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http/httptest"
	"testing"
)

// The page's files are revalidated, not downloaded again: each encoding has
// its own ETag, and a match answers 304 (FileServer reads the ETag set
// before it).
func TestPageFilesRevalidate(t *testing.T) {
	s := newServer(testConfig(), &reviewRuntime{}, false, "127.0.0.1:29999")
	want, err := webFiles.ReadFile("web/app.js")
	if err != nil {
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
