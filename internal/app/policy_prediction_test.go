package app

import (
	"iwato/internal/policy"
	"testing"
)

// An endpoint added to a rule that has it merges into it, so nothing is
// ambiguous; added as a rule of its own, it is.
func TestPredictMerge(t *testing.T) {
	enforced := restEndpoint("api.example.com", 443)
	enforced.Access = policy.AccessReadOnly
	base := map[string]policy.Rule{"api": {Name: "api", Binaries: policyBinaries("/usr/bin/curl"), Endpoints: []policy.Endpoint{enforced}}}
	slashes := restEndpoint("api.example.com", 443)
	slashes.AllowEncodedSlash = true
	slashes.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "POST", Path: "/x"}}}
	into := []policy.MergeOperation{{AddRule: &policy.AddRule{RuleName: "api", Rule: policy.Rule{Endpoints: []policy.Endpoint{slashes}}}}}
	if a, err := predictAmbiguities(base, into); err != nil || len(a) != 0 {
		t.Fatal(a, err)
	}
	merged, _ := simulateMerge(base, into)
	if e := merged["api"].Endpoints; len(e) != 1 || len(e[0].Rules) != 1 {
		t.Fatalf("%+v", e)
	}
	// A hand rule of another name for the same programs folds into the
	// rule with that host too (OpenShell's endpoint-overlap fallback) ...
	other := []policy.MergeOperation{{AddRule: &policy.AddRule{RuleName: "other", Rule: policy.Rule{Binaries: policyBinaries("/usr/bin/curl"), Endpoints: []policy.Endpoint{slashes}}}}}
	if a, _ := predictAmbiguities(base, other); len(a) != 0 {
		t.Fatal("fold:", a)
	}
	// ... for another program, OpenShell keeps it apart (the program
	// would inherit the rule's endpoints), and it is ambiguous.
	wget := []policy.MergeOperation{{AddRule: &policy.AddRule{RuleName: "other", Rule: policy.Rule{Binaries: policyBinaries("/usr/bin/wget"), Endpoints: []policy.Endpoint{slashes}}}}}
	if a, _ := predictAmbiguities(base, wget); len(a) != 1 {
		t.Fatal("kept apart:", a)
	}
	// ... but an approval (the advisor's endpoints) keeps its own name.
	slashes.AdvisorProposed = true
	if a, _ := predictAmbiguities(base, []policy.MergeOperation{{AddRule: &policy.AddRule{RuleName: "other", Rule: policy.Rule{Name: "other", Endpoints: []policy.Endpoint{slashes}}}}}); len(a) != 1 || a[0].Fields()[0] != "allow_encoded_slash" {
		t.Fatal("approval:", a)
	}
}
