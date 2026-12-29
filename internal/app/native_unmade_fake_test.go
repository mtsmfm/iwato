//go:build uitest

package app

import (
	"strings"
	"testing"

	"iwato/internal/policy"
)

// TestProvidersBeforeFirstStart: a sandbox taken over from OpenShell has its
// policy before it is made, and providers and their tools change it; one without
// a policy gets no part of one.
func TestProvidersBeforeFirstStart(t *testing.T) {
	s, _, do := providerServer(t)
	n, _ := newNative(t)
	s.rt = n
	w, ctx := newSandbox("dev"), t.Context()
	bound := func(provider string) (rules map[string]policy.Rule, key string) {
		t.Helper()
		rules, err := n.PolicyRules(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		without, _ := withoutProvider(rules, provider)
		if rulesKey(without) == rulesKey(rules) {
			return rules, ""
		}
		return rules, rulesKey(rules)
	}
	post := func(path, body string) {
		t.Helper()
		if code, answer := do("POST", path, body); code != 200 {
			t.Fatal(path, code, answer)
		}
	}
	m := MCPServer{Provider: "board", URL: "https://mcp.example.com/mcp", TokenURL: "https://mcp.example.com/token", ReadTools: []string{"list", "get"}}
	if _, err := registerMCPServer(m); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unregisterMCPServer("board") })
	if err := n.rec.change(func(k *kept) error {
		k.Providers["gh"] = keptProvider{Profile: githubProfileID}
		k.Providers["board"] = keptProvider{Profile: mcpProfileID("board")}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	post("/api/sandboxes/dev/providers/attach", `{"provider":"gh"}`)
	post("/api/sandboxes/dev/providers/detach", `{"provider":"gh"}`)
	if rules, _ := bound("gh"); rules != nil {
		t.Error("a policy without the first ones:", rules)
	}
	if _, err := n.EditPolicy(ctx, w, PolicyEdit{Op: "add", Host: "x.example", Ports: []uint32{443}}); err != nil {
		t.Fatal(err)
	}
	post("/api/sandboxes/dev/providers/attach", `{"provider":"gh"}`)
	if _, key := bound("gh"); key == "" {
		t.Error("attached without its rules")
	}
	post("/api/sandboxes/dev/providers/detach", `{"provider":"gh"}`)
	if _, key := bound("gh"); key != "" {
		t.Error("detached, but its rules stay")
	}
	post("/api/sandboxes/dev/providers/attach", `{"provider":"board"}`)
	if _, key := bound("board"); !strings.Contains(key, "list") {
		t.Error("the tools:", key)
	}
	post("/api/providers/board/tools", `{"tools":["get"]}`)
	if _, key := bound("board"); strings.Contains(key, "list") || !strings.Contains(key, "get") {
		t.Error("the tools stay as they were:", key)
	}
}
