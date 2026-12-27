//go:build uitest

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOpenNetworkRoutes(t *testing.T) {
	d := NewFake()
	s := newServer(testConfig(), d, true, "127.0.0.1:29999")
	cookie, csrf := reviewLogin(t, s)
	do := func(method, path, body string) (int, string) {
		r := reviewRequest(s, method, path, body, s.origin, "same-origin", s.host, cookie, csrf)
		return r.Code, r.Body.String()
	}

	// Create a sandbox with openNetwork enabled.
	if code, body := do("POST", "/api/sandboxes", `{"name":"open-sb","presets":["packages"],"openNetwork":true}`); code != 200 {
		t.Fatal("create:", code, body)
	}
	var prop ProposalView
	if code, body := do("GET", "/api/sandboxes/open-sb/proposals", ""); code != 200 || json.Unmarshal([]byte(body), &prop) != nil || !prop.OpenNetwork {
		t.Fatalf("before start: %d %s", code, body)
	}

	// CSRF required on POST.
	if r := reviewRequest(s, "POST", "/api/sandboxes/open-sb/policy/open-network", `{"enabled":false}`, s.origin, "same-origin", s.host, cookie, ""); r.Code != 403 {
		t.Fatalf("missing CSRF: %d %s", r.Code, r.Body.String())
	}

	// Toggle before start updates Sandbox.OpenNetwork and responds with onCreate.
	if code, body := do("POST", "/api/sandboxes/open-sb/policy/open-network", `{"enabled":false}`); code != 200 || !strings.Contains(body, `"onCreate":true`) {
		t.Fatalf("disable before start: %d %s", code, body)
	}
	if code, body := do("GET", "/api/sandboxes/open-sb/proposals", ""); code != 200 || json.Unmarshal([]byte(body), &prop) != nil || prop.OpenNetwork {
		t.Fatalf("disabled before start: %d %s", code, body)
	}
	if code, body := do("POST", "/api/sandboxes/open-sb/policy/open-network", `{"enabled":true}`); code != 200 || !strings.Contains(body, `"onCreate":true`) {
		t.Fatalf("enable before start: %d %s", code, body)
	}

	// Start sandbox: iwato_open_network is created as the first rule with source "open-network".
	if code, body := do("POST", "/api/sandboxes/open-sb/start", `{}`); code != 200 {
		t.Fatalf("start: %d %s", code, body)
	}
	if code, body := do("GET", "/api/sandboxes/open-sb/proposals", ""); code != 200 || json.Unmarshal([]byte(body), &prop) != nil {
		t.Fatalf("after start: %d %s", code, body)
	}
	if !prop.OpenNetwork || prop.Policy == nil || len(prop.Policy.Rules) == 0 || prop.Policy.Rules[0].Name != openNetworkRuleName || prop.Policy.Rules[0].Source != "open-network" {
		t.Fatalf("expected %s first with source open-network: %+v", openNetworkRuleName, prop.Policy)
	}

	// Idempotent enable while already on.
	if code, body := do("POST", "/api/sandboxes/open-sb/policy/open-network", `{"enabled":true}`); code != 200 {
		t.Fatalf("idempotent enable: %d %s", code, body)
	}

	// Disable while running.
	if code, body := do("POST", "/api/sandboxes/open-sb/policy/open-network", `{"enabled":false}`); code != 200 || !strings.Contains(body, `"enabled":false`) {
		t.Fatalf("disable running: %d %s", code, body)
	}
	if code, body := do("GET", "/api/sandboxes/open-sb/proposals", ""); code != 200 || json.Unmarshal([]byte(body), &prop) != nil || prop.OpenNetwork || hasOpenNetworkPolicy(prop.Policy) {
		t.Fatalf("after disable: %d %s", code, body)
	}
	if sb, ok := s.lookupSandbox("open-sb"); !ok || sb.OpenNetwork {
		t.Fatalf("config not synced on disable: %+v", sb)
	}

	// Idempotent disable while already off.
	if code, body := do("POST", "/api/sandboxes/open-sb/policy/open-network", `{"enabled":false}`); code != 200 {
		t.Fatalf("idempotent disable: %d %s", code, body)
	}

	// Re-enable while running.
	if code, body := do("POST", "/api/sandboxes/open-sb/policy/open-network", `{"enabled":true}`); code != 200 || !strings.Contains(body, `"enabled":true`) {
		t.Fatalf("enable running: %d %s", code, body)
	}
	if sb, ok := s.lookupSandbox("open-sb"); !ok || !sb.OpenNetwork {
		t.Fatalf("config not synced on enable: %+v", sb)
	}

	// Removing iwato_open_network via policy/remove syncs Sandbox.OpenNetwork to false.
	if code, body := do("POST", "/api/sandboxes/open-sb/policy/remove", `{"rule":"iwato_open_network"}`); code != 200 {
		t.Fatalf("policy/remove: %d %s", code, body)
	}
	if sb, ok := s.lookupSandbox("open-sb"); !ok || sb.OpenNetwork {
		t.Fatalf("config not synced on policy/remove: %+v", sb)
	}
}
