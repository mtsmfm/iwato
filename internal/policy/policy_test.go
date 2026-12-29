package policy

import (
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// parsePreset reads a preset as internal/app does, without its checks.
func parsePreset(data []byte, params map[string]string) (string, map[string]Rule, error) {
	text := string(data)
	for k, v := range params {
		text = strings.ReplaceAll(text, "${"+k+"}", v)
	}
	var doc struct {
		ID              string
		NetworkPolicies map[string]struct {
			Endpoints []yamlEndpointDoc
			Binaries  []yamlBinaryDoc
		} `yaml:"network_policies"`
	}
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return "", nil, err
	}
	out := map[string]Rule{}
	for key, d := range doc.NetworkPolicies {
		r := Rule{Name: key}
		for _, b := range d.Binaries {
			r.Binaries = append(r.Binaries, Binary(b))
		}
		for _, ed := range d.Endpoints {
			ep, err := ed.toEndpoint()
			if err != nil {
				return "", nil, err
			}
			r.Endpoints = append(r.Endpoints, ep)
		}
		out[key] = r
	}
	return doc.ID, out, nil
}

func TestAllRepoPresetsAndProfilesCompile(t *testing.T) {
	combined := map[string]Rule{}

	presetFiles, err := filepath.Glob("../../presets/*.yaml")
	if err != nil || len(presetFiles) == 0 {
		t.Fatalf("glob presets/*.yaml: files=%v err=%v", presetFiles, err)
	}
	for _, path := range presetFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		id, rules, err := parsePreset(raw, map[string]string{"repo": "owner/repo"})
		if err != nil {
			t.Fatalf("parsePreset(%s): %v", path, err)
		}
		if id == "" {
			t.Fatalf("%s: empty preset id", path)
		}
		for k, r := range rules {
			combined["preset_"+id+"_"+k] = r
		}
	}

	provPresetFiles, err := filepath.Glob("../../presets/providers/*.yaml")
	if err != nil || len(provPresetFiles) == 0 {
		t.Fatalf("glob presets/providers/*.yaml: files=%v err=%v", provPresetFiles, err)
	}
	for _, path := range provPresetFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		id, rules, err := parsePreset(raw, map[string]string{"provider": "my-prov"})
		if err != nil {
			t.Fatalf("parsePreset(%s): %v", path, err)
		}
		for k, r := range rules {
			for i := range r.Endpoints {
				r.Endpoints[i].CredentialBinding = &CredentialBinding{Provider: "my-prov"}
			}
			combined["prov_"+id+"_"+k] = r
		}
	}

	profileFiles, err := filepath.Glob("../../profiles/*.yaml")
	if err != nil || len(profileFiles) == 0 {
		t.Fatalf("glob profiles/*.yaml: files=%v err=%v", profileFiles, err)
	}
	for _, path := range profileFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		prof, err := ParseProfileYAML(raw)
		if err != nil {
			t.Fatalf("ParseProfileYAML(%s): %v", path, err)
		}
		if prof.ID == "" || len(prof.Credentials) == 0 {
			t.Fatalf("%s: invalid parsed profile %+v", path, prof)
		}
	}

	snap, dropped := CompileSnapshot(combined, SnapshotOptions{Revision: 42})
	if len(dropped) > 0 {
		t.Fatalf("built-in rules the evaluator does not support: %+v", dropped)
	}
	if snap.Revision() != 42 {
		t.Fatalf("Revision=%d, want 42", snap.Revision())
	}
}

func TestNormalizeHostAndPathSecurity(t *testing.T) {
	validHosts := []struct {
		in     string
		want   string
		wantIP bool
	}{
		{"API.GitHub.com.", "api.github.com", false},
		{"input-plane.us-east-1.modal.com", "input-plane.us-east-1.modal.com", false},
		{"93.184.216.34", "93.184.216.34", true},
		{"[2606:4700:4700::1111]", "2606:4700:4700::1111", true},
	}
	for _, tc := range validHosts {
		got, isIP, _, err := NormalizeHost(tc.in)
		if err != nil || got != tc.want || isIP != tc.wantIP {
			t.Fatalf("NormalizeHost(%q) = (%q, %v, %v), want (%q, %v, nil)", tc.in, got, isIP, err, tc.want, tc.wantIP)
		}
	}

	ambiguousOrBadHosts := []string{
		"",
		"0177.0.0.1",           // octal loopback
		"0x7f.0.0.1",           // hex loopback
		"0x7f000001",           // single-integer hex loopback
		"2130706433",           // single-integer decimal loopback
		"127.1",                // 2-part shorthand loopback
		"93.184.55330",         // 3-part shorthand IPv4
		"[fe80::1%eth0]",       // IPv6 zone ID
		"api.github.com:443",   // unexpected port
		"-bad.example.com",     // leading hyphen
		"evil.com/path",        // path smuggled in host
		"evil\x00.example.com", // NUL byte
	}
	for _, bad := range ambiguousOrBadHosts {
		if got, _, _, err := NormalizeHost(bad); err == nil {
			t.Fatalf("NormalizeHost(%q) unexpectedly succeeded as %q", bad, got)
		}
	}

	for raw, want := range map[string][2]string{
		"/%73ecret":        {"/secret", "/secret"},
		"/a//b/./c":        {"/a/b/c", "/a/b/c"},
		"/v1/../admin":     {"/admin", "/admin"},
		"/v1/%2e%2e/admin": {"/admin", "/admin"},
		"/v1/..;x/admin":   {"/admin", "/admin"},
		"/a;v=1/b/":        {"/a/b/", "/a/b/"},
		"/a%3Ab%20c":       {"/a:b%20c", "/a%3Ab%20c"},
		"/@scope%2fpkg":    {"/@scope%2Fpkg", "/@scope%2Fpkg"},
		"/v1/.":            {"/v1/", "/v1/"},
	} {
		if p, w, err := CanonicalizePath(raw); err != nil || p != want[0] || w != want[1] {
			t.Errorf("CanonicalizePath(%q) = %q, %q, %v; want %q", raw, p, w, err, want)
		}
	}
	for _, bad := range []string{"", "relative/path", "*", "/../x", "/a%2f..%2fb", "/v1/%5cadmin", "/a%3Bb", "/public/..%3b/secret", "/v1/foo%00bar", "/v1/foo\nbar", "/a%zz", "/é"} {
		if p, _, err := CanonicalizePath(bad); err == nil {
			t.Errorf("CanonicalizePath(%q) = %q, want an error", bad, p)
		}
	}
}

