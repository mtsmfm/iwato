//go:build uitest

package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A decision carries the digest of the proposal the owner was shown; one
// that changed since is refused, approve and reject alike.
func TestDecisionRefusesAChangedProposal(t *testing.T) {
	// Through the server: a coded 409, and a missing digest is a 400.
	s, _, do := providerServer(t)
	if code, body := do("POST", "/api/sandboxes/dev/start", `{}`); code != 200 {
		t.Fatal(code, body)
	}
	id := requestID("fake-uploads")
	if code, body := do("POST", "/api/sandboxes/dev/proposals/approve", `{"requestId":"`+id+`","digest":"`+strings.Repeat("0", 64)+`"}`); code != 409 || !strings.Contains(body, `"code":"proposal_changed"`) {
		t.Fatal(code, body)
	}
	for _, op := range []string{"approve", "reject"} {
		if code, body := do("POST", "/api/sandboxes/dev/proposals/"+op, `{"requestId":"`+id+`"}`); code != 400 || !strings.Contains(body, `"code":"proposal_digest_missing"`) {
			t.Fatal(op, code, body)
		}
	}
	if code, body := do("POST", "/api/sandboxes/dev/proposals/reject", `{"requestId":"`+id+`"`+digestField(s.rt, id)+`}`); code != 200 {
		t.Fatal(code, body)
	}
}

// Through the server: a refusal is a code.
func TestApproveManyThroughTheServer(t *testing.T) {
	s, d, do := providerServer(t)
	for _, step := range [][2]string{{"/api/sandboxes/dev/start", `{}`}, {"/api/sandboxes/dev/providers/attach", `{"provider":"github-personal"}`}} {
		if code, body := do("POST", step[0], step[1]); code != 200 {
			t.Fatal(step[0], code, body)
		}
	}
	sb := newSandbox("dev")
	digest := func(id string) string { return testDigest(d, context.Background(), sb, requestID(id)) }
	entry := func(id, scope string) string {
		return `{"id":"` + requestID(id) + `","digest":"` + digest(id) + `"` + scope + `}`
	}
	reads := `,"scope":{"rules":[{"method":"GET","path":"/**"},{"method":"HEAD","path":"/**"}]}`
	// Uninspected where the provider's token goes: refused on its own, and
	// the others of the batch go on.
	code, body := do("POST", "/api/sandboxes/dev/proposals/approve-many", `{"approvals":[`+entry("fake-downloads", "")+`,`+entry("fake-uploads", "")+`,`+entry("fake-datadog", reads)+`]}`)
	if code != 200 {
		t.Fatal(code, body)
	}
	var out struct {
		Version  uint32
		Approved []struct{ ID, Rule string }
		Skipped  []ProposalSkip
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.Version == 0 || len(out.Approved) != 2 || len(out.Skipped) != 1 || out.Skipped[0].ID != requestID("fake-uploads") || out.Skipped[0].Code != "credential_uninspected" {
		t.Fatal(body)
	}
	var approved []string
	d.refuse("dev", func(id string) {
		for _, p := range d.netd.proposals[id] {
			if p.ID == "fake-downloads" || p.ID == "fake-datadog" {
				approved = append(approved, p.Status)
			}
		}
	})
	if !slices.Equal(approved, []string{"approved", "approved"}) {
		t.Fatal(approved)
	}
	changes := slices.DeleteFunc(slices.Clone(s.policyChanges["dev"]), func(c PolicyChange) bool { return c.Kind != "approve" })
	if len(changes) != 2 || changes[0].Version != changes[1].Version {
		t.Fatalf("%+v", changes)
	}

	// Two for one rule name: OpenShell renames the second when the first
	// is approved, which is no change to it. Each keeps its own rule.
	code, body = do("POST", "/api/sandboxes/dev/proposals/approve-many", `{"approvals":[`+entry("fake-pr", "")+`,`+entry("fake-mise-gh", reads)+`]}`)
	if code != 200 || !strings.Contains(body, `"rule":"allow_api_github_com_443"`) || !strings.Contains(body, `"rule":"allow_api_github_com_443_2"`) || !strings.Contains(body, `"skipped":[]`) {
		t.Fatal(code, body)
	}

	if code, body := do("POST", "/api/sandboxes/dev/proposals/approve-many", `{"approvals":[]}`); code != 400 {
		t.Fatal(code, body)
	}
	dup := entry("fake-git", "")
	if code, body := do("POST", "/api/sandboxes/dev/proposals/approve-many", `{"approvals":[`+dup+`,`+dup+`]}`); code != 400 {
		t.Fatal(code, body)
	}
}
