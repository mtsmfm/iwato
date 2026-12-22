//go:build uitest

package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTerminalStates(t *testing.T) {
	c := testConfig()
	seedAgentSandboxes(&c)
	d := NewFake()
	d.startAgents()
	s := newServer(c, d, true, "127.0.0.1:29999")
	if w := reviewRequest(s, "GET", "/api/terminals", "", "", "same-origin", s.host, nil, ""); w.Code != 401 {
		t.Fatal("without signing in", w.Code)
	}
	cookie, _ := reviewLogin(t, s)
	for range 100 {
		w := reviewRequest(s, "GET", "/api/terminals", "", "", "same-origin", s.host, cookie, "")
		var got struct{ Terminals []TerminalState }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		for _, x := range got.Terminals {
			if x.Sandbox == "web-app" && x.Term == mainTerm && x.State == "blocked" {
				if x.Kind != "permission" || x.Msg == "" || x.Title == "" {
					t.Fatalf("%+v", x)
				}
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("never blocked")
}
