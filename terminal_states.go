package main

import (
	"cmp"
	"net/http"
	"slices"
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
	w.Header().Set("Cache-Control", "no-cache")
	writeJSONETag(w, r, map[string]any{"terminals": terms})
}
