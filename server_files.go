package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// pageFile is one of the page's files as it is served.
type pageFile struct {
	etag, gzEtag string
	gz           []byte // nil when gzip would not make it smaller
}

// pageFiles serves the page's files with an ETag of their content and
// no-cache instead of no-store: a phone reopening the page revalidates them
// instead of downloading them again. Text goes gzipped to browsers that
// take it.
func pageFiles(files fs.FS) http.Handler {
	next := http.FileServer(http.FS(files))
	var mu sync.Mutex
	known := map[string]*pageFile{}
	load := func(name string) *pageFile {
		mu.Lock()
		defer mu.Unlock()
		if f, ok := known[name]; ok {
			return f
		}
		// Misses are not kept: any path can be asked for.
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		f := &pageFile{etag: `"` + hex.EncodeToString(sum[:12]) + `"`}
		f.gzEtag = strings.TrimSuffix(f.etag, `"`) + `-gz"`
		switch path.Ext(name) {
		case ".html", ".js", ".css", ".svg", ".json", ".webmanifest", ".txt", ".md":
			var b bytes.Buffer
			w, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
			_, _ = w.Write(data)
			_ = w.Close()
			if b.Len() < len(data) {
				f.gz = b.Bytes()
			}
		}
		known[name] = f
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
		h.Set("Cache-Control", "no-cache")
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
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		if coding, _, _ := strings.Cut(part, ";"); strings.TrimSpace(coding) == "gzip" {
			return true
		}
	}
	return false
}
