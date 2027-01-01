//go:build uitest

package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The routes: undo and restore take a request ID (CSRF as every action),
// and answer the revision for the badges.
func TestUndoRoutes(t *testing.T) {
	s, d, do := providerServer(t)
	if code, body := do("POST", "/api/sandboxes/dev/start", `{}`); code != 200 {
		t.Fatal(code, body)
	}
	if code, _ := do("POST", "/api/sandboxes/dev/proposals/undo", `{"requestId":"bad"}`); code != 400 {
		t.Fatal("a bad request ID:", code)
	}
	if code, _ := do("POST", "/api/sandboxes/dev/proposals/undo", `{"requestId":"`+requestID("fake-gh")+`","scope":{}}`); code != 400 {
		t.Fatal("a scope on undo:", code)
	}
	if code, body := do("POST", "/api/sandboxes/dev/proposals/undo", `{"requestId":"`+requestID("fake-gh")+`"}`); code != 200 || !strings.Contains(body, `"version":3`) {
		t.Fatal(code, body)
	}
	if code, body := do("POST", "/api/sandboxes/dev/proposals/restore", `{"requestId":"`+requestID("fake-mise")+`"}`); code != 200 {
		t.Fatal(code, body)
	}
	if code, body := do("POST", "/api/sandboxes/dev/proposals/undo", `{"requestId":"`+requestID("fake-gh")+`"}`); code != 409 {
		t.Fatal("undone twice:", code, body)
	}
	sb, _ := s.lookupSandbox("dev")
	v, _ := d.Proposals(context.Background(), sb)
	if len(v.Pending) != 8 || len(v.Unlinked) != 0 {
		t.Fatalf("%d pending, %d unlinked", len(v.Pending), len(v.Unlinked))
	}
	if cs := s.policyChangesFor("dev"); len(cs) != 2 || cs[0].Rule != fakeGHERule {
		t.Fatalf("changes: %+v", cs)
	}
}

// Several rules go as one version, with the proposals they came from.
func TestRemoveMany(t *testing.T) {
	s, d, do := providerServer(t)
	if code, body := do("POST", "/api/sandboxes/dev/start", `{}`); code != 200 {
		t.Fatal(code, body)
	}
	if code, body := do("POST", "/api/sandboxes/dev/policy/remove-many", `{"names":["`+fakeGHERule+`","gone"]}`); code == 200 {
		t.Fatal("a rule that is not there:", body)
	}
	if code, body := do("POST", "/api/sandboxes/dev/policy/remove-many", `{"names":["`+fakeGHERule+`","allow_registry_npmjs_org_443"]}`); code != 200 || !strings.Contains(body, `"version":3`) {
		t.Fatal(code, body)
	}
	sb, _ := s.lookupSandbox("dev")
	v, _ := d.Proposals(context.Background(), sb)
	if len(v.Unlinked) != 1 || v.Unlinked[0].Rule != "allow_mise_versions_jdx_dev_443" {
		t.Fatalf("unlinked: %+v", v.Unlinked)
	}
	for _, r := range v.Policy.Rules {
		if r.Name == fakeGHERule || r.Name == "allow_registry_npmjs_org_443" {
			t.Error("still there:", r.Name)
		}
	}
}

// A rule added while the standard mode was on is not one that mode covers.
func TestTidyKnowsTheModesStart(t *testing.T) {
	_, _, do := providerServer(t)
	post := func(path, body string) {
		t.Helper()
		if code, got := do("POST", "/api/sandboxes/dev/"+path, body); code != 200 {
			t.Fatal(path, code, got)
		}
	}
	add := func(rule string) {
		t.Helper()
		post("policy/add", `{"rule":"`+rule+`","host":"`+rule+`.example.org","ports":[443],"access":"read-only","anyBinary":true}`)
	}
	tidy := func(want map[string]string) {
		t.Helper()
		_, body := do("GET", "/api/sandboxes/dev/proposals", "")
		var v struct {
			Policy struct{ Rules []PolicyRuleView }
		}
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatal(err)
		}
		for _, r := range v.Policy.Rules {
			if w, ok := want[r.Name]; ok && r.Tidy != w {
				t.Errorf("%s: %q, want %q", r.Name, r.Tidy, w)
			}
			delete(want, r.Name)
		}
		if len(want) > 0 {
			t.Errorf("not there: %v", want)
		}
	}
	post("start", `{}`)
	add("early")
	post("policy/network", `{"mode":"open"}`)
	add("later")
	post("policy/network", `{"mode":"read"}`)
	tidy(map[string]string{"early": "covered", "later": "other"})
	post("policy/remove", `{"rule":"`+readNetworkRuleName+`"}`) // strict, without the switch
	post("policy/network", `{"mode":"read"}`)
	tidy(map[string]string{"early": "covered", "later": "covered"})
}
