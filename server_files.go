package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// pageFile is one of the page's files as it is served.
type pageFile struct {
	etag, gzEtag string
	gz           []byte // nil when gzip would not make it smaller
}

var (
	webStaticOnce sync.Once
	webPageFiles  http.Handler
	webFontFiles  http.Handler
)

// webStaticHandlers returns the cached static handlers for the embedded web
// files so large fonts are gzipped at most once per process.
func webStaticHandlers() (http.Handler, http.Handler) {
	webStaticOnce.Do(func() {
		files, _ := fs.Sub(webFiles, "web")
		webPageFiles = pageFiles(files)
		webFontFiles = fontFiles(files)
	})
	return webPageFiles, webFontFiles
}

// pageFiles serves the page's files with an ETag of their content and
// no-cache instead of no-store: a phone reopening the page revalidates them
// instead of downloading them again. Compressible files go gzipped to
// browsers that take it.
func pageFiles(files fs.FS) http.Handler {
	return staticFiles(files, "no-cache")
}

// fontFiles serves versioned fonts with immutable caching (and cached gzip for
// uncompressed formats). Missing files stay uncached.
func fontFiles(files fs.FS) http.Handler {
	return staticFiles(files, "public, max-age=31536000, immutable")
}

func gzipLevel(ext string) (int, bool) {
	switch ext {
	case ".html", ".js", ".css", ".svg", ".json", ".webmanifest", ".txt", ".md":
		return gzip.BestCompression, true
	case ".ttf", ".otf":
		return gzip.DefaultCompression, true
	default:
		return 0, false
	}
}

func buildPageFile(files fs.FS, name string) *pageFile {
	data, err := fs.ReadFile(files, name)
	if err != nil {
		return nil
	}
	sum := sha256.Sum256(data)
	f := &pageFile{etag: `"` + hex.EncodeToString(sum[:12]) + `"`}
	f.gzEtag = strings.TrimSuffix(f.etag, `"`) + `-gz"`
	if level, ok := gzipLevel(path.Ext(name)); ok {
		var b bytes.Buffer
		w, _ := gzip.NewWriterLevel(&b, level)
		_, _ = w.Write(data)
		_ = w.Close()
		if b.Len() < len(data) {
			f.gz = b.Bytes()
		}
	}
	return f
}

func staticFiles(files fs.FS, cacheControl string) http.Handler {
	next := http.FileServer(http.FS(files))
	var mu sync.Mutex
	known := map[string]*pageFile{}
	loading := map[string]chan struct{}{}
	load := func(name string) *pageFile {
		mu.Lock()
		if f, ok := known[name]; ok {
			mu.Unlock()
			return f
		}
		if wait, ok := loading[name]; ok {
			mu.Unlock()
			<-wait
			mu.Lock()
			f := known[name]
			mu.Unlock()
			return f
		}
		wait := make(chan struct{})
		loading[name] = wait
		mu.Unlock()

		f := buildPageFile(files, name)

		mu.Lock()
		// Misses are not kept: any path can be asked for.
		if f != nil {
			known[name] = f
		}
		delete(loading, name)
		mu.Unlock()
		close(wait)
		return f
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if strings.HasSuffix(r.URL.Path, "/") {
			name = path.Join(name, "index.html")
		}
		f := load(name)
		if f == nil {
			next.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", cacheControl)
		h.Set("Vary", "Accept-Encoding")
		if f.gz != nil && acceptsGzip(r) {
			h.Set("ETag", f.gzEtag)
			h.Set("Content-Encoding", "gzip")
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(f.gz))
			return
		}
		// FileServer answers If-None-Match against this ETag.
		h.Set("ETag", f.etag)
		next.ServeHTTP(w, r)
	})
}

func acceptsGzip(r *http.Request) bool {
	for _, hdr := range r.Header.Values("Accept-Encoding") {
		for _, part := range strings.Split(hdr, ",") {
			coding, params, _ := strings.Cut(part, ";")
			if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
				continue
			}
			if !zeroQuality(params) {
				return true
			}
		}
	}
	return false
}

func zeroQuality(params string) bool {
	for _, p := range strings.Split(params, ";") {
		k, v, ok := strings.Cut(p, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
			continue
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return err == nil && q <= 0
	}
	return false
}
