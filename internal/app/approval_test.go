package app

import (
	"cmp"
	"fmt"
	"iwato/internal/netd"
	"iwato/internal/policy"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

// asking is Native with these proposals waiting for (or refused by) the owner.
func asking(t *testing.T, chunks ...policy.Chunk) (*Native, *fakeNetd) {
	n, f := newNative(t)
	for _, c := range chunks {
		r := *c.ProposedRule
		if len(r.Binaries) == 0 {
			r.Binaries = policyBinaries("/usr/bin/curl")
		}
		f.proposals = append(f.proposals, netd.Proposal{ID: c.ID, Status: c.Status, Name: cmp.Or(c.RuleName, r.Name), CreatedAt: time.Now(), Rule: r})
	}
	return n, f
}

func TestNarrowedApprovalInspectsRequests(t *testing.T) {
	o, f := asking(t, policy.Chunk{ID: "c1", Status: "pending", Binary: "/usr/lib/git-core/git-remote-http",
		ProposedRule: &policy.Rule{Name: "git", Endpoints: []policy.Endpoint{{Host: "github.com", Port: 443}}}})
	w, ctx := newSandbox("dev"), t.Context()
	scope := &ProposalScope{Rules: []ProposalRule{{Method: "*", Path: "/owner/repo.git/**"}}}
	if change, err := o.DecideProposal(ctx, w, "approve", requestID("c1"), testDigest(o, ctx, w, requestID("c1")), scope); err != nil || change.Version != 1 {
		t.Fatal(err, change)
	}
	e := f.rules(t, o, "dev")["git"].Endpoints[0]
	if e.Protocol != "rest" || e.Enforcement != policy.EnforcementEnforce || len(e.Rules) != 1 || e.Rules[0].Allow.Path != "/owner/repo.git/**" || e.Host != "github.com" {
		t.Fatalf("%+v", e)
	}
	for _, bad := range []ProposalScope{{Rules: []ProposalRule{{Method: "TRACE", Path: "/"}}}, {Rules: []ProposalRule{{Method: "GET", Path: "a"}}}, {Rules: []ProposalRule{{Method: "GET", Path: "/a b"}}}} {
		if bad.Validate() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// An approval can open internal addresses (allowed_ips); the owner sees
// them, and narrowing the approval keeps them as proposed.
func TestProposalAllowedIPsShowAndSurviveNarrowing(t *testing.T) {
	rule := &policy.Rule{Name: "ci", Endpoints: []policy.Endpoint{
		{Host: "ci.tailnet.example", Port: 443, AllowedIPs: []string{"100.64.0.0/10"}},
		{Host: "", Port: 8080, AllowedIPs: []string{"10.0.0.0/8", "fd00::/8"}},
		{Host: "plain.example", Port: 443},
	}}
	o, f := asking(t, policy.Chunk{ID: "c1", Status: "pending", Binary: "/usr/bin/curl", ProposedRule: rule})
	w, ctx := newSandbox("dev"), t.Context()
	v, err := o.Proposals(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	p := v.Pending[0]
	want := "ci.tailnet.example:443 · 解決先 IP を 100.64.0.0/10 に限定 (内部アドレスも許可), すべてのホスト:8080 · ホストを問わず、解決先 IP が 10.0.0.0/8, fd00::/8 なら許可 (内部アドレスも), plain.example:443"
	if p.Summary != want {
		t.Errorf("summary:\n got %s\nwant %s", p.Summary, want)
	}
	if len(p.AllowedIPs) != 2 || p.AllowedIPs[0].Host != "ci.tailnet.example" || strings.Join(p.AllowedIPs[0].IPs, ",") != "100.64.0.0/10" || p.AllowedIPs[1].Host != "" || len(p.AllowedIPs[1].IPs) != 2 {
		t.Errorf("allowed IPs: %+v", p.AllowedIPs)
	}
	every := []ProposalRule{{Method: "GET", Path: "/**", Host: "ci.tailnet.example"}, {Method: "GET", Path: "/**"}, {Method: "GET", Path: "/**", Host: "plain.example"}}
	for _, scope := range []ProposalScope{{Rules: every}} {
		got := scope.apply(*rule)
		for i, e := range got.Endpoints {
			if !slices.Equal(e.AllowedIPs, rule.Endpoints[i].AllowedIPs) || e.Host != rule.Endpoints[i].Host {
				t.Errorf("%+v changed endpoint %d: %+v", scope, i, e)
			}
		}
	}
	if _, err := o.DecideProposal(ctx, w, "approve", requestID("c1"), testDigest(o, ctx, w, requestID("c1")), &ProposalScope{Rules: every}); err != nil {
		t.Fatal(err)
	}
	if got := f.rules(t, o, "dev")["ci"].Endpoints[0].AllowedIPs; strings.Join(got, ",") != "100.64.0.0/10" {
		t.Fatal("the rule lost allowed_ips:", got)
	}
}

// The common approval: reads only, on the paths seen.
func TestApprovalSetsProgramsAndReadOnlyPaths(t *testing.T) {
	bin := "/sandbox/.claude/downloads/claude-2.1.293-linux-x64"
	rule := &policy.Rule{Name: "raw", Binaries: []policy.Binary{{Path: bin}}, Endpoints: []policy.Endpoint{{Host: "raw.githubusercontent.com", Port: 443, Ports: []uint32{443}, AllowedIPs: []string{"10.0.0.0/8"},
		Rules: []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/a/b/install.sh"}}}}}}
	o, f := asking(t, policy.Chunk{ID: "c1", Status: "pending", Binary: bin, ProposedRule: rule})
	w, ctx := newSandbox("dev"), t.Context()
	v, err := o.Proposals(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	p := v.Pending[0]
	if !slices.Equal(p.Binaries, []string{bin}) || len(p.Endpoints) != 1 || p.Endpoints[0].Host != "raw.githubusercontent.com" || !slices.Equal(p.Endpoints[0].Ports, []uint32{443}) {
		t.Fatalf("pending: %+v", p)
	}
	scope := &ProposalScope{Rules: []ProposalRule{
		{Method: "GET", Path: "/a/b/install.sh"}, {Method: "HEAD", Path: "/a/b/install.sh"}, {Method: "OPTIONS", Path: "/a/b/install.sh"},
		{Method: "GET", Path: "/a/**"}, {Method: "HEAD", Path: "/a/**"}, {Method: "OPTIONS", Path: "/a/**"},
	}}
	if err := scope.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := o.DecideProposal(ctx, w, "approve", p.ID, testDigest(o, ctx, w, p.ID), scope); err != nil {
		t.Fatal(err)
	}
	// Every program (ADR 0022), one endpoint per path.
	got := f.rules(t, o, "dev")["raw"]
	if len(got.Binaries) != 1 || got.Binaries[0].Path != "/**" || len(got.Endpoints) != 2 {
		t.Fatalf("rule: %+v", got)
	}
	for i, path := range []string{"/a/b/install.sh", "/a/**"} {
		e := got.Endpoints[i]
		var rules []string
		for _, r := range e.Rules {
			rules = append(rules, r.Allow.Method+" "+r.Allow.Path)
		}
		want := "GET " + path + ",HEAD " + path + ",OPTIONS " + path
		if i == 0 {
			// The wider path's rules reach the narrower one's endpoint too.
			want += ",GET /a/**,HEAD /a/**,OPTIONS /a/**"
		}
		if e.Path != path || strings.Join(rules, ",") != want || e.Access != policy.AccessUnspecified || e.Protocol != "rest" || e.Enforcement != policy.EnforcementEnforce || strings.Join(e.AllowedIPs, ",") != "10.0.0.0/8" {
			t.Fatalf("endpoint: %v %+v", rules, e)
		}
	}

	// Nothing narrowed: as proposed.
	if got, err := (&ProposalScope{}).against(*rule); got != nil || err != nil {
		t.Fatal(got, err)
	}
}

// The credential an approval carries by default shows for a rejected
// proposal too, and its approval can go without it; an endpoint as broad as
// a bound one cannot, and says so.
func TestApprovalCredentialChoice(t *testing.T) {
	bound := policy.Endpoint{Host: "api.example.com", Port: 443, Ports: []uint32{443}, Protocol: "rest", Enforcement: policy.EnforcementEnforce, Path: "/**",
		Rules: []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/**"}}}, CredentialBinding: &types.NetworkCredentialBinding{Provider: "work"}}
	rest := func(rules ...policy.L7Rule) *policy.Rule {
		e := policy.Endpoint{Host: "api.example.com", Port: 443, Ports: []uint32{443}, Protocol: "rest", Enforcement: policy.EnforcementEnforce, Rules: rules}
		if len(rules) == 0 {
			e.Access = policy.AccessReadOnly
		}
		return &policy.Rule{Binaries: []policy.Binary{{Path: "/usr/bin/curl"}}, Endpoints: []policy.Endpoint{e}}
	}
	o, f := asking(t,
		policy.Chunk{ID: "narrow", Status: "rejected", RuleName: "narrow", Binary: "/usr/bin/curl", ProposedRule: rest(policy.L7Rule{Allow: &policy.L7Allow{Method: "POST", Path: "/x"}})},
		policy.Chunk{ID: "whole", Status: "pending", RuleName: "whole", Binary: "/usr/bin/curl", ProposedRule: rest()},
	)
	w, ctx := newSandbox("dev"), t.Context()
	if _, err := o.changePolicy(ctx, w, PolicyNote{Kind: "attach"}, func(*storedPolicy) (map[string]policy.Rule, error) {
		return map[string]policy.Rule{"provider_work": {Name: "provider_work", Binaries: policyBinaries(everyProgram), Endpoints: []policy.Endpoint{bound}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	v, err := o.Proposals(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	if a := v.Rejected[0].Attach; len(a) != 1 || a[0].Provider != "work" || a[0].Required {
		t.Fatalf("rejected: %+v", a)
	}
	if a := v.Pending[0].Attach; len(a) != 1 || a[0].Path != "/**" || !a[0].Required {
		t.Fatalf("pending: %+v", a)
	}
	off := false
	id := requestID("narrow")
	if _, err := o.DecideProposal(ctx, w, "approve", id, testDigest(o, ctx, w, id), &ProposalScope{Attach: &off}); err != nil {
		t.Fatal(err)
	}
	applied := f.rules(t, o, "dev")
	if r, ok := applied["narrow"]; !ok || r.Endpoints[0].CredentialBinding != nil {
		t.Fatalf("%+v", applied)
	}
	id = requestID("whole")
	if _, err := o.DecideProposal(ctx, w, "approve", id, testDigest(o, ctx, w, id), &ProposalScope{Attach: &off}); codeOf(err) != "approval_credential_required" {
		t.Fatal(err)
	}
}

// An approved rule allows every program (ADR 0022).
func TestApprovalAllowsEveryProgram(t *testing.T) {
	rule := func() *policy.Rule {
		return &policy.Rule{Name: "gh", Binaries: []policy.Binary{{Path: "/usr/bin/gh"}, {Path: "/**"}}, Endpoints: []policy.Endpoint{{Host: "api.github.com", Port: 443}}}
	}
	o, f := asking(t,
		policy.Chunk{ID: "c1", Status: "pending", Binary: "/usr/bin/gh", ProposedRule: rule()},
		policy.Chunk{ID: "c2", Status: "pending", Binary: "/usr/bin/gh", ProposedRule: rule()},
		policy.Chunk{ID: "c3", Status: "pending", Binary: "/usr/bin/gh", ProposedRule: &policy.Rule{Name: "one", Binaries: []policy.Binary{{Path: "/usr/bin/gh"}}}},
	)
	w, ctx := newSandbox("dev"), t.Context()
	decide := func(id string, scope *ProposalScope) error {
		_, err := o.DecideProposal(ctx, w, "approve", requestID(id), testDigest(o, ctx, w, requestID(id)), scope)
		return err
	}
	if err := decide("c1", &ProposalScope{}); err != nil {
		t.Fatal(err)
	}
	if err := decide("c2", &ProposalScope{Rules: []ProposalRule{{Method: "GET", Path: "/**"}}}); err != nil {
		t.Fatal(err)
	}
	if err := decide("c3", nil); err != nil {
		t.Fatal(err)
	}
	for name, r := range f.rules(t, o, "dev") {
		if len(r.Binaries) != 1 || r.Binaries[0].Path != "/**" {
			t.Errorf("%s: %+v", name, r.Binaries)
		}
	}
}

// What the page cannot show is never approved: more than the limits, or
// settings it does not render, as proposed or narrowed. Iwato's own port
// is refused outright.
func TestApprovalRefusesWhatThePageCannotShow(t *testing.T) {
	many := &policy.Rule{Name: "many"}
	for i := range proposalLimits.Binaries + 1 {
		many.Binaries = append(many.Binaries, policy.Binary{Path: fmt.Sprintf("/bin/p%d", i)})
	}
	many.Endpoints = []policy.Endpoint{{Host: "a.example", Port: 443}}
	var endpoints []policy.Endpoint
	var everyHost []ProposalRule
	for i := range proposalLimits.Endpoints + 1 {
		endpoints = append(endpoints, policy.Endpoint{Host: fmt.Sprintf("h%d.example", i), Port: 443})
		everyHost = append(everyHost, ProposalRule{Method: "GET", Path: "/**", Host: endpoints[i].Host})
	}
	wide := &policy.Rule{Name: "wide", Binaries: []policy.Binary{{Path: "/usr/bin/curl"}}, Endpoints: endpoints}
	// Rules count across endpoints: the limit is approvable, one more is not.
	rules := func(name string, n int) *policy.Rule {
		r := &policy.Rule{Name: name, Binaries: []policy.Binary{{Path: "/usr/bin/curl"}}}
		for e := range 4 {
			ep := policy.Endpoint{Host: fmt.Sprintf("r%d.example", e), Port: 443, Protocol: "rest"}
			for i := e; i < n; i += 4 {
				ep.Rules = append(ep.Rules, policy.L7Rule{Allow: &policy.L7Allow{Method: "GET", Path: fmt.Sprintf("/p%d", i)}})
			}
			r.Endpoints = append(r.Endpoints, ep)
		}
		return r
	}
	gql := &policy.Rule{Name: "gql", Binaries: []policy.Binary{{Path: "/usr/bin/curl"}}, Endpoints: []policy.Endpoint{{Host: "g.example", Port: 443, Protocol: "rest", GraphqlMaxBodyBytes: 1024}}}
	o, f := asking(t,
		policy.Chunk{ID: "many", RuleName: "many", Status: "pending", ProposedRule: many},
		policy.Chunk{ID: "wide", RuleName: "wide", Status: "pending", ProposedRule: wide},
		policy.Chunk{ID: "gql", RuleName: "gql", Status: "pending", ProposedRule: gql},
		policy.Chunk{ID: "rules", RuleName: "rules", Status: "pending", ProposedRule: rules("rules", proposalLimits.Rules)},
		policy.Chunk{ID: "rules1", RuleName: "rules1", Status: "pending", ProposedRule: rules("rules1", proposalLimits.Rules+1)},
	)
	w, ctx := newSandbox("dev"), t.Context()
	v, _ := o.Proposals(ctx, w)
	unshown := map[string][]string{}
	for _, p := range v.Pending {
		unshown[p.Rule] = p.Unshown
	}
	if !slices.Equal(unshown["many"], []string{"binaries > 8"}) || !slices.Equal(unshown["wide"], []string{"endpoints > 20"}) || !slices.Equal(unshown["gql"], []string{"graphql"}) || unshown["rules"] != nil || !slices.Equal(unshown["rules1"], []string{"rules > 128"}) {
		t.Fatal("unshown:", unshown)
	}
	for _, c := range []struct {
		id    string
		scope *ProposalScope
	}{{"many", nil}, {"wide", nil}, {"wide", &ProposalScope{Rules: everyHost}}, {"gql", &ProposalScope{Rules: []ProposalRule{{Method: "GET", Path: "/**"}}}}, {"rules1", nil}} {
		if _, err := o.DecideProposal(ctx, w, "approve", requestID(c.id), testDigest(o, ctx, w, requestID(c.id)), c.scope); codeOf(err) != "proposal_unshown" {
			t.Errorf("%s %+v: %v", c.id, c.scope, err)
		}
	}
	// Narrowed, the many-program one goes: the rule is for every program.
	if _, err := o.DecideProposal(ctx, w, "approve", requestID("many"), testDigest(o, ctx, w, requestID("many")), &ProposalScope{Rules: []ProposalRule{{Method: "GET", Path: "/**"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.DecideProposal(ctx, w, "approve", requestID("rules"), testDigest(o, ctx, w, requestID("rules")), nil); err != nil {
		t.Fatal("rules at the limit:", err)
	}
	// Rejecting one over a count tells the agent how to propose it again.
	for _, id := range []string{"rules1", "gql"} {
		if _, err := o.DecideProposal(ctx, w, "reject", requestID(id), testDigest(o, ctx, w, requestID(id)), nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range f.proposals {
		if hint := strings.Contains(c.Reason, "combine paths with * or **"); c.Status == "rejected" && hint != (c.ID == "rules1") {
			t.Errorf("%s: %q", c.ID, c.Reason)
		}
	}

	s := &Server{host: "127.0.0.1:17600"}
	if err := s.iwatoPortRefusal(map[string]policy.Rule{"r": {Endpoints: []policy.Endpoint{{Host: "host.docker.internal", Ports: []uint32{443, 17600}}}}}); codeOf(err) != "iwato_port" {
		t.Fatal("Iwato's port:", err)
	}
	if got := gatewayRules(map[string]policy.Rule{"a": {Endpoints: []policy.Endpoint{{Host: "HOST.wslc.internal", Port: 80}, {Host: "", Port: 80, AllowedIPs: []string{"192.168.65.0/24"}}, {Host: "example.com", Port: 443}}}}); len(got) != 2 || got[0].Gateway != "host.wslc.internal" || got[1].Gateway != "192.168.65.254" {
		t.Fatal("gateways:", got)
	}
}
