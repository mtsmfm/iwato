package policy

import (
	"strings"
	"testing"
	"time"
)

// OpenShell's own example file (providers/github.yaml, v0.1.4) parses, with
// its flow-style binaries and discovery.
func TestParseOpenShellExample(t *testing.T) {
	p, err := ParseProfileYAML([]byte(`
id: github
display_name: GitHub
description: GitHub API and Git operations
category: source_control
credentials:
  - name: api_token
    description: GitHub token
    env_vars: [GITHUB_TOKEN, GH_TOKEN]
    required: true
    auth_style: bearer
    header_name: authorization
discovery:
  credentials: [api_token]
endpoints:
  - host: api.github.com
    port: 443
    protocol: rest
    access: read-only
    enforcement: enforce
  - host: github.com
    port: 443
    protocol: rest
    enforcement: enforce
    rules:
      - allow: { method: GET, path: "**" }
      - allow: { method: POST, path: "/**/git-upload-pack" }
binaries: [/usr/bin/gh, /usr/local/bin/gh, {path: /usr/bin/git}]
`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Category != "source_control" || p.Discovery[0] != "api_token" || len(p.Binaries) != 3 || p.Binaries[2].Path != "/usr/bin/git" ||
		p.Endpoints[0].Access != AccessReadOnly || p.Endpoints[1].Rules[1].Allow.Path != "/**/git-upload-pack" {
		t.Fatal(p)
	}
	// As OpenShell: no category is other, legacy seconds are durations,
	// the MCP tool shorthand is params.name, enum case does not matter.
	p, err = ParseProfileYAML([]byte(`
id: x
display_name: X
credentials:
  - name: k
    refresh: {strategy: OAuth2-Refresh-Token, refresh_before_seconds: 60, max_lifetime: "0.500s"}
    token_grant: {token_endpoint: https://t.example/token}
endpoints:
  - host: mcp.example
    protocol: mcp
    rules:
      - allow: {method: tools/call, tool: "search_*"}
`))
	if err != nil {
		t.Fatal(err)
	}
	r := p.Credentials[0].Refresh
	if p.Category != "other" || r.Strategy != "oauth2_refresh_token" ||
		r.RefreshBefore != time.Minute || r.MaxLifetime != 500*time.Millisecond ||
		!p.Credentials[0].TokenGrant ||
		p.Endpoints[0].Rules[0].Allow.Params["name"].Glob != "search_*" {
		t.Fatal(p)
	}
}

// Typos fail loudly, at any depth; so do values OpenShell refuses.
func TestParseProfileRejects(t *testing.T) {
	base := "id: x\ndisplay_name: X\n"
	for name, c := range map[string]struct{ doc, want string }{
		"top-level typo":       {base + "binaries: [/a]\nbinary: [/b]\n", "field binary not found"},
		"credential typo":      {base + "credentials:\n  - name: k\n    env_var: [K]\n", "field env_var not found"},
		"refresh typo":         {base + "credentials:\n  - name: k\n    refresh: {strategy: static, token_uri: x}\n", "field token_uri not found"},
		"material typo":        {base + "credentials:\n  - name: k\n    refresh: {material: [{name: a, secrett: true}]}\n", "field secrett not found"},
		"endpoint typo":        {base + "endpoints:\n  - host: h\n    acess: full\n", "field acess not found"},
		"rule typo":            {base + "endpoints:\n  - host: h\n    rules:\n      - allow: {method: GET, pth: /}\n", "field pth not found"},
		"rule wrapper typo":    {base + "endpoints:\n  - host: h\n    rules:\n      - allows: {method: GET}\n", "field allows not found"},
		"binary object typo":   {base + "binaries: [{path: /a, harness: true}]\n", "field harness not found"},
		"matcher typo":         {base + "endpoints:\n  - host: h\n    rules:\n      - allow: {method: GET, query: {q: {globb: x}}}\n", "field globb not found"},
		"discovery typo":       {base + "discovery: {credential: [k]}\n", "field credential not found"},
		"unknown access":       {base + "endpoints:\n  - host: h\n    access: readonly\n", "unknown access"},
		"unknown enforcement":  {base + "endpoints:\n  - host: h\n    enforcement: enforced\n", "unknown enforcement"},
		"unknown tls":          {base + "endpoints:\n  - host: h\n    tls: on\n", "unknown tls"},
		"unknown category":     {base + "category: sourcecontrol\n", "category"},
		"unknown strategy":     {base + "credentials:\n  - name: k\n    refresh: {strategy: oauth}\n", "refresh strategy"},
		"bad duration":         {base + "credentials:\n  - name: k\n    refresh: {refresh_before: 5m}\n", "not a duration"},
		"minutes":              {base + "credentials:\n  - name: k\n    refresh: {refresh_before: 5m3s}\n", "not a duration"},
		"duration twice":       {base + "credentials:\n  - name: k\n    refresh: {refresh_before: 5s, refresh_before_seconds: 5}\n", "both set"},
		"empty rules":          {base + "endpoints:\n  - host: h\n    rules: []\n", "cannot be empty"},
		"tool and params.name": {base + "endpoints:\n  - host: h\n    rules:\n      - allow: {tool: a, params: {name: b}}\n", "not both"},
		"no id":                {"display_name: X\n", "missing field id"},
		"no display name":      {"id: x\n", "missing field display_name"},
		"no host":              {base + "endpoints:\n  - port: 443\n", "missing field host"},
		"duplicate key":        {base + "id: y\n", "already defined"},
		"two documents":        {base + "---\n" + base, "one YAML document"},
		"wrong type":           {base + "endpoints:\n  - host: h\n    port: https\n", "cannot unmarshal"},
	} {
		if _, err := ParseProfileYAML([]byte(c.doc)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
