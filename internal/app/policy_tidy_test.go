package app

import (
	"maps"
	"testing"

	"iwato/internal/policy"
)

// Only rules whose removal leaves the standard mode doing the same are marked covered.
func TestMarkTidy(t *testing.T) {
	get := func(host, method, path string) policy.Endpoint {
		return policy.Endpoint{Host: host, Port: 443, Protocol: "rest", Rules: []policy.L7Rule{{Allow: &policy.L7Allow{Method: method, Path: path}}}}
	}
	with := func(e policy.Endpoint, f func(*policy.Endpoint)) policy.Endpoint { f(&e); return e }
	docs := get("docs.example.com", "GET", "/**")
	rules := map[string]policy.Rule{}
	want := map[string]string{}
	add := func(name, tidy string, es ...policy.Endpoint) {
		rules[name], want[name] = policy.Rule{Name: name, Endpoints: es}, tidy
	}
	add("read", "covered", docs, with(get("a.example.org", "", ""), func(e *policy.Endpoint) { e.Rules, e.Access = nil, policy.AccessReadOnly }))
	add("read-same-host", "covered", get("docs.example.com", "HEAD", "/x"))
	add("sends", "other", get("api.example.net", "POST", "/x"))
	add("read-beside-sends", "other", get("api.example.net", "GET", "/**"))
	add("read-of-beside", "other", get("api.example.net", "GET", "/y"), get("only.example.io", "GET", "/**"))
	add("follows", "other", get("only.example.io", "GET", "/z"))
	add("read-in-wildcard", "other", get("x.glob.example", "GET", "/**"), get("y.glob.dev", "GET", "/**"))
	add("wildcard", "other", get("*.glob.dev", "GET", "/**"))
	add("registry", "other", get("registry.example.com", "GET", "/v2/a/b/manifests/*"))
	add("internal", "other", get("nas.lan", "GET", "/**"))
	add("address", "other", get("203.0.113.7", "GET", "/**"))
	add("port", "other", with(get("port.example.com", "GET", "/**"), func(e *policy.Endpoint) { e.Port = 8443 }))
	add("denies", "other", with(get("deny.example.com", "GET", "/**"), func(e *policy.Endpoint) { e.DenyRules = []policy.L7DenyRule{{Method: "GET", Path: "/x"}} }))
	add("token", "other", with(get("token.example.com", "GET", "/**"), func(e *policy.Endpoint) {
		e.CredentialBinding = &policy.CredentialBinding{Provider: "work"}
	}))
	add("raw", "other", policy.Endpoint{Host: "raw.example.com", Port: 443})
	add("provider_work", "", with(get("git.example.com", "GET", "/**"), func(e *policy.Endpoint) {
		e.CredentialBinding = &policy.CredentialBinding{Provider: "work"}
	}))
	add(readNetworkRuleName, "", networkModeRule(readNetworkRuleName).Endpoints...)
	add("options", "other", get("options.example.com", "OPTIONS", "/**"))
	add("added-in-the-mode", "other", get("new.example.com", "GET", "/**"))
	p := policyView(1, rules)
	p.before = maps.Clone(rules)
	delete(p.before, "added-in-the-mode")
	markTidy(p)
	got := map[string]string{}
	for _, r := range p.Rules {
		got[r.Name] = r.Tidy
	}
	if !maps.Equal(got, want) {
		for name := range want {
			if got[name] != want[name] {
				t.Errorf("%s: %q, want %q", name, got[name], want[name])
			}
		}
	}
}
