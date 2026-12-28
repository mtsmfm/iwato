package app

import (
	"iwato/internal/policy"
	"slices"
	"testing"
	"time"
)

func binaryRule(name string, binaries []string, hosts ...string) policy.Rule {
	r := policy.Rule{Name: name, Binaries: policyBinaries(binaries...)}
	for _, h := range hosts {
		r.Endpoints = append(r.Endpoints, l4Endpoint(h, 443))
	}
	return r
}

// A rule comes from the approved proposal of its name, one by hand from none. An
// approved proposal whose rule is gone is listed apart.
func TestRulesLinkToTheirApprovedProposals(t *testing.T) {
	chunk := func(id, rule, status, host string, at int64) policy.Chunk {
		r := binaryRule(rule, nil, host)
		return policy.Chunk{ID: id, Status: status, RuleName: rule, ProposedRule: &r, DecidedAt: time.Unix(at, 0), Rationale: "intent of " + id}
	}
	p := policyView(1, map[string]policy.Rule{
		"allow_npm":  binaryRule("allow_npm", []string{everyProgram}, "registry.npmjs.org", "npm.pkg.github.com"),
		"allow_pypi": binaryRule("allow_pypi", []string{everyProgram}, "pypi.org"),
	})
	unlinked := linkChunks(p, []policy.Chunk{
		chunk("npm", "allow_npm", "approved", "registry.npmjs.org", 300),
		chunk("late", "allow_late", "approved", "late.example", 60),
		chunk("mise", "allow_mise", "approved", "mise.jdx.dev", 50),
		chunk("wait", "allow_pypi", "pending", "pypi.org", 0),
		chunk("no", "allow_pypi", "rejected", "pypi.org", 10),
	})
	npm, pypi := p.Rules[0], p.Rules[1]
	if c := npm.Chunk; npm.Source != "proposal" || c == nil || c.ID != requestID("npm") || c.Intent != "intent of npm" || !slices.Equal(c.Drops, []string{"npm.pkg.github.com:443"}) {
		t.Fatalf("%+v", npm)
	}
	if pypi.Source != "hand" || pypi.Chunk != nil {
		t.Fatalf("%+v", pypi)
	}
	if len(unlinked) != 2 || unlinked[0].ID != requestID("mise") || unlinked[1].ID != requestID("late") || unlinked[0].State != "approved" || unlinked[0].DecidedAt != 50 {
		t.Fatalf("unlinked: %+v", unlinked)
	}
}