func TestGlobMatchingHostPathAndNoBacktracking(t *testing.T) {
	if !CompileHostGlob("input-plane.*.modal.com").Match("input-plane.us-east.modal.com") {
		t.Fatal("expected single-label * to match")
	}
	if CompileHostGlob("input-plane.*.modal.com").Match("input-plane.a.b.modal.com") {
		t.Fatal("single-label * must not cross DNS dots")
	}
	if !CompileHostGlob("**.modal.com").Match("input-plane.a.b.modal.com") {
		t.Fatal("** must cross DNS dots")
	}
	rule := func(p string) (PathMatcher, error) { return CompileRuleGlob(p, '/') }
	value := func(p string) (PathMatcher, error) { return CompileRuleGlob(p, '.') }
	for _, tc := range []struct {
		compile     func(string) (PathMatcher, error)
		pattern, in string
		want        bool
	}{
		{rule, "/**/git-upload-pack", "/git-upload-pack", true},
		{rule, "/**/git-upload-pack", "/o/r.git/git-upload-pack", true},
		{rule, "/**/git-upload-pack", "/o/r.git/git-receive-pack", false},
		{rule, "/repos/*", "/repos/a", true},
		{rule, "/repos/*", "/repos/a/b", false},
		{rule, "/repos/?", "/repos//", false},
		{rule, "/a/**", "/a", false},
		{rule, "/a/**", "/a/", true},
		{rule, "/a**", "/abc", true},
		{rule, "/a**", "/a/b", false},
		{rule, "/a/**/b", "/ab", false},
		{rule, "/api/[!p]*", "/api/view", true},
		{rule, "/api/[!p]*", "/api/prompt", false},
		{CompileEndpointPath, "/v2/mcp/**", "/v2/mcp", true},
		{CompileEndpointPath, "/v2/mcp/**", "/v2/mcp/sse", true},
		{CompileEndpointPath, "/v2/mcp/**", "/v2/mcp-other", false},
		{CompileEndpointPath, "/repos/*", "/repos/a/b", true},
		{value, "prod-*", "prod-a/b", true},
		{value, "prod-*", "prod-a.b", false},
		{value, "**", "a.b", true},
	} {
		m, err := tc.compile(tc.pattern)
		if err != nil || m.Match(tc.in) != tc.want {
			t.Errorf("%q on %q: want %v (err %v)", tc.pattern, tc.in, tc.want, err)
		}
	}
	if _, err := rule("/{a,b}"); err == nil {
		t.Error("a brace pattern must not be taken literally")
	}
	// Adversarial star pattern: O(M*N) DP completes instantly without exponential backtracking.
	adv := strings.Repeat("a*", 20) + "z"
	input := strings.Repeat("a", 200) + "y"
	if m, err := CompileEndpointPath(adv); err != nil || m.Match(input) {
		t.Fatal("adversarial non-matching glob matched")
	}
}

