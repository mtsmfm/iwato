//go:build uitest

package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNetworkModeRoutes(t *testing.T) {
	d := NewFake()
	s := newServer(testConfig(), d, true, "127.0.0.1:29999")
	cookie, csrf := reviewLogin(t, s)
	do := func(method, path, body string, want int) string {
		t.Helper()
		r := reviewRequest(s, method, path, body, s.origin, "same-origin", s.host, cookie, csrf)
		if r.Code != want {
			t.Fatalf("%s %s %s: %d %s", method, path, body, r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	// is checks the mode in the page's view, the settings and the policy.
	is := func(mode string) {
		t.Helper()
		var v ProposalView
		if err := json.Unmarshal([]byte(do("GET", "/api/sandboxes/box/proposals", "", 200)), &v); err != nil {
			t.Fatal(err)
		}
		if sb, _ := s.lookupSandbox("box"); v.Network != mode || sb.Network != mode {
			t.Fatalf("want %q: the page has %q, the settings %q", mode, v.Network, sb.Network)
		}
		if v.Policy == nil {
			return
		}
		var names []string
		for _, r := range v.Policy.Rules {
			if r.Source == "network-mode" {
				names = append(names, r.Name)
			}
		}
		if strings.Join(names, " ") != networkRules[mode] || mode != "" && v.Policy.Rules[0].Source != "network-mode" {
			t.Fatalf("want %q: rules %q", mode, names)
		}
	}
	const network = "/api/sandboxes/box/policy/network"
	do("POST", "/api/sandboxes", `{"name":"box","network":"all"}`, 400)
	do("POST", "/api/sandboxes", `{"name":"box","presets":["packages"],"network":"read"}`, 200)
	is("read")
	if r := reviewRequest(s, "POST", network, `{"mode":""}`, s.origin, "same-origin", s.host, cookie, ""); r.Code != 403 {
		t.Fatal("without CSRF:", r.Code)
	}
	do("POST", network, `{"mode":"all"}`, 400)
	for _, mode := range []string{"", "open", "read"} {
		if b := do("POST", network, `{"mode":"`+mode+`"}`, 200); !strings.Contains(b, `"onCreate":true`) {
			t.Fatal(b)
		}
		is(mode)
	}
	do("POST", "/api/sandboxes/box/start", `{}`, 200)
	is("read")
	for _, mode := range []string{"read", "open", "open", "", "", "read"} {
		do("POST", network, `{"mode":"`+mode+`"}`, 200)
		is(mode)
	}
	do("POST", "/api/sandboxes/box/policy/remove-allow", `{"rule":"`+readNetworkRuleName+`","ports":[80,443],"rules":[{"method":"HEAD","path":"/**"}]}`, 400)
	do("POST", "/api/sandboxes/box/policy/remove", `{"rule":"`+readNetworkRuleName+`"}`, 200)
	is("")
}
