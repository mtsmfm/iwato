package app

import (
	"maps"
	"reflect"
	"testing"

	"iwato/internal/policy"
)

// TestPolicyStoreRoundTripAllBuiltins locks down the policy.yaml representation
// of every built-in preset, provider rule, MCP rule, advisor-proposed marker,
// and open-network rule before internal/policy switches from sdk-go aliases to
// standalone structs (ADR 0052).
func TestPolicyStoreRoundTripAllBuiltins(t *testing.T) {
	all := map[string]policy.Rule{}

	for _, p := range builtinPresets() {
		params := map[string]string{}
		for _, d := range p.Params {
			params[d.Name] = "owner/repo"
		}
		rules, err := p.expand(params)
		if err != nil {
			t.Fatalf("expand preset %s: %v", p.ID, err)
		}
		for k, r := range rules {
			all["preset_"+p.ID+"_"+k] = r
		}
	}

	for _, prof := range providerProfiles {
		provName := "prov-" + prof.ID
		rules, err := providerInitialRules(prof.ID, provName)
		if err != nil {
			t.Fatalf("providerInitialRules %s: %v", prof.ID, err)
		}
		for k, r := range rules {
			all["provider_"+prof.ID+"_"+k] = r
		}
	}

	mcp := MCPServer{
		Provider:       "atlassian-work",
		URL:            "https://mcp.atlassian.com/v2/mcp?tools=all",
		ReadTools:      []string{"get_issue", "search_issues"},
		DeniedTools:    []string{"search_issues"},
		OtherTools:     []string{"add_comment"},
		AllowedTools:   []string{"add_comment"},
		AllowedMethods: []string{"prompts/list"},
	}
	mcpPreset, err := mcp.rule()
	if err != nil {
		t.Fatalf("mcp.rule: %v", err)
	}
	mcpRules, err := mcpPreset.expand(map[string]string{"provider": mcp.Provider})
	if err != nil {
		t.Fatalf("mcpPreset.expand: %v", err)
	}
	maps.Copy(all, mcpRules)

	proposed := policy.Rule{
		Name:     "approved_custom_proposal",
		Binaries: policyBinaries("/**"),
		Endpoints: []policy.Endpoint{{
			Host:              "api.example.com",
			Port:              443,
			Ports:             []uint32{443},
			Path:              "/v1/**",
			Protocol:          "rest",
			Enforcement:       policy.EnforcementEnforce,
			AdvisorProposed:   true,
			CredentialBinding: &policy.CredentialBinding{Provider: "custom-prov"},
			Rules: []policy.L7Rule{
				{Allow: &policy.L7Allow{Method: "GET", Path: "/v1/**"}},
			},
			DenyRules: []policy.L7DenyRule{
				{Method: "DELETE", Path: "/v1/admin/**"},
			},
		}},
	}
	all[proposed.Name] = proposed
	all[openNetworkRuleName] = openNetworkRule()

	if len(all) < 20 {
		t.Fatalf("expected >= 20 combined built-in rules, got %d", len(all))
	}

	yaml1, err := encodeStorePolicy(&policy.SandboxPolicy{Version: 1, NetworkPolicies: all})
	if err != nil {
		t.Fatalf("encodeStorePolicy(1): %v", err)
	}
	decoded, err := decodeStoreRules(yaml1)
	if err != nil {
		t.Fatalf("decodeStoreRules(1): %v", err)
	}
	yaml2, err := encodeStorePolicy(&policy.SandboxPolicy{Version: 1, NetworkPolicies: decoded})
	if err != nil {
		t.Fatalf("encodeStorePolicy(2): %v", err)
	}
	if string(yaml1) != string(yaml2) {
		t.Fatalf("policy.yaml round-trip was not canonical:\n--- first ---\n%s\n--- second ---\n%s", string(yaml1), string(yaml2))
	}
	decoded2, err := decodeStoreRules(yaml2)
	if err != nil {
		t.Fatalf("decodeStoreRules(2): %v", err)
	}
	if !reflect.DeepEqual(decoded, decoded2) {
		t.Fatal("decoded rules differed after second round-trip")
	}
}
