package app

import (
	"maps"
	"slices"

	"iwato/internal/policy"
)

// Builders of policy rules, for the fake backend's policies (fake_policy.go)
// and the tests.

func restEndpoint(host string, ports ...uint32) policy.Endpoint {
	return policy.Endpoint{Host: host, Port: ports[0], Ports: ports, Protocol: "rest", Enforcement: policy.EnforcementEnforce}
}

func l4Endpoint(host string, port uint32) policy.Endpoint {
	return policy.Endpoint{Host: host, Port: port, Ports: []uint32{port}}
}

func policyBinaries(paths ...string) []policy.Binary {
	out := make([]policy.Binary, len(paths))
	for i, p := range paths {
		out[i] = policy.Binary{Path: p}
	}
	return out
}

// cloneRules copies rules deeply enough to change one without the other.
func cloneRules(rules map[string]policy.Rule) map[string]policy.Rule {
	out := maps.Clone(rules)
	for k, r := range out {
		r.Binaries = slices.Clone(r.Binaries)
		r.Endpoints = slices.Clone(r.Endpoints)
		for i := range r.Endpoints {
			r.Endpoints[i].Ports = slices.Clone(r.Endpoints[i].Ports)
			r.Endpoints[i].Rules = slices.Clone(r.Endpoints[i].Rules)
			r.Endpoints[i].AllowedIPs = slices.Clone(r.Endpoints[i].AllowedIPs)
		}
		out[k] = r
	}
	return out
}
