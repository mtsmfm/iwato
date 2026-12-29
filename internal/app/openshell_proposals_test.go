package app

import (
	"context"
	"iwato/internal/policy"
	"slices"
	"strings"
	"testing"
)

// testDigest is the digest the page sends for a proposal (proposalDigest).
func testDigest(rt proposedRuleRuntime, ctx context.Context, sb Sandbox, request string) string {
	_, d, _ := rt.ProposedRule(ctx, sb, request)
	return d
}

// digestField is the digest a decision carries, as JSON to append to the
// body: the runtime's, or any well-formed one for runtimes without it.
func digestField(rt Runtime, request string) string {
	d := strings.Repeat("0", 64)
	if pr, ok := rt.(proposedRuleRuntime); ok {
		d = testDigest(pr, context.Background(), newSandbox("dev"), request)
	}
	return `,"digest":"` + d + `"`
}

// A rule without a host narrows only the host-less endpoints of a
// proposal with several hosts; uninspected endpoints are approved as
// proposed one by one.
func TestScopeHostsAndUninspected(t *testing.T) {
	rule := policy.Rule{Endpoints: []policy.Endpoint{
		{Host: "", Port: 443, AllowedIPs: []string{"10.0.0.0/8"}},
		{Host: "api.example.com", Port: 443, Protocol: "rest", Enforcement: policy.EnforcementEnforce, Rules: []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/x"}}}},
	}}
	got := ProposalScope{Rules: []ProposalRule{{Method: "POST", Path: "/**"}}}.apply(rule)
	if len(got.Endpoints) != 1 || got.Endpoints[0].Host != "" {
		t.Fatalf("a host-less rule reached another host: %+v", got.Endpoints)
	}
	// One host: rules without a host narrow it.
	single := policy.Rule{Endpoints: []policy.Endpoint{rule.Endpoints[1]}}
	if got := (ProposalScope{Rules: []ProposalRule{{Method: "POST", Path: "/**"}}}).apply(single); len(got.Endpoints) != 1 {
		t.Fatalf("%+v", got)
	}

	two := policy.Rule{Endpoints: []policy.Endpoint{{Host: "a.example", Port: 22}, {Host: "b.example", Port: 5432}}}
	got = ProposalScope{Uninspected: []int{1}}.apply(two)
	if len(got.Endpoints) != 1 || got.Endpoints[0].Host != "b.example" || got.Endpoints[0].Protocol != "" {
		t.Fatalf("%+v", got.Endpoints)
	}
	got = ProposalScope{Uninspected: []int{1}, Rules: []ProposalRule{{Method: "GET", Path: "/**", Host: "a.example"}}}.apply(two)
	if len(got.Endpoints) != 2 || got.Endpoints[0].Protocol != "rest" || got.Endpoints[1].Protocol != "" {
		t.Fatalf("%+v", got.Endpoints)
	}
	ws := policy.Rule{Endpoints: []policy.Endpoint{
		{Host: "a.example", Port: 443, Protocol: "rest", Enforcement: policy.EnforcementEnforce},
		{Host: "a.example", Port: 443, Protocol: "websocket", Path: "/ws/**", Enforcement: policy.EnforcementEnforce},
	}}
	get := []ProposalRule{{Method: "GET", Path: "/a"}}
	if got := (ProposalScope{Rules: get}).apply(ws); len(got.Endpoints) != 1 || got.Endpoints[0].Protocol != "rest" {
		t.Fatalf("a websocket endpoint left out of the approval became REST: %+v", got.Endpoints)
	}
	if got := (ProposalScope{Rules: get, Uninspected: []int{1}}).apply(ws); len(got.Endpoints) != 2 || got.Endpoints[1].Protocol != "websocket" || got.Endpoints[1].Path != "/ws/**" || len(got.Endpoints[1].Rules) != 0 {
		t.Fatalf("%+v", got.Endpoints)
	}
	if got := proposalUnshown(policy.Rule{Endpoints: ws.Endpoints[1:]}); len(got) != 0 {
		t.Fatalf("a websocket endpoint without rules is shown whole: %v", got)
	}
	withRules := ws.Endpoints[1]
	withRules.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/ws/a"}}}
	graphql := ws.Endpoints[1]
	graphql.Protocol = "graphql"
	if got := proposalUnshown(policy.Rule{Endpoints: []policy.Endpoint{withRules, graphql}}); !slices.Equal(got, []string{"protocol: websocket rules", "protocol: graphql"}) {
		t.Fatalf("%v", got)
	}
	if _, err := (&ProposalScope{Uninspected: []int{2}}).against(two); codeOf(err) != "scope_uninspected_invalid" {
		t.Fatal(err)
	}
	if err := (ProposalScope{Uninspected: []int{-1}}).Validate(); codeOf(err) != "scope_uninspected_invalid" {
		t.Fatal(err)
	}
}

// OpenShell's own proposal with a lone GET / and no samples carries a
// placeholder, not a request seen; with samples, or from the agent, it is
// one.
func TestPlaceholderRoot(t *testing.T) {
	root := restEndpoint("api.github.com", 443)
	root.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/"}}}
	chunk := func(rationale string, e policy.Endpoint) policy.Chunk {
		return policy.Chunk{Rationale: rationale, ProposedRule: &policy.Rule{Endpoints: []policy.Endpoint{e}}}
	}
	auto := "Allow mise to connect to api.github.com:443 (HTTPS)."
	if !placeholderRoot(chunk(auto, root)) {
		t.Fatal("the mise case")
	}
	if placeholderRoot(chunk("Allow mise to connect to api.github.com:443 (HTTPS) with L7 inspection. Allowed paths: GET /.", root)) {
		t.Fatal("a sampled GET /")
	}
	if placeholderRoot(chunk("mise の最新版を調べる", root)) {
		t.Fatal("the agent's /")
	}
	other := root
	other.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/repos/**"}}}
	if placeholderRoot(chunk(auto, other)) {
		t.Fatal("another path")
	}
	two := root
	two.Rules = append(slices.Clone(root.Rules), other.Rules...)
	if placeholderRoot(chunk(auto, two)) {
		t.Fatal("two rules")
	}
	p := pendingProposal("x", policy.Chunk{Binary: "/usr/local/lib/mise/mise", Rationale: auto, ProposedRule: &policy.Rule{Endpoints: []policy.Endpoint{root}}})
	if !p.Placeholder || len(p.Rules) != 0 || strings.Contains(p.Summary, "GET /") {
		t.Fatalf("%+v", p)
	}
}

// The page tells what approving as proposed allows from these: an access
// preset widens past the rules, and an inspected endpoint not set to
// enforce is audited (OpenShell's default), letting everything through.
func TestProposalEndpointsReportWhatWidens(t *testing.T) {
	c := policy.Chunk{ProposedRule: &policy.Rule{Endpoints: []policy.Endpoint{
		{Host: "a.example", Port: 443, Protocol: "rest", Access: policy.AccessFull, Enforcement: policy.EnforcementEnforce},
		{Host: "b.example", Port: 443, Protocol: "rest"},
		{Host: "c.example", Port: 22},
		{Host: "d.example", Port: 443, Protocol: "rest", Access: policy.AccessPreset(9), Enforcement: policy.EnforcementAudit},
	}}}
	var got []string
	for _, e := range proposalEndpoints(c) {
		got = append(got, e.Host+" "+e.Access+" "+e.Enforcement)
	}
	want := []string{"a.example full enforce", "b.example  audit", "c.example  ", "d.example unknown audit"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
