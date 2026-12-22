package main

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
)

// The match follows OpenShell's: host and port overlap, the provider's
// path covers the endpoint's, and the endpoint is not inspected. The
// providers' credentialed endpoints are their initial rules' bindings.
func TestCredentialConflicts(t *testing.T) {
	scopes := func(name, profile string) []credScope {
		rules, _ := providerInitialRules(profile, name)
		return boundScopes(rules, []ProviderInfo{{Name: name, Profile: profile}})
	}
	claude := scopes("claude", claudeSubscriptionProfileID)
	// An MCP server connected by its URL (mcp_servers.go).
	if _, err := registerMCPServer(MCPServer{Provider: "atl", URL: "https://mcp.atlassian.com/v2/mcp?tools=all", TokenURL: "https://auth.atlassian.com/oauth/token", ReadTools: []string{"getJiraIssue"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unregisterMCPServer("atl") })
	atl := scopes("atl", mcpProfileID("atl"))
	gh := scopes("gh", "iwato-github")
	b2 := scopes("b2", "iwato-backblaze")
	if len(claude) != 1 || claude[0].Host != "api.anthropic.com" || len(gh) != 4 || len(atl) != 2 || atl[0].Path != "/v2/mcp/**" {
		t.Fatal(claude, gh, atl)
	}
	ep := func(host string, ports []uint32, protocol string) v1.PolicyNetworkEndpoint {
		return v1.PolicyNetworkEndpoint{Host: host, Ports: ports, Protocol: protocol}
	}
	rule := func(e v1.PolicyNetworkEndpoint) map[string]v1.NetworkPolicyRule {
		return map[string]v1.NetworkPolicyRule{"r": {Name: "r", Binaries: []v1.PolicyNetworkBinary{{Path: "/usr/bin/curl"}}, Endpoints: []v1.PolicyNetworkEndpoint{e}}}
	}
	skip := ep("api.anthropic.com", []uint32{443}, "rest")
	skip.TLS = v1.NetworkTLSModeSkip
	optIn := ep("api.anthropic.com", []uint32{443}, "")
	optIn.AllowUninspectedCredentials = true
	mcpPath := ep("mcp.atlassian.com", []uint32{443}, "")
	mcpPath.Path = "/v2/mcp"
	for _, c := range []struct {
		name   string
		rules  map[string]v1.NetworkPolicyRule
		scopes []credScope
		mode   string
	}{
		{"L4 on the provider's host and port", rule(ep("api.anthropic.com", []uint32{443}, "")), claude, "L4-only"},
		{"uppercase host, several ports", rule(ep("API.anthropic.com", []uint32{80, 443}, "")), claude, "L4-only"},
		{"a wildcard host", rule(ep("*.anthropic.com", []uint32{443}, "")), claude, "L4-only"},
		{"tls: skip", rule(skip), claude, "tls: skip"},
		{"inspected", rule(ep("api.anthropic.com", []uint32{443}, "rest")), claude, ""},
		{"another port", rule(ep("api.anthropic.com", []uint32{8443}, "")), claude, ""},
		{"another host", rule(ep("anthropic.com", []uint32{443}, "")), claude, ""},
		{"explicit opt-in", rule(optIn), claude, ""},
		{"git over L4 with a GitHub provider", rule(ep("github.com", []uint32{443}, "")), gh, "L4-only"},
		// Backblaze binds host patterns (f*.backblazeb2.com): a host
		// under one is covered.
		{"L4 on one of Backblaze's download hosts", rule(ep("f004.backblazeb2.com", []uint32{443}, "")), b2, "L4-only"},
		{"L4 on Backblaze's S3 host", rule(ep("s3.us-west-004.backblazeb2.com", []uint32{443}, "")), b2, ""},
		// An MCP server's credential is bound to its path (/v2/mcp/**): a
		// host-wide endpoint is not covered (OpenShell's path_pattern_covers).
		{"Atlassian, host-wide", rule(ep("mcp.atlassian.com", []uint32{443}, "")), atl, ""},
		{"Atlassian, the MCP path", rule(mcpPath), atl, "L4-only"},
		{"a provider's own rule", map[string]v1.NetworkPolicyRule{"_provider_claude": {Endpoints: []v1.PolicyNetworkEndpoint{ep("api.anthropic.com", []uint32{443}, "")}}}, claude, ""},
	} {
		got := credentialConflicts(c.rules, c.scopes)
		if c.mode == "" && len(got) != 0 || c.mode != "" && (len(got) != 1 || got[0].Mode != c.mode || got[0].Rule == "") {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	got := credentialConflicts(rule(ep("api.anthropic.com", []uint32{443}, "")), claude)
	if !slices.Equal(got[0].Binaries, []string{"/usr/bin/curl"}) || got[0].Provider != "claude" {
		t.Fatalf("%+v", got)
	}
	if m := conflictMessage(got, true); !strings.Contains(m, "規則 r の api.anthropic.com:443 (L4-only)") || !strings.Contains(m, "規則から外して") {
		t.Fatal(m)
	}
}