func TestIPGuardSSRFAndIPv6Unwrapping(t *testing.T) {
	forbidden := []netip.AddrPort{
		netip.MustParseAddrPort("127.0.0.1:46464"),
		netip.MustParseAddrPort("100.90.1.2:46464"),
	}
	blocked := []string{
		"127.0.0.1",
		"127.128.0.42",
		"0.0.0.0",
		"10.0.0.1",
		"172.16.5.4",
		"192.168.1.1",
		"100.64.0.1",             // Tailscale / CGNAT
		"100.100.100.200",        // Alibaba metadata
		"169.254.169.254",        // AWS/GCP/Azure metadata
		"::1",                    // IPv6 loopback
		"::ffff:127.0.0.1",       // IPv4-mapped loopback
		"::ffff:169.254.169.254", // IPv4-mapped metadata
		"64:ff9b::10.0.0.1",      // NAT64 RFC 1918
		"64:ff9b::a9fe:a9fe",     // NAT64 metadata
		"2002:7f00:0001::1",      // 6to4 loopback (127.0.0.1)
		"2001::1",                // Teredo
		"fd7a:115c:a1e0::1",      // Tailscale ULA
		"fd00:ec2::254",          // AWS IPv6 metadata
		"fe80::1",                // IPv6 link-local
	}
	for _, s := range blocked {
		ip := netip.MustParseAddr(s)
		if IsPublicEgressIP(ip) {
			t.Fatalf("IsPublicEgressIP(%s) = true, want false", s)
		}
		if err := CheckDestinationIP(ip, 443, nil, forbidden); err == nil {
			t.Fatalf("CheckDestinationIP(%s) unexpectedly allowed", s)
		}
	}

	for _, pub := range []string{"1.1.1.1", "93.184.216.34", "2606:4700:4700::1111"} {
		ip := netip.MustParseAddr(pub)
		if !IsPublicEgressIP(ip) {
			t.Fatalf("IsPublicEgressIP(%s) = false, want true", pub)
		}
		if err := CheckDestinationIP(ip, 443, nil, forbidden); err != nil {
			t.Fatalf("CheckDestinationIP(%s) failed: %v", pub, err)
		}
	}

	// Owner-authored explicit allowed_ips permits a private host EXCEPT on Iwato's own forbidden port.
	explicit, err := ParseAllowedPrefixes([]string{"100.90.1.2/32", "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckDestinationIP(netip.MustParseAddr("100.90.1.2"), 8080, explicit, forbidden); err != nil {
		t.Fatalf("explicit tailnet port 8080 should pass: %v", err)
	}
	if err := CheckDestinationIP(netip.MustParseAddr("100.90.1.2"), 46464, explicit, forbidden); err == nil {
		t.Fatal("Iwato's own forbidden port 46464 must stay blocked even with explicit allowed_ips")
	}
	if err := CheckDestinationIP(netip.MustParseAddr("127.0.0.2"), 46464, explicit, forbidden); err == nil {
		t.Fatal("loopback Iwato port 46464 via alternate 127.0.0.2 must stay blocked")
	}
}

func TestJurisdictionMultiProtocolAndOpenNetwork(t *testing.T) {
	ghRaw, err := os.ReadFile("../../presets/providers/iwato-github.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, ghRules, err := parsePreset(ghRaw, map[string]string{"provider": "gh-main"})
	if err != nil {
		t.Fatal(err)
	}
	for k, r := range ghRules {
		for i := range r.Endpoints {
			r.Endpoints[i].CredentialBinding = &CredentialBinding{Provider: "gh-main"}
		}
		ghRules[k] = r
	}

	codexRaw, err := os.ReadFile("../../presets/providers/iwato-codex-subscription.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, codexRules, err := parsePreset(codexRaw, map[string]string{"provider": "codex-sub"})
	if err != nil {
		t.Fatal(err)
	}
	for k, r := range codexRules {
		for i := range r.Endpoints {
			r.Endpoints[i].CredentialBinding = &CredentialBinding{Provider: "codex-sub"}
		}
		codexRules[k] = r
	}

	npmRaw, err := os.ReadFile("../../presets/1-packages.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, pkgRules, err := parsePreset(npmRaw, nil)
	if err != nil {
		t.Fatal(err)
	}

	rules := map[string]Rule{
		OpenNetworkRuleName: {
			Name:     OpenNetworkRuleName,
			Binaries: []Binary{{Path: "/**"}},
			Endpoints: []Endpoint{{
				Port:  80,
				Ports: []uint32{80, 443},
				TLS:   TLSModeSkip,
			}},
		},
	}
	maps.Copy(rules, ghRules)
	maps.Copy(rules, codexRules)
	maps.Copy(rules, pkgRules)

	// Add an MCP server endpoint + a sibling REST endpoint on mcp.atlassian.com:443.
	tr := true
	rules["provider_atlassian"] = Rule{
		Name:     "provider_atlassian",
		Binaries: []Binary{{Path: "/**"}},
		Endpoints: []Endpoint{
			{
				Host:              "mcp.atlassian.com",
				Port:              443,
				Ports:             []uint32{443},
				Path:              "/v2/mcp/**",
				Protocol:          "mcp",
				Enforcement:       EnforcementEnforce,
				CredentialBinding: &CredentialBinding{Provider: "atlassian"},
				Mcp: &MCPOptions{
					Versions:                []string{"2025-03-26", "2025-11-25"},
					StrictToolNames:         &tr,
					AllowAllKnownMcpMethods: &tr,
				},
				Rules: []L7Rule{{
					Allow: &L7Allow{
						Method: "tools/call",
						Params: map[string]QueryMatcher{"name": {Any: []string{"get_issue"}}},
					},
				}},
			},
			{
				Host:        "mcp.atlassian.com",
				Port:        443,
				Ports:       []uint32{443},
				Path:        "/files/**",
				Protocol:    "rest",
				Access:      AccessReadOnly,
				Enforcement: EnforcementEnforce,
			},
		},
	}

	snap, dropped := CompileSnapshot(rules, SnapshotOptions{Revision: 7})
	if len(dropped) > 0 {
		t.Fatal(dropped)
	}

	// 1. Host-naming jurisdiction: registry.npmjs.org is named by 1-packages.yaml (read-only + advisory POSTs),
	// so PUT/POST publish MUST be denied even though iwato_open_network is enabled!
	npmPut := snap.EvaluateRequest(RequestInput{
		Host:    "registry.npmjs.org",
		Port:    443,
		Method:  "PUT",
		RawPath: "/my-malicious-package",
	})
	if npmPut.Allowed || !npmPut.HostOwned {
		t.Fatalf("named host fell through to OpenNetwork on PUT: %+v", npmPut)
	}
	// Scoped npm package with %2f and HEAD matching GET must succeed anonymously (Explicit, BoundProvider="").
	npmHead := snap.EvaluateRequest(RequestInput{
		Host:    "registry.npmjs.org",
		Port:    443,
		Method:  "HEAD",
		RawPath: "/@types%2fnode",
	})
	if !npmHead.Allowed || npmHead.CredentialMode != CredentialModeExplicit || npmHead.BoundProvider != "" {
		t.Fatalf("scoped npm HEAD failed: %+v", npmHead)
	}

	// 2. Unowned public domain under OpenNetwork: allowed with CredentialModeForbidden + NeedsHostGuardCheck,
	// while direct IP literal under OpenNetwork is denied!
	openDec := snap.EvaluateRequest(RequestInput{
		Host:    "news.ycombinator.com",
		Port:    443,
		Method:  "GET",
		RawPath: "/",
	})
	if !openDec.Allowed || openDec.HostOwned || !openDec.NeedsHostGuardCheck || openDec.CredentialMode != CredentialModeForbidden {
		t.Fatalf("unowned host under OpenNetwork: %+v", openDec)
	}
	ipDec := snap.EvaluateConnect(ConnectInput{Host: "1.1.1.1", Port: 443})
	if ipDec.Allowed {
		t.Fatalf("direct IP literal must be denied under OpenNetwork: %+v", ipDec)
	}

	// 3. GitHub: /repos GET allowed with BoundProvider="gh-main", git-receive-pack POST denied,
	// /graphql query allowed, /graphql mutation denied, nested fragment & duplicate JSON key GraphQL smuggling denied!
	ghGet := snap.EvaluateRequest(RequestInput{
		Host:    "api.github.com",
		Port:    443,
		Method:  "GET",
		RawPath: "/repos/mtsmfm/iwato",
	})
	if !ghGet.Allowed || ghGet.BoundProvider != "gh-main" {
		t.Fatalf("GitHub GET: %+v", ghGet)
	}
	ghPush := snap.EvaluateRequest(RequestInput{
		Host:    "github.com",
		Port:    443,
		Method:  "POST",
		RawPath: "/mtsmfm/iwato.git/git-receive-pack",
	})
	if ghPush.Allowed {
		t.Fatalf("unapproved git push should be denied: %+v", ghPush)
	}
	gqlHdr := http.Header{"Content-Type": []string{"application/json"}}
	gqlQuery := snap.EvaluateRequest(RequestInput{
		Host:    "api.github.com",
		Port:    443,
		Method:  "POST",
		RawPath: "/graphql",
		Headers: gqlHdr,
		Body:    []byte(`{"query":"query { viewer { login } }"}`),
	})
	if !gqlQuery.Allowed || gqlQuery.Protocol != ProtoGraphQL || gqlQuery.BoundProvider != "gh-main" {
		t.Fatalf("GitHub GraphQL query: %+v", gqlQuery)
	}
	gqlMut := snap.EvaluateRequest(RequestInput{
		Host:    "api.github.com",
		Port:    443,
		Method:  "POST",
		RawPath: "/graphql",
		Headers: gqlHdr,
		Body:    []byte(`{"query":"mutation { createIssue(input:{}) { clientMutationId } }"}`),
	})
	if gqlMut.Allowed {
		t.Fatalf("GitHub GraphQL mutation must be denied under read-only: %+v", gqlMut)
	}
	gqlDupKey := snap.EvaluateRequest(RequestInput{
		Host:    "api.github.com",
		Port:    443,
		Method:  "POST",
		RawPath: "/graphql",
		Headers: gqlHdr,
		Body:    []byte(`{"query":"mutation { deleteIssue }","query":"query { viewer { login } }"}`),
	})
	if gqlDupKey.Allowed {
		t.Fatalf("GraphQL duplicate JSON key smuggling must be denied: %+v", gqlDupKey)
	}

	// 4. Codex same-path WebSocket + HTTP POST fallback (ADR 0042):
	wsUp := snap.EvaluateRequest(RequestInput{
		Host:               "chatgpt.com",
		Port:               443,
		Method:             "GET",
		RawPath:            "/backend-api/codex/responses",
		IsWebSocketUpgrade: true,
	})
	if !wsUp.Allowed || wsUp.Protocol != ProtoWebSocket || wsUp.BoundProvider != "codex-sub" {
		t.Fatalf("Codex WS upgrade: %+v", wsUp)
	}
	wsBin := snap.EvaluateRequest(RequestInput{
		Host:             "chatgpt.com",
		Port:             443,
		Method:           "WEBSOCKET_BINARY",
		RawPath:          "/backend-api/codex/responses",
		IsWebSocketFrame: true,
	})
	if wsBin.Allowed {
		t.Fatalf("Codex WS binary frame should be denied (only WEBSOCKET_TEXT allowed): %+v", wsBin)
	}
	httpFallback := snap.EvaluateRequest(RequestInput{
		Host:    "chatgpt.com",
		Port:    443,
		Method:  "POST",
		RawPath: "/backend-api/codex/responses",
	})
	if !httpFallback.Allowed || httpFallback.Protocol != ProtoREST || httpFallback.BoundProvider != "codex-sub" {
		t.Fatalf("Codex HTTP POST fallback on same path: %+v", httpFallback)
	}

	// 5. MCP Streamable HTTP + sibling REST path (ADR 0038 / ADR 0045):
	mcpAllowed := snap.EvaluateRequest(RequestInput{
		Host:    "mcp.atlassian.com",
		Port:    443,
		Method:  "POST",
		RawPath: "/v2/mcp",
		Body:    []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_issue","arguments":{"id":"1"}}}`),
	})
	if !mcpAllowed.Allowed || mcpAllowed.Protocol != ProtoMCP || mcpAllowed.BoundProvider != "atlassian" {
		t.Fatalf("MCP allowed tool get_issue: %+v", mcpAllowed)
	}
	mcpDenied := snap.EvaluateRequest(RequestInput{
		Host:    "mcp.atlassian.com",
		Port:    443,
		Method:  "POST",
		RawPath: "/v2/mcp",
		Body:    []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_issue"}}`),
	})
	if mcpDenied.Allowed {
		t.Fatalf("MCP unapproved tool delete_issue must be denied: %+v", mcpDenied)
	}
	mcpBatchMixed := snap.EvaluateRequest(RequestInput{
		Host:    "mcp.atlassian.com",
		Port:    443,
		Method:  "POST",
		RawPath: "/v2/mcp",
		Body:    []byte(`[{"jsonrpc":"2.0","id":1,"method":"tools/list"},{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_issue"}}]`),
	})
	if mcpBatchMixed.Allowed {
		t.Fatalf("MCP batch containing a denied call must be denied: %+v", mcpBatchMixed)
	}
	mcpDupKey := snap.EvaluateRequest(RequestInput{
		Host:    "mcp.atlassian.com",
		Port:    443,
		Method:  "POST",
		RawPath: "/v2/mcp",
		Body:    []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"delete_issue"},"params":{"name":"get_issue"}}`),
	})
	if mcpDupKey.Allowed {
		t.Fatalf("MCP duplicate JSON key smuggling must be denied: %+v", mcpDupKey)
	}
	mcpSiblingREST := snap.EvaluateRequest(RequestInput{
		Host:    "mcp.atlassian.com",
		Port:    443,
		Method:  "GET",
		RawPath: "/files/diagram.png",
	})
	if !mcpSiblingREST.Allowed || mcpSiblingREST.Protocol != ProtoREST || mcpSiblingREST.BoundProvider != "" {
		t.Fatalf("sibling REST path on MCP host: %+v", mcpSiblingREST)
	}
}

func TestSlotBasedCredentialSubstitution(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")

	ghProfBytes, err := os.ReadFile("../../profiles/iwato-github.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ghProf, err := ParseProfileYAML(ghProfBytes)
	if err != nil {
		t.Fatal(err)
	}

	b2ProfBytes, err := os.ReadFile("../../profiles/iwato-backblaze.yaml")
	if err != nil {
		t.Fatal(err)
	}
	b2Prof, err := ParseProfileYAML(b2ProfBytes)
	if err != nil {
		t.Fatal(err)
	}

	comfyProfBytes, err := os.ReadFile("../../profiles/iwato-comfy-cloud.yaml")
	if err != nil {
		t.Fatal(err)
	}
	comfyProf, err := ParseProfileYAML(comfyProfBytes)
	if err != nil {
		t.Fatal(err)
	}

	ct, envMap := BuildCredentialTable(key, []Attachment{
		{
			AttachmentID: "att-gh-1",
			Provider:     "gh-personal",
			Profile:      ghProf,
			Secrets:      map[string]string{"token": "ghs_REAL_GITHUB_SECRET"},
		},
		{
			AttachmentID: "att-b2-1",
			Provider:     "b2-backup",
			Profile:      b2Prof,
			Secrets: map[string]string{
				"key_id":          "005realKeyID",
				"application_key": "K005realAppKey",
			},
		},
		{
			AttachmentID: "att-comfy-1",
			Provider:     "comfy-main",
			Profile:      comfyProf,
			Secrets:      map[string]string{"api_key": "comfy_REAL_KEY"},
		},
	})

	ghHandle := envMap["GH_TOKEN"]
	if ghHandle == "" || envMap["GITHUB_TOKEN"] != ghHandle {
		t.Fatalf("expected GH_TOKEN == GITHUB_TOKEN handle, got %v", envMap)
	}
	// Stable handle across rebuilds with same AttachmentID; rotates on new AttachmentID.
	if DeriveHandle(key, "att-gh-1", "token") != ghHandle {
		t.Fatal("DeriveHandle was not deterministic")
	}
	if DeriveHandle(key, "att-gh-rotated", "token") == ghHandle {
		t.Fatal("DeriveHandle did not rotate when AttachmentID changed")
	}

	// 1. Valid Bearer substitution on BoundProvider="gh-personal", while handle inside LLM prompt body passes through unchanged!
	hdr := http.Header{
		"Authorization": []string{"Bearer " + ghHandle},
		"X-Custom-Note": []string{ghHandle}, // undeclared header: must pass through unchanged
	}
	promptBody := []byte(`{"prompt":"Why did my token ` + ghHandle + ` appear in debug output?"}`)
	_, outBody, err := ct.SubstituteRequest(RequestDecision{
		Allowed:        true,
		CredentialMode: CredentialModeExplicit,
		BoundProvider:  "gh-personal",
	}, hdr, "", promptBody)
	if err != nil {
		t.Fatalf("valid GitHub substitution failed: %v", err)
	}
	if got := hdr.Get("Authorization"); got != "Bearer ghs_REAL_GITHUB_SECRET" {
		t.Fatalf("Authorization = %q", got)
	}
	if got := hdr.Get("X-Custom-Note"); got != ghHandle {
		t.Fatalf("undeclared header was modified: %q", got)
	}
	if string(outBody) != string(promptBody) {
		t.Fatalf("body without RequestBodyCredentialRewrite must pass through untouched: %s", string(outBody))
	}

	// 2. CredentialModeForbidden (e.g. OpenNetwork / RedirectGrant / GuardedRead) carrying a handle in Authorization MUST return ErrCredentialForbidden (403)!
	forbHdr := http.Header{"Authorization": []string{"Bearer " + ghHandle}}
	if _, _, err := ct.SubstituteRequest(RequestDecision{
		Allowed:        true,
		CredentialMode: CredentialModeForbidden,
	}, forbHdr, "", nil); !errors.Is(err, ErrCredentialForbidden) {
		t.Fatalf("expected ErrCredentialForbidden under CredentialModeForbidden, got %v", err)
	}

	// 3. Cross-provider exfiltration attempt (sending GitHub handle to comfy-main endpoint) MUST return ErrCredentialForbidden!
	crossHdr := http.Header{"Authorization": []string{"Bearer " + ghHandle}}
	if _, _, err := ct.SubstituteRequest(RequestDecision{
		Allowed:        true,
		CredentialMode: CredentialModeExplicit,
		BoundProvider:  "comfy-main",
	}, crossHdr, "", nil); !errors.Is(err, ErrCredentialForbidden) {
		t.Fatalf("expected ErrCredentialForbidden on unbound provider handle, got %v", err)
	}

	// 4. Backblaze B2 Basic auth base64("handle1:handle2") -> base64("005realKeyID:K005realAppKey")!
	rawBasic := base64.StdEncoding.EncodeToString([]byte(envMap["B2_APPLICATION_KEY_ID"] + ":" + envMap["B2_APPLICATION_KEY"]))
	b2Hdr := http.Header{"Authorization": []string{"Basic " + rawBasic}}
	if _, _, err := ct.SubstituteRequest(RequestDecision{
		Allowed:        true,
		CredentialMode: CredentialModeExplicit,
		BoundProvider:  "b2-backup",
	}, b2Hdr, "", nil); err != nil {
		t.Fatalf("Backblaze Basic substitution failed: %v", err)
	}
	wantBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte("005realKeyID:K005realAppKey"))
	if b2Hdr.Get("Authorization") != wantBasic {
		t.Fatalf("Backblaze Authorization = %q, want %q", b2Hdr.Get("Authorization"), wantBasic)
	}

	// 5. Comfy Cloud X-API-Key header + opted-in JSON body credential rewrite!
	comfyHandle := envMap["COMFY_API_KEY"]
	comfyHdr := http.Header{"X-Api-Key": []string{comfyHandle}}
	comfyBody := []byte(`{"prompt":{"1":{}},"extra_data":{"api_key_comfy_org":"` + comfyHandle + `"}}`)
	_, rewrittenBody, err := ct.SubstituteRequest(RequestDecision{
		Allowed:                      true,
		CredentialMode:               CredentialModeExplicit,
		BoundProvider:                "comfy-main",
		RequestBodyCredentialRewrite: true,
	}, comfyHdr, "", comfyBody)
	if err != nil {
		t.Fatalf("Comfy substitution failed: %v", err)
	}
	if comfyHdr.Get("X-Api-Key") != "comfy_REAL_KEY" {
		t.Fatalf("Comfy X-Api-Key = %q", comfyHdr.Get("X-Api-Key"))
	}
	if !strings.Contains(string(rewrittenBody), `"api_key_comfy_org":"comfy_REAL_KEY"`) {
		t.Fatalf("Comfy JSON body not rewritten: %s", string(rewrittenBody))
	}
}

var anyProgram = []Binary{{Path: "/**"}}

// Requests that would slip past a rule if the policy read them differently from
// the server behind it.
func TestRulesCannotBeSidestepped(t *testing.T) {
	rest := Endpoint{Host: "x.example", Port: 443, Protocol: "rest", Enforcement: EnforcementEnforce, Access: AccessFull}
	with := func(e Endpoint, f func(*Endpoint)) Endpoint { f(&e); return e }
	denyQuery := with(rest, func(e *Endpoint) {
		e.DenyRules = []L7DenyRule{{Method: "*", Path: "/**", Query: map[string]QueryMatcher{"a": {Any: []string{"bad*"}}}}}
	})
	denySecret := with(rest, func(e *Endpoint) { e.DenyRules = []L7DenyRule{{Method: "GET", Path: "/secret"}} })
	denyAll := with(rest, func(e *Endpoint) { e.DenyRules = []L7DenyRule{{Method: "*", Path: "/**"}} })
	oneLevel := with(rest, func(e *Endpoint) {
		e.Access, e.Rules = AccessUnspecified, []L7Rule{{Allow: &L7Allow{Method: "GET", Path: "/repos/*"}}}
	})
	gql := with(rest, func(e *Endpoint) { e.Protocol, e.Path, e.Access = "graphql", "/graphql", AccessReadOnly })
	gqlWide := with(gql, func(e *Endpoint) { e.Path = "/**" })
	slashREST := with(rest, func(e *Endpoint) { e.Path, e.AllowEncodedSlash = "/**", true })
	readOnly := with(rest, func(e *Endpoint) { e.Access = AccessReadOnly })
	l4 := with(rest, func(e *Endpoint) { e.Protocol, e.Access = "", AccessUnspecified })
	mcpRules := func(access AccessPreset, allow []L7Rule, deny ...L7DenyRule) Endpoint {
		return with(rest, func(e *Endpoint) {
			e.Protocol, e.Path, e.Access, e.Rules, e.DenyRules = "mcp", "/mcp/**", access, allow, deny
		})
	}
	mcpInit := mcpRules(AccessUnspecified, []L7Rule{{Allow: &L7Allow{Method: "initialize"}}})
	mcpAny := mcpRules(AccessUnspecified, []L7Rule{{Allow: &L7Allow{Method: "*"}}})
	mcpDenyAll := mcpRules(AccessFull, nil, L7DenyRule{Method: "*"})
	mcpDenyTool := mcpRules(AccessFull, nil, L7DenyRule{Params: map[string]QueryMatcher{"name": {Glob: "delete_*"}}})
	call := func(method, params string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
	}
	mcp := with(rest, func(e *Endpoint) {
		e.Protocol, e.Path, e.Access = "mcp", "/mcp", AccessUnspecified
		e.Rules = []L7Rule{{Allow: &L7Allow{Method: "tools/call", Params: map[string]QueryMatcher{"name": {Glob: "get_*"}}}}}
	})
	ws := with(rest, func(e *Endpoint) { e.Protocol = "websocket" })
	gqlDeny := with(gql, func(e *Endpoint) { e.DenyRules = []L7DenyRule{{OperationType: "query"}} })
	mcpQuery := mcpRules(AccessUnspecified, []L7Rule{{Allow: &L7Allow{Method: "*", Query: map[string]QueryMatcher{"p": {Glob: "dev"}}}}})
	mcpDenyQuery := mcpRules(AccessFull, nil, L7DenyRule{Method: "*", Query: map[string]QueryMatcher{"p": {Glob: "prod"}}})

	get := func(path, query string) RequestInput {
		return RequestInput{Method: "GET", RawPath: path, RawQuery: query}
	}
	post := func(path, query, body string) RequestInput {
		return RequestInput{Method: "POST", RawPath: path, RawQuery: query, Body: []byte(body)}
	}
	for _, tc := range []struct {
		name string
		eps  []Endpoint
		in   RequestInput
		want bool
	}{
		{"deny query: other value", []Endpoint{denyQuery}, get("/", "a=ok"), true},
		{"deny query: one of two values", []Endpoint{denyQuery}, get("/", "a=bad1&a=ok"), false},
		{"deny query: unparsable", []Endpoint{denyQuery}, get("/", "a=bad1&%zz"), false},
		{"deny GET takes HEAD", []Endpoint{denySecret}, RequestInput{Method: "HEAD", RawPath: "/secret"}, false},
		{"deny path: encoded", []Endpoint{denySecret}, get("/%73ecret", ""), false},
		{"deny path: double slash", []Endpoint{denySecret}, get("//secret", ""), false},
		{"deny path: params", []Endpoint{denySecret}, get("/secret;x", ""), false},
		{"deny path: a space", []Endpoint{with(rest, func(e *Endpoint) { e.DenyRules = []L7DenyRule{{Method: "*", Path: "/a b/日/**"}} })}, get("/a%20b/%e6%97%a5/x", ""), false},
		{"deny path: escapes", []Endpoint{with(rest, func(e *Endpoint) {
			e.DenyRules = []L7DenyRule{{Method: "*", Path: "/%73ecret%2fx"}}
			e.AllowEncodedSlash = true
		})}, get("/secret%2Fx", ""), false},
		{"endpoint path: a space", []Endpoint{with(rest, func(e *Endpoint) { e.Path = "/a b/**" })}, get("/a%20b/x", ""), true},
		{"allow * is one segment", []Endpoint{oneLevel}, get("/repos/a/b", ""), false},
		{"REST deny covers GraphQL", []Endpoint{denyAll, gql}, get("/graphql", "query=%7Ba%7D"), false},
		{"REST deny covers WebSocket", []Endpoint{denyAll, ws}, RequestInput{Method: "GET", RawPath: "/ws", IsWebSocketUpgrade: true}, false},
		{"GraphQL deny covers a WebSocket's URL", []Endpoint{ws, gqlDeny}, RequestInput{Method: "GET", RawPath: "/graphql", RawQuery: "query=%7Ba%7D", IsWebSocketUpgrade: true}, false},
		{"GraphQL deny leaves the WebSocket", []Endpoint{ws, gqlDeny}, RequestInput{Method: "GET", RawPath: "/graphql", IsWebSocketUpgrade: true}, true},
		{"GraphQL query", []Endpoint{gql}, post("/graphql", "", `{"query":"{a}","operationName":null}`), true},
		{"GraphQL key alias", []Endpoint{gql}, post("/graphql", "", `{"Query":"mutation{a}","query":"{a}"}`), false},
		{"GraphQL in URL and body", []Endpoint{gql}, post("/graphql", "query=mutation%7Ba%7D", `{"query":"{a}"}`), false},
		{"GraphQL twice in URL", []Endpoint{gql}, get("/graphql", "query=%7Ba%7D&query=%7Bb%7D"), false},
		{"MCP tool", []Endpoint{mcp}, post("/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_a"}}`), true},
		{"MCP allow query", []Endpoint{mcpQuery}, post("/mcp", "p=dev", call("tools/call", `{"name":"a"}`)), true},
		{"MCP allow query: other value", []Endpoint{mcpQuery}, post("/mcp", "p=prod", call("tools/call", `{"name":"a"}`)), false},
		{"MCP deny query: other value", []Endpoint{mcpDenyQuery}, post("/mcp", "p=dev", call("ping", "{}")), true},
		{"MCP params alias", []Endpoint{mcp}, post("/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_a","Name":"delete_a"}}`), false},
		{"named host on another port, open network", []Endpoint{readOnly}, RequestInput{Method: "GET", RawPath: "/", Port: 80}, false},
		{"L4 rule adds nothing to an inspected host", []Endpoint{readOnly, l4}, RequestInput{Method: "PUT", RawPath: "/"}, false},
		{"rules narrow access", []Endpoint{with(oneLevel, func(e *Endpoint) { e.Access = AccessFull })}, RequestInput{Method: "DELETE", RawPath: "/admin"}, false},
		{"L4 rule alone", []Endpoint{l4}, RequestInput{Method: "PUT", RawPath: "/"}, true},
		{"encoded slash does not leave MCP", []Endpoint{mcpInit, slashREST}, post("/mcp/%2F", "", call("events/stream", "{}")), false},
		{"MCP without options: core method", []Endpoint{mcpInit}, post("/mcp", "", call("resources/read", "{}")), false},
		{"MCP * allows core", []Endpoint{mcpAny}, post("/mcp", "", call("resources/read", "{}")), true},
		{"MCP * does not allow an extension", []Endpoint{mcpAny}, post("/mcp", "", call("events/stream", "{}")), false},
		{"MCP deny * takes a dotted method", []Endpoint{mcpDenyAll}, post("/mcp", "", call("admin.reset", "{}")), false},
		{"MCP deny * takes the stream", []Endpoint{mcpDenyAll}, get("/mcp", ""), false},
		{"MCP initialize without the version header", []Endpoint{mcpInit}, RequestInput{Method: "POST", RawPath: "/mcp", Headers: http.Header{}, Body: []byte(call("initialize", `{"protocolVersion":"2025-11-25"}`))}, true},
		{"MCP other call without the version header", []Endpoint{mcpAny}, RequestInput{Method: "POST", RawPath: "/mcp", Headers: http.Header{}, Body: []byte(call("ping", "{}"))}, false},
		{"GraphQL: every operation counts", []Endpoint{gql}, post("/graphql", "", `{"query":"query A{a} mutation B{b}","operationName":"A"}`), false},
		{"MCP deny tool", []Endpoint{mcpDenyTool}, post("/mcp", "", call("tools/call", `{"name":"delete_a"}`)), false},
		{"MCP deny tool leaves the stream", []Endpoint{mcpDenyTool}, get("/mcp", ""), true},
		{"GraphQL as a form", []Endpoint{gqlWide}, RequestInput{Method: "POST", RawPath: "/", Headers: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, Body: []byte(`{"query":"{a}"}`)}, false},
		{"GraphQL minified spread", []Endpoint{gql}, post("/graphql", "", `{"query":"{viewer{id}...F}fragment F on Q{id...G}fragment G on Q{a(n:-1.5e+3)}"}`), true},
		{"MCP method alias", []Endpoint{mcp}, post("/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"ping","Method":"tools/call"}`), false},
	} {
		snap, dropped := CompileSnapshot(map[string]Rule{"r": {Binaries: anyProgram, Endpoints: tc.eps}, OpenNetworkRuleName: {}}, SnapshotOptions{})
		if len(dropped) > 0 {
			t.Fatal(dropped)
		}
		tc.in.Host = "x.example"
		if tc.in.Port == 0 {
			tc.in.Port = 443
		}
		if tc.in.Headers == nil {
			tc.in.Headers = http.Header{"Content-Type": {"application/json"}, "Mcp-Protocol-Version": {"2025-11-25"}}
		}
		if got := snap.EvaluateRequest(tc.in); got.Allowed != tc.want {
			t.Errorf("%s: allowed = %v (%s), want %v", tc.name, got.Allowed, got.Reason, tc.want)
		}
	}
}

