package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
)

// TerminalState is a running terminal Iwato holds, for the sidebar: its
// title, its topic, its program and what its program reports of itself (OSC 7501).
type TerminalState struct {
	Sandbox string `json:"sandbox"`
	Term    string `json:"term"`
	Title   string `json:"title,omitempty"`
	Topic   string `json:"topic,omitempty"`   // what an agent says it works on (iwato-topic)
	Program string `json:"program,omitempty"` // the name of the one in the foreground
	State   string `json:"state,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Msg     string `json:"msg,omitempty"`
	// Background: what it left running (State "background").
	Background []string `json:"background,omitempty"`
}

// handleTerminalStates serves GET /api/terminals from memory: the page asks
// every 3 seconds, using a weak ETag so unchanged polls answer 304.
func (s *Server) handleTerminalStates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	if !s.require(w, r, false) {
		return
	}
	terms := []TerminalState{}
	if rt, ok := s.rt.(screensRuntime); ok {
		for _, sb := range s.sandboxList() {
			for name, scr := range rt.TerminalScreens(sb) {
				st := scr.activity.Status
				terms = append(terms, TerminalState{sb.Name, name, scr.title, scr.topic, scr.program, st.State, st.Kind, st.Msg, scr.background})
			}
		}
	}
	slices.SortFunc(terms, func(a, b TerminalState) int {
		return cmp.Or(cmp.Compare(a.Sandbox, b.Sandbox), cmp.Compare(a.Term, b.Term))
	})
	raw, err := json.Marshal(map[string]any{"terminals": terms})
	if err != nil {
		fail(w, 500, "marshal failed")
		return
	}
	sum := sha256.Sum256(raw)
	etag := `W/"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Vary", "Accept-Encoding")
	w.Header().Set("ETag", etag)
	if etagMatches(r.Header.Values("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSONBytes(w, 200, raw)
}

// etagMatches reports whether any If-None-Match header value matches etag
// under RFC 9110 weak comparison.
func etagMatches(values []string, etag string) bool {
	want := strings.TrimPrefix(etag, "W/")
	if want == "" {
		return false
	}
	for _, hdr := range values {
		s := strings.TrimSpace(hdr)
		if s == "*" {
			return true
		}
		for s != "" {
			s = strings.TrimLeft(s, " \t,")
			if s == "" {
				break
			}
			s = strings.TrimPrefix(s, "W/")
			if !strings.HasPrefix(s, `"`) {
				break
			}
			end := strings.IndexByte(s[1:], '"')
			if end < 0 {
				break
			}
			tag := s[:end+2]
			rest := strings.TrimLeft(s[end+2:], " \t")
			if rest != "" && rest[0] != ',' {
				break
			}
			if tag == want {
				return true
			}
			s = rest
		}
	}
	return false
}
