package app

import (
	"iwato/internal/policy"
	"slices"
	"strings"
	"testing"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

func storeRule(host string) policy.Rule {
	return policy.Rule{Binaries: []policy.Binary{{Path: "/usr/bin/curl"}}, Endpoints: []policy.Endpoint{{Host: host, Port: 443, Ports: []uint32{443}}}}
}

func addRule(name, host string) []policy.MergeOperation {
	r := storeRule(host)
	r.Name = name
	return []policy.MergeOperation{{AddRule: &policy.AddRule{RuleName: name, Rule: r}}}
}

// An approval is a rule of its own for every program, one endpoint per
// approved path, marked as the advisor's.
func TestApprovedRuleSplitsPaths(t *testing.T) {
	allow := func(m, p string) policy.L7Rule { return policy.L7Rule{Allow: &policy.L7Allow{Method: m, Path: p}} }
	e := policy.Endpoint{Host: "api.github.com", Port: 443, Ports: []uint32{443}, Protocol: "rest", Enforcement: policy.EnforcementEnforce,
		Rules: []policy.L7Rule{allow("GET", "/repos/o/r/pulls"), allow("POST", "/repos/o/r/pulls"), allow("POST", "/repos/o/r/issues")}}
	l4 := policy.Endpoint{Host: "pypi.org", Port: 443}
	r := approvedRule("allow_api", policy.Rule{Binaries: []policy.Binary{{Path: "/usr/bin/gh"}}, Endpoints: []policy.Endpoint{e, l4}})
	if len(r.Binaries) != 1 || r.Binaries[0].Path != "/**" || len(r.Endpoints) != 3 {
		t.Fatalf("%+v", r)
	}
	if p := r.Endpoints[0]; p.Path != "/repos/o/r/pulls" || len(p.Rules) != 2 || !p.AdvisorProposed {
		t.Fatalf("%+v", p)
	}
	if p := r.Endpoints[1]; p.Path != "/repos/o/r/issues" || len(p.Rules) != 1 {
		t.Fatalf("%+v", p)
	}
	if p := r.Endpoints[2]; p.Path != "" || p.Host != "pypi.org" || !p.AdvisorProposed {
		t.Fatalf("%+v", p)
	}
	// A path's endpoint keeps the approved rules that can match its
	// requests: GET /api/** reaches /api/upload, POST /api/upload does not
	// widen /api/**'s endpoint beyond its own path.
	nested := approvedRule("n", policy.Rule{Endpoints: []policy.Endpoint{{Host: "api.example.com", Port: 443, Ports: []uint32{443}, Protocol: "rest", Enforcement: policy.EnforcementEnforce,
		Rules: []policy.L7Rule{allow("GET", "/api/**"), allow("POST", "/api/upload"), allow("GET", "/other")}}}})
	if len(nested.Endpoints) != 3 {
		t.Fatalf("%+v", nested)
	}
	if p := nested.Endpoints[1]; p.Path != "/api/upload" || len(p.Rules) != 2 || p.Rules[0].Allow.Method != "GET" || p.Rules[1].Allow.Method != "POST" {
		t.Fatalf("%+v", p)
	}
	if p := nested.Endpoints[2]; p.Path != "/other" || len(p.Rules) != 1 {
		t.Fatalf("%+v", p)
	}
	// Any path, or an access preset: the endpoint stays whole.
	e.Rules = append(e.Rules, allow("GET", "**"))
	if r := approvedRule("x", policy.Rule{Endpoints: []policy.Endpoint{e}}); len(r.Endpoints) != 1 || r.Endpoints[0].Path != "" {
		t.Fatalf("%+v", r)
	}
	// A websocket is enforced: audit (OpenShell's default) would let every
	// message through whatever its access says. Not with tls: skip (not
	// inspected), and a REST endpoint keeps its enforcement.
	ws := policy.Endpoint{Host: "a.example", Port: 443, Protocol: "websocket", Path: "/ws/**", Access: policy.AccessReadOnly}
	skip, restAudit := ws, e
	skip.TLS, restAudit.Enforcement = policy.TLSModeSkip, policy.EnforcementAudit
	r = approvedRule("w", policy.Rule{Endpoints: []policy.Endpoint{ws, skip, restAudit}})
	if got := []policy.EnforcementMode{r.Endpoints[0].Enforcement, r.Endpoints[1].Enforcement, r.Endpoints[2].Enforcement}; !slices.Equal(got, []policy.EnforcementMode{policy.EnforcementEnforce, policy.EnforcementUnspecified, policy.EnforcementAudit}) {
		t.Fatalf("enforcement %v", got)
	}

	// Approved paths that overlap a credential-bound endpoint with the same
	// specificity are refused; a more specific path wins and is not.
	bound := func(path, provider string) policy.Endpoint {
		x := policy.Endpoint{Host: "api.example.com", Port: 443, Ports: []uint32{443}, Protocol: "rest", Enforcement: policy.EnforcementEnforce, Path: path}
		if provider != "" {
			x.CredentialBinding = &types.NetworkCredentialBinding{Provider: provider}
		}
		return x
	}
	rules := func(a, b policy.Endpoint) map[string]policy.Rule {
		return map[string]policy.Rule{"a": {Endpoints: []policy.Endpoint{a}}, "b": {Endpoints: []policy.Endpoint{b}}}
	}
	if a := findEndpointAmbiguities(rules(bound("/a/*/c", "p"), bound("/a/b/*", ""))); len(a) != 1 || !hasConflict(a, "credential_binding.provider") {
		t.Fatal(a)
	}
	if a := findEndpointAmbiguities(rules(bound("/a/*/c", "p"), bound("/a/b/c", ""))); len(a) != 0 {
		t.Fatal(a)
	}
}

// policy.yaml keeps what OpenShell's YAML has and the two markers it does
// not author.
func TestStorePolicyRoundTrip(t *testing.T) {
	e := policy.Endpoint{Host: "api.example.com", Port: 443, Ports: []uint32{443, 8443}, Path: "/v1/**", Protocol: "rest", Enforcement: policy.EnforcementEnforce,
		Rules: []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/v1/**"}}}, DenyRules: []policy.L7DenyRule{{Method: "DELETE", Path: "/v1/**"}},
		AllowedIPs: []string{"10.0.0.0/8"}, AdvisorProposed: true, CredentialBinding: &types.NetworkCredentialBinding{Provider: "work"}}
	rules := map[string]policy.Rule{"api": {Name: "api", Binaries: []policy.Binary{{Path: "/**"}}, Endpoints: []policy.Endpoint{e}}}
	p := &policy.SandboxPolicy{Version: 1, Landlock: &v1.LandlockPolicy{Compatibility: "best_effort"}, NetworkPolicies: rules}
	b, err := encodeStorePolicy(p)
	if err != nil {
		t.Fatal(err)
	}
	back, err := decodeStoreRules(b)
	if err != nil {
		t.Fatal(err, string(b))
	}
	if rulesKey(back) != rulesKey(rules) || !back["api"].Endpoints[0].AdvisorProposed || back["api"].Endpoints[0].CredentialBinding.Provider != "work" || !strings.Contains(string(b), "landlock:") {
		t.Fatal(string(b))
	}
}

// A path-specific approved endpoint keeps what the endpoint it shadows
// allowed on its path (the most specific of those), and that endpoint's
// credential binding by default.
func TestApprovalInheritsTheShadowedEndpoint(t *testing.T) {
	allow := func(m, p string) policy.L7Rule { return policy.L7Rule{Allow: &policy.L7Allow{Method: m, Path: p}} }
	ep := func(path string, rules ...policy.L7Rule) policy.Endpoint {
		return policy.Endpoint{Host: "api.github.com", Port: 443, Ports: []uint32{443}, Protocol: "rest", Enforcement: policy.EnforcementEnforce, Path: path, Rules: rules}
	}
	broad := ep("", allow("GET", "/**"), allow("POST", "/gists"))
	broad.CredentialBinding = &types.NetworkCredentialBinding{Provider: "github"}
	repos := ep("/repos/**", allow("GET", "/repos/**"), allow("DELETE", "/repos/**"))
	repos.DenyRules = []policy.L7DenyRule{{Method: "DELETE", Path: "/repos/**"}}
	repos.CredentialBinding = &types.NetworkCredentialBinding{Provider: "github"}
	other := ep("/other/x/y/z/long", allow("GET", "/other/**"))
	rules := map[string]policy.Rule{"broad": {Endpoints: []policy.Endpoint{broad}}, "repos": {Endpoints: []policy.Endpoint{repos}}, "other": {Endpoints: []policy.Endpoint{other}}}
	proposed := policy.Rule{Endpoints: []policy.Endpoint{ep("", allow("POST", "/repos/o/r/pulls"))}}

	plan := inheritShadowed(approvedRule("pr", proposed), rules, nil)
	e := plan.Endpoints[0]
	var got []string
	for _, r := range e.Rules {
		got = append(got, r.Allow.Method+" "+r.Allow.Path)
	}
	// From /repos/** (more specific than the whole host), not from broad.
	if strings.Join(got, ",") != "POST /repos/o/r/pulls,GET /repos/**,DELETE /repos/**" || len(e.DenyRules) != 1 || e.CredentialBinding == nil || e.CredentialBinding.Provider != "github" {
		t.Fatalf("%v %+v", got, e)
	}
	if a := approvalAttach(plan, rules); len(a) != 1 || a[0].Required || a[0].Path != "/repos/o/r/pulls" || a[0].Provider != "github" {
		t.Fatalf("%+v", a)
	}
	off := false
	if e := inheritShadowed(approvedRule("pr", proposed), rules, &off).Endpoints[0]; e.CredentialBinding != nil || len(e.Rules) != 3 {
		t.Fatalf("%+v", e)
	}
	// Without a shadowed endpoint: nothing copied, no credential.
	delete(rules, "repos")
	delete(rules, "broad")
	if e := inheritShadowed(approvedRule("pr", proposed), rules, nil).Endpoints[0]; e.CredentialBinding != nil || len(e.Rules) != 1 {
		t.Fatalf("%+v", e)
	}
	// An uninspected source let everything through on the path.
	rules["l4"] = policy.Rule{Endpoints: []policy.Endpoint{{Host: "api.github.com", Port: 443}}}
	if e := inheritShadowed(approvedRule("pr", proposed), rules, nil).Endpoints[0]; len(e.Rules) != 2 || e.Rules[1].Allow.Method != "*" || e.Rules[1].Allow.Path != "/repos/o/r/pulls" {
		t.Fatalf("%+v", e)
	}
}