func TestCredentialHeaderForms(t *testing.T) {
	prof := &Profile{Credentials: []ProfileCredential{{Name: "token", EnvVars: []string{"T"}, AuthStyle: "bearer", HeaderName: "authorization"}}}
	basic := func(s string) string { return "Basic " + base64.StdEncoding.EncodeToString([]byte(s)) }
	dec := RequestDecision{CredentialMode: CredentialModeExplicit, BoundProvider: "gh"}
	for _, secret := range []string{"REAL", ""} {
		ct, env := BuildCredentialTable([]byte("k"), []Attachment{{AttachmentID: "a", Provider: "gh", Profile: prof, Secrets: map[string]string{"token": secret}}})
		h := env["T"]
		for in, want := range map[string]string{
			"Bearer " + h:                "Bearer REAL",
			"token " + h:                 "token REAL",
			h:                            "REAL",
			basic("x-access-token:" + h): basic("x-access-token:REAL"),
		} {
			hdr := http.Header{"Authorization": {in}}
			_, _, err := ct.SubstituteRequest(dec, hdr, "", nil)
			if secret == "" {
				if !errors.Is(err, ErrCredentialMissing) {
					t.Errorf("%q without a value: err = %v", in, err)
				}
			} else if err != nil || hdr.Get("Authorization") != want {
				t.Errorf("%q became %q (%v), want %q", in, hdr.Get("Authorization"), err, want)
			}
		}
	}
}

