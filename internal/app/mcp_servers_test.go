package app

import (
	"context"
	"slices"
	"strings"
	"testing"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

func TestMCPServerNames(t *testing.T) {
	for _, c := range []struct{ url, resource, name string }{
		{"https://mcp.linear.app/mcp", "https://mcp.linear.app/mcp", "linear"},
		{"https://bindings.mcp.cloudflare.com/mcp", "https://bindings.mcp.cloudflare.com/mcp", "bindings"},
		{"https://mcp.atlassian.com/v2/mcp?tools=all", "https://mcp.atlassian.com/v2/mcp", "atlassian"},
		{"https://board.example.workers.dev:8443/mcp/", "https://board.example.workers.dev:8443/mcp/", "board"},
		{"https://127.0.0.1:9/mcp", "https://127.0.0.1:9/mcp", "mcp"},
	} {
		resource, _, _, err := parseMCPURL(c.url)
		if err != nil || resource != c.resource || mcpNameBase(c.url) != c.name {
			t.Errorf("%s: %q %q %v", c.url, resource, mcpNameBase(c.url), err)
		}
	}
	// Nothing a shell, YAML or a path glob would read otherwise.
	for _, bad := range []string{"http://mcp.example/mcp", "https://mcp.example/a'b", "https://mcp.example/a b", "https://mcp.example/a*", "https://user@mcp.example/", "https://mcp.example/a#b", "https://mcp.example/%2e%2e/x", "https://MCP.example/"} {
		if _, _, _, err := parseMCPURL(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if mcpProfileID("board") != "iwato-mcp-board" || !strings.HasPrefix(mcpProfileID("a--b"), "iwato-mcp-a-b-") || !validProfileID(mcpProfileID("b-")) || mcpVariable("my-board") != "MCP_MY_BOARD_TOKEN" {
		t.Fatal(mcpProfileID("a--b"), mcpVariable("my-board"))
	}
	for _, c := range []struct {
		named, asked string
		ok           bool
	}{
		{"https://x.example/mcp", "https://x.example/mcp", true},
		{"https://x.example", "https://x.example/mcp", true},
		{"https://x.example/", "https://x.example/mcp", true},
		{"https://x.example/v2", "https://x.example/v2/mcp", true},
		{"https://x.example/v", "https://x.example/v2/mcp", false},
		{"https://y.example/mcp", "https://x.example/mcp", false},
		{"https://x.example/mcp/other", "https://x.example/mcp", false},
	} {
		if resourceCovers(c.named, c.asked) != c.ok {
			t.Errorf("%s covers %s: %t", c.named, c.asked, !c.ok)
		}
	}
}

// The profile: the discovered token URL, the server's host, the client's
// material; the rule: read tools only, and no tools/call without any.
func TestMCPServerProfileAndRule(t *testing.T) {
	m := MCPServer{Provider: "board", URL: "https://board.example.dev/mcp?x=1", Resource: "https://board.example.dev/mcp", TokenURL: "https://board.example.dev/token", Confidential: true,
		ReadTools: []string{"get_job", "list_jobs"}}
	p, err := registerMCPServer(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unregisterMCPServer("board") })
	pm := p.proto()
	c := pm.Credentials[0]
	var material []string
	for _, x := range c.Refresh.Material {
		material = append(material, x.Name)
	}
	if pm.Id != "iwato-mcp-board" || len(pm.Endpoints) != 0 || pm.Annotations[credentialHostsKey] != "board.example.dev:443" || c.EnvVars[0] != "MCP_BOARD_TOKEN" || c.Refresh.TokenUrl != m.TokenURL ||
		!slices.Equal(material, []string{"client_id", "refresh_token", "resource", "client_secret", "token_endpoint_auth_method"}) || !c.Refresh.Material[3].Secret {
		t.Fatalf("%v", pm)
	}
	if oauthCredentialKey(pm.Id) != "MCP_BOARD_TOKEN" || p.Guide != `claude mcp add --transport http board 'https://board.example.dev/mcp?x=1' --header 'Authorization: Bearer ${MCP_BOARD_TOKEN}'` {
		t.Fatal(p.Guide)
	}
	initial, err := providerInitialRules(pm.Id, "p")
	if err != nil || len(initial) != 2 {
		t.Fatal(initial, err)
	}
	e, b := initial["provider_p"].Endpoints, initial["provider_p_blocked"].Endpoints
	if len(e) != 1 || e[0].Host != "board.example.dev" || e[0].Port != 443 || e[0].Path != "/mcp/**" || e[0].Protocol != "mcp" || !*e[0].Mcp.AllowAllKnownMcpMethods || !*e[0].Mcp.StrictToolNames ||
		len(e[0].Rules) != 1 || e[0].Rules[0].Allow.Method != "tools/call" || !slices.Equal(e[0].Rules[0].Allow.Params["name"].Any, []string{"get_job", "list_jobs"}) {
		t.Fatalf("%+v", e)
	}
	if len(b) != 1 || b[0].Host != "board.example.dev" || b[0].Path != "/.iwato-blocked/board" || b[0].Protocol != "rest" || b[0].CredentialBinding == nil || len(b[0].DenyRules) != 1 || b[0].DenyRules[0].Method != "*" || b[0].DenyRules[0].Path != "**" {
		t.Fatalf("%+v", b)
	}
	// No read tool: the core methods one by one, tools/call not among them.
	m.ReadTools = nil
	r, err := m.rule()
	if err != nil {
		t.Fatal(err)
	}
	rules, _ := r.expand(map[string]string{"provider": "board"})
	for _, rule := range rules {
		ep := rule.Endpoints[0]
		if ep.Protocol != "mcp" {
			continue
		}
		if *ep.Mcp.AllowAllKnownMcpMethods || len(ep.Rules) != len(mcpBaseMethods) || slices.ContainsFunc(ep.Rules, func(x types.L7Rule) bool { return x.Allow.Method == "tools/call" }) {
			t.Fatalf("%+v", ep)
		}
	}
	if err := presetFitsProviders(rules); err != nil {
		t.Fatal(err)
	}
}

func TestMCPToolsSplit(t *testing.T) {
	read, other := splitTools([]mcpTool{{"b", true}, {"a", true}, {"c", false}, {"has space", true}, {"a", true}})
	if !slices.Equal(read, []string{"a", "b"}) || !slices.Equal(other, []string{"c", "has space"}) {
		t.Fatal(read, other)
	}
}

// Over the test server: initialize opens a session, notifications/
// initialized follows, tools/list is read page by page (an event stream,
// then JSON), with the session and the negotiated version.
func TestMCPTools(t *testing.T) {
	f := newFakeMCPServer(t)
	tools, err := f.oauth().Tools(context.Background(), f.srv.URL+"/mcp", "at-SECRET-1")
	if err != nil {
		t.Fatal(err)
	}
	read, other := splitTools(tools)
	if !slices.Equal(read, []string{"get_job", "list_jobs"}) || !slices.Equal(other, []string{"bad name", "create_job"}) {
		t.Fatal(read, other)
	}
	if want := []string{"initialize  ", "notifications/initialized sess-1 2025-06-18", "tools/list sess-1 2025-06-18", "tools/list sess-1 2025-06-18"}; !slices.Equal(f.mcpCalls, want) {
		t.Fatal(f.mcpCalls)
	}
	if _, err := f.oauth().Tools(context.Background(), f.srv.URL+"/mcp", "wrong"); err == nil || err.Error() != "initialize: HTTP 401" {
		t.Fatal(err)
	}
}

// A server that lists no client authentication (RFC 8414's default,
// client_secret_basic): a confidential client, whose secret goes by Basic
// authentication.
func TestMCPConfidentialClient(t *testing.T) {
	f := newFakeMCPServer(t)
	f.authMethods = []string{}
	o, ctx := f.oauth(), context.Background()
	md, err := o.Discover(ctx, f.url())
	if err != nil || md.AuthMethod != "client_secret_basic" || md.Offline || !slices.Equal(md.Scopes, []string{"jobs:read", "jobs:write"}) {
		t.Fatalf("%+v %v", md, err)
	}
	c, err := o.Register(ctx, md, "http://127.0.0.1:5555/callback", "Iwato (board)")
	if err != nil || c.Secret != "cs-SECRET-1" || c.AuthMethod != "client_secret_basic" || f.registered[0]["client_name"] != "Iwato (board)" {
		t.Fatal(c, err)
	}
	if _, err := o.Exchange(ctx, md, c, "good-code", "v", "http://127.0.0.1:5555/callback"); err != nil {
		t.Fatal(err)
	}
	if f.exchanged[0].Has("client_id") || f.exchanged[0].Has("client_secret") || !strings.HasPrefix(f.basic, "Basic ") {
		t.Fatal(f.exchanged[0], f.basic)
	}
	// An answer that names no method decides by its secret.
	for _, c := range []struct {
		asked, method string
		answer        map[string]any
	}{
		{"client_secret_basic", "none", map[string]any{"client_id": "c1"}},
		{"none", "client_secret_basic", map[string]any{"client_id": "c2", "client_secret": "cs-SECRET-2"}},
		{"client_secret_post", "client_secret_post", map[string]any{"client_id": "c3", "client_secret": "cs-SECRET-3"}},
	} {
		f.registration = c.answer
		md.AuthMethod = c.asked
		got, err := o.Register(ctx, md, "http://127.0.0.1:5555/callback", "Iwato")
		secret, _ := c.answer["client_secret"].(string)
		if err != nil || got.AuthMethod != c.method || got.Secret != secret {
			t.Fatal(c, got, err)
		}
	}
	// Neither public nor a secret: refused.
	f.authMethods = []string{"private_key_jwt"}
	if _, err := o.Discover(ctx, f.url()); err == nil {
		t.Fatal("private_key_jwt accepted")
	}
}

// A sandbox the provider was attached to before the blocked REST endpoint
// existed gets it when the tools are saved, once.
func TestProviderEndpointsAddsMissing(t *testing.T) {
	bound := &types.NetworkCredentialBinding{Provider: "board"}
	mcp := v1.PolicyNetworkEndpoint{Host: "board.example.dev", Port: 443, Path: "/mcp/**", Protocol: "mcp", Mcp: &types.McpOptions{}, CredentialBinding: bound}
	rest := v1.PolicyNetworkEndpoint{Host: "board.example.dev", Port: 443, Path: mcpRESTPath, Protocol: "rest", CredentialBinding: bound}
	want := map[string]v1.NetworkPolicyRule{"board": {Endpoints: []v1.PolicyNetworkEndpoint{mcp}}, "board_blocked": {Endpoints: []v1.PolicyNetworkEndpoint{rest}}}
	rules := map[string]v1.NetworkPolicyRule{"board": want["board"]}
	for range 2 {
		out, changed := withProviderEndpoints(rules, "board", want)
		if e := out["board_blocked"].Endpoints; !changed || len(out) != 2 || len(e) != 1 || e[0].Path != mcpRESTPath {
			t.Fatalf("%v %+v", changed, out)
		}
		rules = out
	}
	// The owner removed the MCP rule: saving does not put it back.
	if _, changed := withProviderEndpoints(map[string]v1.NetworkPolicyRule{"board_blocked": want["board_blocked"]}, "board", want); changed {
		t.Fatal("the removed rule came back")
	}
	// One the owner edited (token off, an allow added) stays as it is.
	edited := cloneRules(rules)
	x := &edited["board_blocked"].Endpoints[0]
	x.CredentialBinding, x.Rules = nil, []v1.L7Rule{{Allow: &v1.L7Allow{Method: "GET", Path: "/files/**"}}}
	if out, changed := withProviderEndpoints(edited, "board", want); !changed || len(out) != 2 || len(out["board_blocked"].Endpoints[0].Rules) != 1 {
		t.Fatalf("%v %+v", changed, out)
	}
	if out, changed := withProviderEndpoints(rules, "other", want); changed || len(out) != 2 {
		t.Fatalf("%v %+v", changed, out)
	}
}

// A file path approved on the host of an MCP server whose URL has no path
// (its endpoint is /**) takes neither the MCP rules nor the token.
func TestApprovalBesideMCPTakesNoToken(t *testing.T) {
	mcp := v1.PolicyNetworkEndpoint{Host: "board.example.dev", Port: 443, Path: "/**", Protocol: "mcp", Enforcement: v1.NetworkEnforcementModeEnforce,
		Rules: []v1.L7Rule{{Allow: &v1.L7Allow{Method: "tools/call"}}}, CredentialBinding: &types.NetworkCredentialBinding{Provider: "board"}}
	files := v1.PolicyNetworkEndpoint{Host: "board.example.dev", Port: 443, Protocol: "rest", Enforcement: v1.NetworkEnforcementModeEnforce,
		Rules: []v1.L7Rule{{Allow: &v1.L7Allow{Method: "GET", Path: "/files/**"}}}}
	plan := inheritShadowed(approvedRule("files", v1.NetworkPolicyRule{Endpoints: []v1.PolicyNetworkEndpoint{files}}),
		map[string]v1.NetworkPolicyRule{"board": {Endpoints: []v1.PolicyNetworkEndpoint{mcp}}}, nil)
	if e := plan.Endpoints; len(e) != 1 || e[0].Path != "/files/**" || len(e[0].Rules) != 1 || e[0].CredentialBinding != nil {
		t.Fatalf("%+v", e)
	}
}

// netd enforces the rules of an audit endpoint: an approval on its host adds what
// was approved only.
func TestApprovalBesideAuditEndpoint(t *testing.T) {
	audit := v1.PolicyNetworkEndpoint{Host: "x.example", Port: 443, Protocol: "rest", Enforcement: v1.NetworkEnforcementModeAudit, Access: v1.NetworkAccessPresetReadOnly}
	put := v1.PolicyNetworkEndpoint{Host: "x.example", Port: 443, Path: "/a", Protocol: "rest", Enforcement: v1.NetworkEnforcementModeEnforce,
		Rules: []v1.L7Rule{{Allow: &v1.L7Allow{Method: "PUT", Path: "/a"}}}}
	plan := inheritShadowed(approvedRule("a", v1.NetworkPolicyRule{Endpoints: []v1.PolicyNetworkEndpoint{put}}),
		map[string]v1.NetworkPolicyRule{"x": {Endpoints: []v1.PolicyNetworkEndpoint{audit}}}, nil)
	for _, r := range plan.Endpoints[0].Rules {
		if r.Allow.Method == "*" || r.Allow.Method == "DELETE" {
			t.Errorf("%+v", r.Allow)
		}
	}
}

// Two servers on one host with paths of their own fit in one sandbox.
func TestTwoMCPServersOnOneHost(t *testing.T) {
	rules := map[string]v1.NetworkPolicyRule{}
	for _, name := range []string{"a", "b"} {
		if _, err := registerMCPServer(MCPServer{Provider: name, URL: "https://mcp.example.com/" + name + "/mcp", TokenURL: "https://mcp.example.com/token"}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { unregisterMCPServer(name) })
		add, err := providerInitialRules(mcpProfileID(name), name)
		if err != nil {
			t.Fatal(err)
		}
		for k, r := range add {
			rules[k] = r
		}
	}
	if a := findEndpointAmbiguities(rules); len(rules) != 4 || len(a) != 0 {
		t.Fatal(rules, a)
	}
}
