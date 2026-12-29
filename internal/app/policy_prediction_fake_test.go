//go:build uitest

package app

import (
	"context"
	"encoding/json"
	"iwato/internal/policy"
	"maps"
	"slices"
	"strings"
	"testing"
)

// The fake's mise proposal for api.github.com with the GitHub provider
// attached: letting encoded slashes through, it would disagree with the
// provider's /** endpoint (a path-less endpoint becomes /** there), which the
// server refuses naming the provider's rule, in the preview too; else it goes
// through.
func TestApprovalRefusedWhereTheProviderDisagrees(t *testing.T) {
	s, d, do := providerServer(t)
	do("POST", "/api/sandboxes/dev/start", `{}`)
	if code, body := do("POST", "/api/sandboxes/dev/providers/attach", `{"provider":"github-personal"}`); code != 200 {
		t.Fatal(code, body)
	}
	slashes := slashesMiseProposal(d)
	id := `{"requestId":"` + requestID("fake-mise-gh") + `"` + digestField(s.rt, requestID("fake-mise-gh"))
	for _, op := range []string{"preview", "approve"} {
		code, body := do("POST", "/api/sandboxes/dev/proposals/"+op, id+`,"scope":{}}`)
		var resp struct {
			Error       string
			Code        string
			Ambiguities []AmbiguityView
		}
		if code != 409 || json.Unmarshal([]byte(body), &resp) != nil || len(resp.Ambiguities) != 1 || resp.Ambiguities[0].Rule != "provider_github_personal" ||
			resp.Code != "ambiguous_approve" || !slices.Equal(resp.Ambiguities[0].Diffs, []AmbiguityDiff{{"allow_encoded_slash", "", ""}}) ||
			!strings.Contains(resp.Error, "この承認はできません") {
			t.Fatal(op, code, body)
		}
	}
	*slashes = policy.Endpoint{Host: slashes.Host, Port: slashes.Port}
	id = `{"requestId":"` + requestID("fake-mise-gh") + `"` + digestField(s.rt, requestID("fake-mise-gh"))
	scope := `,"scope":{"rules":[{"method":"GET","path":"/**"}]}}`
	code, body := do("POST", "/api/sandboxes/dev/proposals/preview", id+scope)
	var preview struct{ YAML string }
	if code != 200 || json.Unmarshal([]byte(body), &preview) != nil || !strings.Contains(preview.YAML, "path: /**") || !strings.Contains(preview.YAML, "provider: github-personal") {
		t.Fatal(code, body)
	}
	if code, body := do("POST", "/api/sandboxes/dev/proposals/approve", id+scope); code != 200 {
		t.Fatal(code, body)
	}
}

// slashesMiseProposal lets encoded slashes through in the fake's mise proposal
// for api.github.com, and answers its endpoint.
func slashesMiseProposal(d *Fake) *policy.Endpoint {
	var e *policy.Endpoint
	d.refuse("dev", func(id string) {
		for _, p := range d.netd.proposals[id] {
			if p.ID == "fake-mise-gh" {
				e = &p.Rule.Endpoints[0] // shared with the fake's
			}
		}
	})
	e.Protocol, e.Enforcement, e.AllowEncodedSlash = "rest", policy.EnforcementEnforce, true
	e.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/"}}}
	return e
}

// slashesRule is a rule from before the provider, on one of its endpoints.
func slashesRule(t *testing.T, d *Fake) {
	t.Helper()
	w := newSandbox("dev")
	if _, err := d.policies(w).changePolicy(t.Context(), w, PolicyNote{Kind: "edit"}, func(p *storedPolicy) (map[string]policy.Rule, error) {
		rules := maps.Clone(p.rules)
		rules["gh"] = policy.Rule{Name: "gh", Binaries: policyBinaries("/usr/bin/gh"), Endpoints: []policy.Endpoint{{Host: "api.github.com", Port: 443, Protocol: "rest", Path: "/**",
			Enforcement: policy.EnforcementEnforce, AllowEncodedSlash: true, Rules: []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/repos/**"}}}}}}
		return rules, nil
	}); err != nil {
		t.Fatal(err)
	}
}

// Hand edits: a rule that disagrees with another's endpoint is refused.
func TestHandEditsAreCheckedForAmbiguity(t *testing.T) {
	_, d, do := providerServer(t)
	do("POST", "/api/sandboxes/dev/start", `{}`)
	slashesRule(t, d)
	code, body := do("POST", "/api/sandboxes/dev/policy/add", `{"binaries":["/usr/bin/curl"],"host":"api.github.com","ports":[443],"access":"full"}`)
	if code != 409 || !strings.Contains(body, `"code":"ambiguous_edit"`) || !strings.Contains(body, `"rule":"gh"`) {
		t.Fatal(code, body)
	}
	// Uninspected (L4) does not compete for requests.
	if code, body := do("POST", "/api/sandboxes/dev/policy/add", `{"binaries":["/usr/bin/wget"],"host":"api.github.com","ports":[8443]}`); code != 200 {
		t.Fatal(code, body)
	}
}

// Attaching a provider to a sandbox whose policy lets encoded slashes through
// to api.github.com: refused with the endpoint named; the fix takes it
// out and lets the provider on.
func TestAttachChecksAmbiguityAndFixes(t *testing.T) {
	_, d, do := providerServer(t)
	do("POST", "/api/sandboxes/dev/start", `{}`)
	slashesRule(t, d)
	code, body := do("POST", "/api/sandboxes/dev/providers/attach", `{"provider":"github-personal"}`)
	var resp struct {
		Error       string
		Ambiguities []AmbiguityView
	}
	if code != 409 || json.Unmarshal([]byte(body), &resp) != nil || len(resp.Ambiguities) != 1 {
		t.Fatal(code, body)
	}
	a := resp.Ambiguities[0]
	if a.Rule != "gh" || a.With != "provider_github_personal" || a.WithProvider.Name != "github-personal" || a.Host != "api.github.com" ||
		!slices.Equal(a.Binaries, []string{"/usr/bin/gh"}) || len(a.Allows) != 1 || a.Allows[0].Path != "/repos/**" || !strings.Contains(resp.Error, "この宛先を規則から外してください") {
		t.Fatalf("%s\n%+v", resp.Error, a)
	}
	if _, attached, _ := d.ListProviders(context.Background()); slices.Contains(attached["dev"], "github-personal") {
		t.Fatal("attached anyway")
	}
	if code, body := do("POST", "/api/sandboxes/dev/providers/fix", `{"provider":"github-personal"}`); code != 200 || !strings.Contains(body, `"fixed":[{"rule":"gh"`) {
		t.Fatal(code, body)
	}
	rules, _ := d.PolicyRules(context.Background(), newSandbox("dev"))
	if _, ok := rules["gh"]; ok {
		t.Fatal("the endpoint (the rule's only one) is still there")
	}
	if code, body := do("POST", "/api/sandboxes/dev/providers/attach", `{"provider":"github-personal"}`); code != 200 {
		t.Fatal(code, body)
	}
}
