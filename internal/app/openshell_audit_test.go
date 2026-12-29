package app

import (
	"iwato/internal/policy"
	"slices"
	"testing"
)

func TestEnforceAnAuditedEndpoint(t *testing.T) {
	audited := policy.Endpoint{Host: "api.github.com", Port: 443, Protocol: "rest", Enforcement: policy.EnforcementAudit,
		Rules: []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/"}}}}
	rules := map[string]policy.Rule{"gh": {Name: "gh", Binaries: []policy.Binary{{Path: "/usr/bin/gh"}}, Endpoints: []policy.Endpoint{audited}}}
	edit := PolicyEdit{Op: "enforce", Rule: "gh", Host: "api.github.com", Ports: []uint32{443}, Rules: []ProposalRule{{Method: "GET", Path: "/repos/o/r/**"}}}
	if err := edit.Validate(); err != nil {
		t.Fatal(err)
	}
	ops, err := edit.operations(rules, nil)
	if err != nil || len(ops) != 2 || ops[0].RemoveEndpoint == nil || ops[1].AddRule == nil {
		t.Fatal(ops, err)
	}
	e := ops[1].AddRule.Rule.Endpoints[0]
	if e.Enforcement != policy.EnforcementEnforce || len(e.Rules) != 1 || e.Rules[0].Allow.Path != "/repos/o/r/**" || ops[1].AddRule.Rule.Binaries[0].Path != "/usr/bin/gh" {
		t.Fatalf("%+v", ops[1].AddRule.Rule)
	}
	// Only an audited endpoint.
	audited.Enforcement = policy.EnforcementEnforce
	rules["gh"] = policy.Rule{Name: "gh", Endpoints: []policy.Endpoint{audited}}
	if _, err := edit.operations(rules, nil); err == nil {
		t.Fatal("enforced an enforced endpoint")
	}
	if err := (PolicyEdit{Op: "enforce", Rule: "gh", Host: "api.github.com", Ports: []uint32{443}}).Validate(); err == nil {
		t.Fatal("no rules accepted")
	}
}

func TestEndpointAllows(t *testing.T) {
	e := EndpointView{Access: "read-only", Rules: []ProposalRule{{Method: "POST", Path: "/repos/*/*/issues"}, {Method: "*", Path: "/v1/**"}}, Deny: []ProposalRule{{Method: "*", Path: "/v1/admin/**"}}}
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/anything/at/all", true},
		{"POST", "/repos/o/r/issues", true},
		{"POST", "/repos/o/r/x/issues", false},
		{"PUT", "/v1/a/b", true},
		{"PUT", "/v1/admin/x", false},
		{"GET", "/v1/admin/x", false},
		{"DELETE", "/x", false},
	} {
		if got := endpointAllows(e, c.method, c.path); got != c.want {
			t.Errorf("%s %s: %v", c.method, c.path, got)
		}
	}
	if !binaryGlobMatch("/sandbox/.local/share/claude/versions/*", "/sandbox/.local/share/claude/versions/2.1.3") || binaryGlobMatch("/usr/bin/*", "/usr/bin/x/y") {
		t.Fatal("binary glob")
	}
}

// Adding methods and paths to an endpoint with an access preset: OpenShell
// turns the preset into its rules first (expand_existing_access); the
// prediction (and the fake) does the same.
func TestAddAllowToAPresetEndpoint(t *testing.T) {
	ci := policy.Endpoint{Host: "ci.example", Port: 443, Ports: []uint32{443}, Protocol: "rest", Enforcement: policy.EnforcementEnforce, Access: policy.AccessReadOnly}
	rules := map[string]policy.Rule{"ci": {Name: "ci", Binaries: []policy.Binary{{Path: "/usr/bin/curl"}}, Endpoints: []policy.Endpoint{ci}}}
	edit := PolicyEdit{Op: "add-allow", Rule: "ci", Host: "ci.example", Ports: []uint32{443}, Rules: []ProposalRule{{Method: "POST", Path: "/api/builds"}, {Method: "GET", Path: "**"}}}
	if err := edit.Validate(); err != nil {
		t.Fatal(err)
	}
	ops, err := edit.operations(rules, nil)
	if err != nil || len(ops) != 1 || ops[0].AddAllowRules == nil {
		t.Fatal(ops, err)
	}
	after, err := simulateMerge(rules, ops)
	if err != nil {
		t.Fatal(err)
	}
	e := after["ci"].Endpoints[0]
	var got []string
	for _, r := range e.Rules {
		got = append(got, r.Allow.Method+" "+r.Allow.Path)
	}
	if e.Access != policy.AccessUnspecified || !slices.Equal(got, []string{"GET **", "HEAD **", "OPTIONS **", "POST /api/builds"}) {
		t.Fatalf("%v %q", e.Access, got)
	}
	if rules["ci"].Endpoints[0].Access != policy.AccessReadOnly {
		t.Fatal("the base changed")
	}
}