func TestProgramsAndBindings(t *testing.T) {
	ep := func(path, provider string) Endpoint {
		return Endpoint{Host: "x.example", Port: 443, Path: path, Protocol: "rest", Enforcement: EnforcementEnforce, Access: AccessReadOnly, CredentialBinding: &CredentialBinding{Provider: provider}}
	}
	eval := func(r Rule, path string) RequestDecision {
		snap, dropped := CompileSnapshot(map[string]Rule{"r": r}, SnapshotOptions{})
		if len(dropped) > 0 {
			t.Fatal(dropped)
		}
		return snap.EvaluateRequest(RequestInput{Host: "x.example", Port: 443, Method: "GET", RawPath: path, Binary: "/usr/bin/curl"})
	}
	if d := eval(Rule{Endpoints: []Endpoint{ep("", "p")}}, "/"); d.Allowed {
		t.Error("a rule without binaries allowed a program")
	}
	denyGet := ep("", "")
	denyGet.CredentialBinding, denyGet.DenyRules = nil, []L7DenyRule{{Method: "GET"}}
	snap, _ := CompileSnapshot(map[string]Rule{
		"any": {Binaries: anyProgram, Endpoints: []Endpoint{ep("", "p")}},
		"git": {Binaries: []Binary{{Path: "/usr/bin/git"}}, Endpoints: []Endpoint{denyGet}},
	}, SnapshotOptions{})
	for program, want := range map[string]bool{"/usr/bin/curl": true, "/usr/bin/git": false, "": false} {
		if d := snap.EvaluateRequest(RequestInput{Host: "x.example", Port: 443, Method: "GET", RawPath: "/", Binary: program}); d.Allowed != want {
			t.Errorf("a deny for git, program %q: %+v", program, d)
		}
	}
	two := Rule{Binaries: anyProgram, Endpoints: []Endpoint{ep("/**", "p1"), ep("/repos/o/**", "p2")}}
	if d := eval(two, "/repos/o/r"); d.BoundProvider != "p2" {
		t.Errorf("the more specific endpoint's provider is p2: %+v", d)
	}
	if !CompileHostGlob("[FD00::1]").Match("fd00::1") {
		t.Error("a bracketed IPv6 host does not match its address")
	}
	if d := eval(two, "/other"); d.BoundProvider != "p1" {
		t.Errorf("elsewhere it is p1: %+v", d)
	}
	two.Endpoints[0].RequestBodyCredentialRewrite = true
	if d := eval(two, "/repos/o/r"); d.RequestBodyCredentialRewrite {
		t.Error("p2's endpoint did not opt in to rewriting bodies")
	}
	same := Rule{Binaries: anyProgram, Endpoints: []Endpoint{ep("/**", "p1"), ep("/**", "p2")}}
	if d := eval(same, "/"); d.Allowed {
		t.Errorf("two providers at one specificity: %+v", d)
	}
}

