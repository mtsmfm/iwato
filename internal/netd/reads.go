//go:build linux

package netd

import (
	"net/http"
	"time"
)

// Reading from hosts that no rule names (ADR 0054). A read sends its URL and
// some headers: they are limited, so that a program cannot carry a source tree
// out in them. Little of it still gets out.
const (
	readLimit  = 256 << 10 // bytes a sandbox may send in readWindow
	readWindow = 24 * time.Hour
	// For each part, also one sent before: which of them it is says something,
	// but less than this, as the limit bounds how many there are.
	readCost = 4
)

// readHeader are the only headers sent.
var readHeader = []string{
	"Accept", "Accept-Encoding", "Accept-Language", "Cache-Control", "If-Modified-Since",
	"If-None-Match", "If-Range", "Origin", "Range", "User-Agent",
}

func readHeaders(h http.Header) http.Header {
	out := http.Header{}
	for _, name := range readHeader {
		if v := h[name]; len(v) > 0 {
			out[name] = v
		}
	}
	return out
}

// sent is what a sandbox sent in reads since from.
type sent struct {
	from  time.Time
	bytes int
	seen  map[string]bool
}

// add counts the parts of a request, unless they go over the limit.
func (s *sent) add(now time.Time, parts []string) bool {
	if now.Sub(s.from) >= readWindow {
		*s = sent{from: now, seen: map[string]bool{}}
	}
	n, fresh := 0, map[string]bool{}
	for _, p := range parts {
		n += readCost
		if !s.seen[p] && !fresh[p] {
			fresh[p] = true
			n += len(p)
		}
	}
	if s.bytes+n > readLimit {
		return false
	}
	s.bytes += n
	for p := range fresh {
		s.seen[p] = true
	}
	return true
}

func (s *Server) spend(id, host, path, query string, h http.Header) bool {
	parts := []string{host, path, query}
	for _, name := range readHeader {
		parts = append(parts, h[name]...)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.boxes[id]
	return b != nil && b.sent.add(time.Now(), parts)
}
