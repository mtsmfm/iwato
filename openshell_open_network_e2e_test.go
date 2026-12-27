package main

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
	pb "github.com/ai-openshell/sdk-go/proto/openshellv1"

	"iwato/internal/hostterm"
	"iwato/internal/openshell/client"
)

// TestOpenShellOpenNetworkE2E verifies against the real gateway started by
// internal/openshell/wslc/e2e.sh (MODE=tls) that iwato_open_network composes
// cleanly with all built-in presets and an attached provider, and can be
// toggled off and back on through Iwato's API.
func TestOpenShellOpenNetworkE2E(t *testing.T) {
	addr := os.Getenv("OPENSHELL_E2E_ADDR")
	if addr == "" {
		t.Skip("run by internal/openshell/wslc/e2e.sh")
	}
	tlsDir := os.Getenv("OPENSHELL_E2E_TLS")
	ca, cert, key := filepath.Join(tlsDir, "ca.crt"), filepath.Join(tlsDir, "client", "tls.crt"), filepath.Join(tlsDir, "client", "tls.key")
	c := defaultConfig()
	c.WSLC = os.Getenv("OPENSHELL_E2E_WSLC")
	b, err := NewEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := client.Dial(addr, ca, cert, key)
	if err != nil {
		t.Fatal(err)
	}
	sdk, err := v1.NewClient(v1.Config{Address: addr, TLS: &v1.TLSConfig{CAFile: ca, CertFile: cert, KeyFile: key}})
	if err != nil {
		t.Fatal(err)
	}
	o := &OpenShell{e: b, ready: make(chan struct{}), sdk: sdk, conn: conn, env: termEnv, terms: map[string]map[string]*hostterm.Session{}}
	close(o.ready)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := ensureProfiles(ctx, pb.NewOpenShellClient(conn)); err != nil {
		t.Fatal(err)
	}
	o.profilesDone = true
	gh, _ := profileByID("iwato-github")
	creds, _ := profileCredentials(gh, map[string]string{"token": "ghp_e2eSECRETopennet"})
	if err := o.CreateProvider(ctx, "github-open", "iwato-github", creds, nil); err != nil {
		t.Fatal(err)
	}
	defer o.DeleteProvider(context.Background(), "github-open")

	w := newSandbox("iwato-open-network-e2e")
	w.Presets = allBuiltinPresets()
	w.OpenNetwork = true
	w.Providers = []string{"github-open"}
	if err := o.Start(ctx, w); err != nil {
		t.Fatal("start with open network mode, presets, and GitHub provider:", err)
	}
	defer o.Delete(context.Background(), w, true)

	base, effective, err := o.PolicyLayers(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	if !hasOpenNetworkRule(base) {
		t.Fatalf("first policy missing %s: %v", openNetworkRuleName, slices.Sorted(maps.Keys(base)))
	}
	if r, ok := base["provider_github_open"]; !ok || len(r.Endpoints) == 0 || r.Endpoints[0].CredentialBinding == nil || r.Endpoints[0].CredentialBinding.Provider != "github-open" {
		t.Fatalf("provider rule missing in first policy: %+v (effective %v)", r, slices.Sorted(maps.Keys(effective)))
	}

	c.Sandboxes = []Sandbox{w}
	s := newServer(c, o, false, "127.0.0.1:29999")
	cookie, csrf := reviewLogin(t, s)
	do := func(method, path, body string) (int, string) {
		r := reviewRequest(s, method, path, body, s.origin, "same-origin", s.host, cookie, csrf)
		return r.Code, r.Body.String()
	}

	if code, body := do("POST", "/api/sandboxes/"+w.Name+"/policy/open-network", `{"enabled":false}`); code != 200 || !strings.Contains(body, `"enabled":false`) {
		t.Fatalf("disable open network: %d %s", code, body)
	}
	base, _, err = o.PolicyLayers(ctx, w)
	if err != nil || hasOpenNetworkRule(base) {
		t.Fatalf("expected %s removed: err=%v keys=%v", openNetworkRuleName, err, slices.Sorted(maps.Keys(base)))
	}
	if code, body := do("POST", "/api/sandboxes/"+w.Name+"/policy/open-network", `{"enabled":true}`); code != 200 || !strings.Contains(body, `"enabled":true`) {
		t.Fatalf("re-enable open network: %d %s", code, body)
	}
	base, _, err = o.PolicyLayers(ctx, w)
	if err != nil || !hasOpenNetworkRule(base) {
		t.Fatalf("expected %s restored: err=%v keys=%v", openNetworkRuleName, err, slices.Sorted(maps.Keys(base)))
	}
}