func TestPrivateDestinations(t *testing.T) {
	rule := func(e Endpoint) map[string]Rule {
		e.Port = 8080
		return map[string]Rule{"r": {Binaries: anyProgram, Endpoints: []Endpoint{e}}}
	}
	for _, tc := range []struct {
		name string
		e    Endpoint
		want bool
	}{
		{"owner's rule for the address", Endpoint{Host: "192.168.1.5"}, true},
		{"approved proposal for the address", Endpoint{Host: "192.168.1.5", AdvisorProposed: true}, false},
		{"approved with allowed_ips", Endpoint{Host: "192.168.1.5", AdvisorProposed: true, AllowedIPs: []string{"192.168.0.0/16"}}, true},
	} {
		snap, dropped := CompileSnapshot(rule(tc.e), SnapshotOptions{})
		if len(dropped) > 0 {
			t.Fatal(dropped)
		}
		if d := snap.EvaluateConnect(ConnectInput{Host: "192.168.1.5", Port: 8080}); d.Allowed != tc.want {
			t.Errorf("%s: %+v", tc.name, d)
		}
	}
	owner := Endpoint{Host: "192.168.1.5", Port: 8080, Protocol: "rest", Enforcement: EnforcementEnforce, Access: AccessReadOnly}
	approved := owner
	approved.Path, approved.AdvisorProposed = "/api/**", true
	snap, _ := CompileSnapshot(map[string]Rule{"r": {Binaries: anyProgram, Endpoints: []Endpoint{owner, approved}}}, SnapshotOptions{})
	if d := snap.EvaluateRequest(RequestInput{Host: "192.168.1.5", Port: 8080, Method: "GET", RawPath: "/api/x"}); !d.Allowed {
		t.Errorf("an approval took away the owner's grant: %+v", d)
	}
	wide, lan := owner, owner
	wide.Host, lan.Host, lan.AllowedIPs = "a.example", "*.example", []string{"10.0.0.0/8"}
	snap, _ = CompileSnapshot(map[string]Rule{"r": {Binaries: anyProgram, Endpoints: []Endpoint{wide, lan}}}, SnapshotOptions{})
	granted := snap.EvaluateRequest(RequestInput{Host: "a.example", Port: 8080, Method: "GET", RawPath: "/"}).ExplicitAllowedIPs
	for ip, want := range map[string]bool{"93.184.216.34": true, "10.0.0.1": true, "192.168.0.1": false} {
		if err := CheckDestinationIP(netip.MustParseAddr(ip), 8080, granted, nil); (err == nil) != want {
			t.Errorf("a rule with allowed_ips beside one without: %s: %v", ip, err)
		}
	}
	any4 := []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}
	own := []netip.AddrPort{netip.MustParseAddrPort("127.0.0.1:46464")}
	if CheckDestinationIP(netip.MustParseAddr("0.0.0.0"), 46464, any4, own) == nil {
		t.Error("0.0.0.0 reaches Iwato's own port")
	}
	if IsPublicEgressIP(netip.MustParseAddr("64:ff9b:1:a9fe:a9:fe00:101:101")) {
		t.Error("local NAT64 can carry a private address")
	}
}

