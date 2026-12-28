package app

import (
	"iwato/internal/policy"
	"slices"
	"strings"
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

func approvedChunk(id, rule, binary string, binaries []string, host string, at int64) policy.Chunk {
	r := binaryRule(rule, binaries, host)
	return policy.Chunk{ID: id, Status: "approved", RuleName: rule, Binary: binary, ProposedRule: &r, DecidedAt: time.Unix(at, 0), Rationale: "intent of " + id}
}

// A rule comes from the approved proposals of its name whose program it
// holds; a provider's rule and one by hand from none. An approved proposal
// whose rule is gone (or holds none of its programs) is listed apart.
func TestRulesLinkToTheirApprovedProposals(t *testing.T) {
	p := policyView(&policy.Status{}, map[string]policy.Rule{
		"allow_api":       binaryRule("allow_api", []string{"/usr/bin/gh", "/usr/bin/git"}, "api.github.com"),
		"allow_npm":       binaryRule("allow_npm", []string{"/n/*/bin/node"}, "registry.npmjs.org", "npm.pkg.github.com"),
		"allow_pypi":      binaryRule("allow_pypi", []string{"/usr/bin/python3"}, "pypi.org"),
		"allow_other":     binaryRule("allow_other", []string{"/usr/bin/wget"}, "other.example"),
		"_provider_gh":    binaryRule("_provider_gh", []string{"/usr/bin/gh"}, "github.com"),
		"_provider_agent": binaryRule("_provider_agent", nil, "example.com"),
	})
	chunks := []policy.Chunk{
		approvedChunk("gh", "allow_api", "/usr/bin/gh", []string{"/usr/bin/gh"}, "api.github.com", 100),
		approvedChunk("git", "allow_api", "/usr/bin/git", []string{"/usr/bin/git"}, "api.github.com", 200),
		// Approved for a glob.
		approvedChunk("node", "allow_npm", "/n/22.11.0/bin/node", []string{"/n/*/bin/node"}, "registry.npmjs.org", 300),
		// Its rule was taken out; another's rule of its name lacks its program.
		approvedChunk("mise", "allow_mise", "/usr/bin/mise", []string{"/usr/bin/mise"}, "mise.jdx.dev", 50),
		approvedChunk("curl", "allow_other", "/usr/bin/curl", []string{"/usr/bin/curl"}, "other.example", 60),
		// A provider's rule is never a proposal's.
		approvedChunk("prov", "_provider_gh", "/usr/bin/gh", []string{"/usr/bin/gh"}, "github.com", 70),
		{ID: "wait", Status: "pending", RuleName: "allow_pypi", Binary: "/usr/bin/python3"},
		{ID: "no", Status: "rejected", RuleName: "allow_pypi", Binary: "/usr/bin/python3"},
	}
	unlinked := linkChunks(p, chunks)
	byName := map[string]PolicyRuleView{}
	var order []string
	for _, r := range p.Rules {
		byName[r.Name] = r
		order = append(order, r.Name)
	}
	if strings.Join(order, " ") != "allow_api allow_npm allow_other allow_pypi _provider_agent _provider_gh" {
		t.Fatal("the sandbox's rules first, then the providers':", order)
	}
	api := byName["allow_api"]
	if api.Source != "proposal" || len(api.Chunks) != 2 || api.Chunks[0].ID != requestID("gh") || api.Chunks[1].Binary != "/usr/bin/git" || api.Chunks[0].Intent != "intent of gh" {
		t.Fatalf("merged rule: %+v", api)
	}
	// Undoing one of two leaves the rule (git keeps it).
	if api.Chunks[0].RemovesRule {
		t.Fatalf("%+v", api.Chunks[0])
	}
	npm := byName["allow_npm"].Chunks
	if len(npm) != 1 || !npm[0].RemovesRule || !slices.Equal(npm[0].Drops, []string{"npm.pkg.github.com:443"}) || !slices.Equal(npm[0].Binaries, []string{"/n/*/bin/node"}) {
		t.Fatalf("glob rule: %+v", npm)
	}
	for _, name := range []string{"allow_pypi", "allow_other"} {
		if r := byName[name]; r.Source != "hand" || len(r.Chunks) != 0 {
			t.Fatalf("%s: %+v", name, r)
		}
	}
	for _, name := range []string{"_provider_gh", "_provider_agent"} {
		if r := byName[name]; r.Source != "provider" || len(r.Chunks) != 0 {
			t.Fatalf("%s: %+v", name, r)
		}
	}
	if len(unlinked) != 3 || unlinked[0].ID != requestID("mise") || unlinked[0].RuleExists || unlinked[1].ID != requestID("curl") || !unlinked[1].RuleExists || unlinked[2].Rule != "_provider_gh" || unlinked[0].State != "approved" || unlinked[0].DecidedAt != 50 {
		t.Fatalf("unlinked: %+v", unlinked)
	}
}

// Undoing takes out what OpenShell's UndoDraftChunk does not: the other
// programs of the approval, unless another approved proposal of the rule
// holds them.
func TestUndoPlanTakesTheApprovedPrograms(t *testing.T) {
	rule := binaryRule("r", []string{"/n/*/bin/node", "/usr/bin/curl"}, "a.example")
	node := approvedChunk("node", "r", "/n/22/bin/node", []string{"/n/*/bin/node"}, "a.example", 1)
	curl := approvedChunk("curl", "r", "/usr/bin/curl", []string{"/usr/bin/curl"}, "a.example", 2)
	left, removes := undoPlan(rule, node, []policy.Chunk{node, curl})
	if !slices.Equal(left, []string{"/n/*/bin/node"}) || removes {
		t.Fatal(left, removes)
	}
	// Another proposal approved with the same glob keeps it.
	node2 := approvedChunk("node2", "r", "/n/23/bin/node", []string{"/n/*/bin/node"}, "a.example", 3)
	if left, _ := undoPlan(rule, node, []policy.Chunk{node, curl, node2}); len(left) != 0 {
		t.Fatal(left)
	}
	// The last program: the rule goes.
	if left, removes := undoPlan(binaryRule("r", []string{"/usr/bin/curl"}, "a.example"), curl, []policy.Chunk{curl}); len(left) != 0 || !removes {
		t.Fatal(left, removes)
	}
	// A rule for any program is never removed by taking programs out.
	if _, removes := undoPlan(binaryRule("r", nil, "a.example"), curl, nil); removes {
		t.Fatal("a rule without programs went")
	}
}

// A rejected proposal approved as proposed names its program, but Iwato's
// rule for it names every program: the rule is still the proposal's, and
// undoing it takes the rule out.
func TestApprovedAfterRejectLinksToItsRule(t *testing.T) {
	rule := binaryRule("allow_x", []string{everyProgram}, "x.example")
	c := approvedChunk("late", "allow_x", "/usr/bin/curl", []string{"/usr/bin/curl"}, "x.example", 1)
	if !linked(c, map[string]policy.Rule{"allow_x": rule}) {
		t.Fatal("not linked")
	}
	left, removes := undoPlan(rule, c, []policy.Chunk{c})
	if !slices.Equal(left, []string{everyProgram}) || !removes {
		t.Fatal(left, removes)
	}
	rules, err := simulateMerge(map[string]policy.Rule{"allow_x": rule}, []policy.MergeOperation{{RemoveBinary: &policy.RemoveBinary{RuleName: "allow_x", BinaryPath: everyProgram}}})
	if _, ok := rules["allow_x"]; err != nil || ok {
		t.Fatal(err, rules)
	}
}
