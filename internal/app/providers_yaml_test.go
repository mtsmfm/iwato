package app

import (
	"strings"
	"testing"
	"time"

	pb "github.com/ai-openshell/sdk-go/proto/openshellv1"
	sb "github.com/ai-openshell/sdk-go/proto/sandboxv1"
	"google.golang.org/protobuf/encoding/prototext"
)

// The Go constants match the YAML profiles: the token endpoints the flows
// check against and the variables the page reads.
func TestProfilesYAMLMatchConstants(t *testing.T) {
	// The page's metadata stays out of the YAML; the variables come from it.
	gh, _ := profileByID("iwato-github")
	if gh.Credentials[0].Label != "トークン" || strings.Join(gh.Credentials[0].Env, ",") != "GITHUB_TOKEN,GH_TOKEN" || strings.Contains(string(gh.yaml), "トークン") {
		t.Fatalf("%+v", gh.Credentials)
	}
	gk, _ := profileByID(grokSubscriptionProfileID)
	if gk.Credentials[0].Env[0] != grokOAuthCredentialKey || gk.proto().Credentials[0].Refresh.TokenUrl != xaiTokenURL {
		t.Fatal("the Grok constants and the YAML differ")
	}
}

// OpenShell's own example file (providers/github.yaml, v0.1.4) parses, with
// its flow-style binaries and discovery.
func TestParseOpenShellExample(t *testing.T) {
	p, err := parseProfileYAML([]byte(`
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
	if p.Category != pb.ProviderProfileCategory_PROVIDER_PROFILE_CATEGORY_SOURCE_CONTROL || p.Discovery.GetCredentials()[0] != "api_token" || len(p.Binaries) != 3 || p.Binaries[2].Path != "/usr/bin/git" ||
		p.Endpoints[0].Access != sb.NetworkAccessPreset_NETWORK_ACCESS_PRESET_READ_ONLY || p.Endpoints[1].Rules[1].Allow.Path != "/**/git-upload-pack" {
		t.Fatal(prototext.Format(p))
	}
	// As OpenShell: no category is other, legacy seconds are durations,
	// the MCP tool shorthand is params.name, enum case does not matter.
	p, err = parseProfileYAML([]byte(`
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
	if p.Category != pb.ProviderProfileCategory_PROVIDER_PROFILE_CATEGORY_OTHER || r.Strategy != pb.ProviderCredentialRefreshStrategy_PROVIDER_CREDENTIAL_REFRESH_STRATEGY_OAUTH2_REFRESH_TOKEN ||
		r.RefreshBefore.AsDuration() != time.Minute || r.MaxLifetime.AsDuration() != 500*time.Millisecond ||
		p.Credentials[0].TokenGrant.GrantType != pb.ProviderCredentialTokenGrantType_PROVIDER_CREDENTIAL_TOKEN_GRANT_TYPE_CLIENT_CREDENTIALS ||
		p.Endpoints[0].Rules[0].Allow.Params["name"].GetGlob() != "search_*" {
		t.Fatal(prototext.Format(p))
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
		if _, err := parseProfileYAML([]byte(c.doc)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestProfileDurations(t *testing.T) {
	for in, want := range map[string]time.Duration{"300s": 300 * time.Second, "0s": 0, "0.5s": 500 * time.Millisecond, "1.000000001s": time.Second + 1, "-2.5s": -2500 * time.Millisecond} {
		d, err := profileDuration("f", in, 0)
		if err != nil || d.AsDuration() != want {
			t.Errorf("%s: %v %v", in, d, err)
		}
	}
	for _, in := range []string{"5m", "s", "1.0000000001s", "1e3s", ".5s", "+1s", "1"} {
		if _, err := profileDuration("f", in, 0); err == nil {
			t.Errorf("%s accepted", in)
		}
	}
	if d, _ := profileDuration("f", "", 0); d != nil {
		t.Error("absent is not absent")
	}
}
