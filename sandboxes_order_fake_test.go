//go:build uitest

package main

import (
	"slices"
	"testing"
)

// Unknown and repeated names are ignored; a sandbox the request leaves out
// (made meanwhile by another page) goes last.
func TestOrderSandboxes(t *testing.T) {
	s, _, do := providerServer(t)
	if code, body := do("POST", "/api/sandboxes", `{"name":"api"}`); code != 200 {
		t.Fatal(code, body)
	}
	if code, body := do("PUT", "/api/sandboxes", `{"names":["web","gone","dev","web"]}`); code != 200 {
		t.Fatal(code, body)
	}
	var names []string
	for _, sb := range s.sandboxList() {
		names = append(names, sb.Name)
	}
	if !slices.Equal(names, []string{"web", "dev", "api"}) {
		t.Fatal(names)
	}
}