// What is not supported may cost an allow, never add one.
func TestUnsupportedPartsAreRefused(t *testing.T) {
	rest := Endpoint{Host: "x.example", Port: 443, Protocol: "rest", Enforcement: EnforcementEnforce}
	full := rest
	full.Access = AccessFull
	get := L7Rule{Allow: &L7Allow{Method: "GET"}}
	for _, tc := range []struct {
		name    string
		change  func(*Endpoint)
		blocked bool
	}{
		{"allow with fields", func(e *Endpoint) {
			e.Protocol, e.Rules = "graphql", []L7Rule{{Allow: &L7Allow{OperationType: "query", Fields: []string{"a"}}}}
		}, false},
		{"allow with a brace glob", func(e *Endpoint) { e.Rules = []L7Rule{get, {Allow: &L7Allow{Method: "GET", Path: "/{a,b}"}}} }, false},
		{"audit mode", func(e *Endpoint) { e.Enforcement, e.Rules = EnforcementAudit, []L7Rule{get} }, false},
		{"deny with a command", func(e *Endpoint) { e.Rules, e.DenyRules = []L7Rule{get}, []L7DenyRule{{Command: "rm"}} }, true},
		{"deny with an MCP method glob", func(e *Endpoint) {
			e.Protocol, e.Access, e.DenyRules = "mcp", AccessFull, []L7DenyRule{{Method: "resources/*"}}
		}, true},
		{"deny on a brace host", func(e *Endpoint) { e.Host, e.DenyRules = "{x,y}.example", []L7DenyRule{{Method: "PUT"}} }, true},
		{"allow on a brace host", func(e *Endpoint) { e.Host, e.Access = "{x,y}.example", AccessFull }, false},
		{"access beside a rule left out", func(e *Endpoint) { e.Access, e.Rules = AccessFull, []L7Rule{{Allow: &L7Allow{Command: "ls"}}} }, false},
		{"access without a protocol", func(e *Endpoint) { e.Protocol, e.Access = "", AccessReadOnly }, true},
		{"rules with tls: skip", func(e *Endpoint) { e.TLS, e.Rules = TLSModeSkip, []L7Rule{get} }, true},
		{"endpoint path with parameters", func(e *Endpoint) { e.Access, e.Path = AccessReadOnly, "/a;b/**" }, false},
		{"deny path with parameters", func(e *Endpoint) { e.Access, e.DenyRules = AccessReadOnly, []L7DenyRule{{Method: "*", Path: "/a;b"}} }, true},
		{"json-rpc", func(e *Endpoint) { e.Protocol, e.Access = "json-rpc", AccessFull }, true},
		{"hostless", func(e *Endpoint) { e.Host, e.AllowedIPs = "", []string{"10.0.0.0/8"} }, false},
		{"hostless with a deny", func(e *Endpoint) { e.Host, e.DenyRules = "", []L7DenyRule{{Method: "PUT"}} }, true},
	} {
		e := rest
		tc.change(&e)
		put := RequestInput{Host: "x.example", Port: 443, Method: "PUT", RawPath: "/"}
		snap, dropped := CompileSnapshot(map[string]Rule{"r": {Binaries: anyProgram, Endpoints: []Endpoint{e}}}, SnapshotOptions{})
		if len(dropped) != 1 || dropped[0].Blocked != tc.blocked {
			t.Errorf("%s: dropped = %+v, want one, blocked = %v", tc.name, dropped, tc.blocked)
		}
		if d := snap.EvaluateRequest(put); d.Allowed {
			t.Errorf("%s: allowed %+v", tc.name, d)
		}
		// Next to a rule that allows everything, only a refused endpoint shows.
		snap, _ = CompileSnapshot(map[string]Rule{"r": {Binaries: anyProgram, Endpoints: []Endpoint{e, full}}}, SnapshotOptions{})
		if d := snap.EvaluateRequest(put); tc.blocked == d.Allowed && e.Protocol != "graphql" {
			t.Errorf("%s: beside a rule that allows everything: allowed = %v", tc.name, d.Allowed)
		}
	}
}

// TestPathNeedsInspection: a path cannot be told from the outside.
func TestPathNeedsInspection(t *testing.T) {
	for path, want := range map[string]bool{"": false, "/**": false, "/v1/**": true} {
		snap, _ := CompileSnapshot(map[string]Rule{"r": {Binaries: []Binary{{Path: "/**"}}, Endpoints: []Endpoint{{Host: "a.example", Port: 443, Path: path, TLS: TLSModeSkip}}}}, SnapshotOptions{})
		if d := snap.EvaluateConnect(ConnectInput{Host: "a.example", Port: 443}); !d.Allowed || d.TerminateTLS != want {
			t.Errorf("%q: %+v", path, d)
		}
	}
}
