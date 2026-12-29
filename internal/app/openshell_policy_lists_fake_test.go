//go:build uitest

package app

import (
	"context"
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
	if len(v.Pending) != 8 || len(v.Unlinked) != 1 || v.Unlinked[0].ID != requestID("fake-git-api") {
		t.Fatalf("%d pending, %d unlinked", len(v.Pending), len(v.Unlinked))
	}
	if cs := s.policyChangesFor("dev", nil); len(cs) != 2 || cs[0].Rule != fakeGHERule {
		t.Fatalf("changes: %+v", cs)
	}
}
