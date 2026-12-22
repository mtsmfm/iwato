package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
	pb "github.com/ai-openshell/sdk-go/proto/openshellv1"

	"iwato/internal/hostterm"
	"iwato/internal/openshell/client"
)

// fakeTokenEndpoint is the MCP server's token endpoint as the flow's
// exchange and the gateway's refresh see it (loopback http: OpenShell
// allows it for tests). It rotates the refresh token on every refresh and
// accepts only the current one.
type fakeTokenEndpoint struct {
	mu      sync.Mutex
	current string
	n       int
	forms   []url.Values
}

func (f *fakeTokenEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/oauth/token" || r.Method != "POST" || r.ParseForm() != nil {
		http.Error(w, "bad", 400)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.PostForm.Get("grant_type") == "authorization_code" && r.PostForm.Get("code") == "good-code" {
		jsonResponse(w, 200, map[string]any{"access_token": "at-SECRET-1", "token_type": "Bearer", "expires_in": 3600, "refresh_token": f.current})
		return
	}
	f.forms = append(f.forms, r.PostForm)
	if r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("client_id") != "client-123" || r.PostForm.Get("refresh_token") != f.current {
		jsonResponse(w, 400, map[string]string{"error": "invalid_grant"})
		return
	}
	f.n++
	f.current = "rt-SECRET-rotated-" + string(rune('0'+f.n))
	// Longer than the profile's max_lifetime: the gateway caps it.
	jsonResponse(w, 200, map[string]any{"access_token": "at-SECRET-minted", "token_type": "Bearer", "expires_in": 7200, "refresh_token": f.current})
}

// e2eMCPBackend is the test's MCP server (fakeMCPServer) under the name
// of a server the sandbox would reach, with its tokens at tokenURL.
type e2eMCPBackend struct {
	*mcpOAuth
	real, tokenURL string
}

func (b e2eMCPBackend) Discover(ctx context.Context, resource string) (oauthMetadata, error) {
	md, err := b.mcpOAuth.Discover(ctx, b.real)
	md.Resource, md.TokenEndpoint = resource, b.tokenURL
	return md, err
}

func (b e2eMCPBackend) Tools(ctx context.Context, _, accessToken string) ([]mcpTool, error) {
	return b.mcpOAuth.Tools(ctx, b.real, accessToken)
}

// TestOpenShellMCPOAuthE2E runs against the gateway that
// internal/openshell/wslc/e2e.sh starts (MODE=tls): Iwato's whole OAuth
// flow for an MCP server (a fake one) makes the provider's profile, which
// imports, and creates a provider the real gateway refreshes at a loopback
// token endpoint, rotating the refresh token; the sandbox gets a
// placeholder.
func TestOpenShellMCPOAuthE2E(t *testing.T) {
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
	api := pb.NewOpenShellClient(conn)
	if err := ensureProfiles(ctx, api); err != nil {
		t.Fatal("import the profiles:", err)
	}
	o.profilesDone = true

	// Iwato's flow: discovery, DCR, the redirect, the exchange, the tools,
	// the profile, then Create, Configure and Rotate on the real gateway.
	tokens := &fakeTokenEndpoint{current: "rt-SECRET-1"}
	ts := httptest.NewServer(tokens)
	defer ts.Close()
	const mcpURL = "https://mcp.e2e.example/mcp"
	s := newServer(c, o, false, "127.0.0.1:29999")
	fake := newFakeMCPServer(t)
	s.oauth.backend = e2eMCPBackend{fake.oauth(), fake.url(), ts.URL + "/oauth/token"}
	cookie, csrf := reviewLogin(t, s)
	do := func(method, path, body string) (int, string) {
		w := reviewRequest(s, method, path, body, s.origin, "same-origin", s.host, cookie, csrf)
		return w.Code, w.Body.String()
	}
	ot := &oauthFlowTest{t: t, s: s, do: do, url: mcpURL}
	v := ot.start(`{"name":"mcp-e2e","scopes":[]}`)
	defer do("POST", "/api/providers/mcp-e2e/delete", `{}`)
	if code, page := callbackGet(t, v.RedirectURI, "code=good-code&state="+stateOf(t, v.AuthorizeURL)); code != 200 {
		t.Fatal(code, page)
	}
	done := ot.wait(v.ID, "done", "failed")
	if done.Status != "done" || done.Warning != "" || done.Refresh == nil || done.Refresh.Status != "refreshed" || done.Server == nil || len(done.Server.ReadTools) != 2 {
		t.Fatalf("the flow against the gateway: %+v %+v", done, done.Refresh)
	}
	const variable = "MCP_MCP_E2E_TOKEN"
	got, err := api.GetProviderProfile(ctx, &pb.GetProviderProfileRequest{Id: mcpProfileID("mcp-e2e")})
	if err != nil {
		t.Fatal(err)
	}
	gp := got.GetProfile()
	r := gp.GetCredentials()[0].GetRefresh()
	if r.GetTokenUrl() != ts.URL+"/oauth/token" || r.GetStrategy() != pb.ProviderCredentialRefreshStrategy_PROVIDER_CREDENTIAL_REFRESH_STRATEGY_OAUTH2_REFRESH_TOKEN || len(r.GetMaterial()) != 3 || gp.GetAnnotations()[credentialHostsKey] != "mcp.e2e.example:443" {
		t.Fatalf("the gateway's profile lost detail: %v", gp)
	}
	// The gateway's refresh: a public client, no secret, the resource from
	// the material, no scope (the profile has none).
	tokens.mu.Lock()
	form := tokens.forms[0]
	tokens.mu.Unlock()
	if form.Get("refresh_token") != "rt-SECRET-1" || form.Has("client_secret") || form.Get("resource") != mcpURL || form.Has("scope") {
		t.Fatalf("the gateway's refresh request: %v", form.Encode())
	}
	// A second refresh uses the rotated token the gateway stored.
	st, err := o.RotateRefresh(ctx, "mcp-e2e", variable)
	if err != nil || st.Status != "refreshed" {
		t.Fatalf("second rotation: %+v %v", st, err)
	}
	if lifetime := st.ExpiresAt.Sub(st.LastRefreshAt); lifetime < 3590*time.Second || lifetime > 3600*time.Second {
		t.Fatalf("lifetime %s, want max_lifetime (1h)", lifetime)
	}
	tokens.mu.Lock()
	if len(tokens.forms) != 2 || tokens.forms[1].Get("refresh_token") != "rt-SECRET-rotated-1" {
		t.Fatalf("the rotated refresh token was not used: %d requests", len(tokens.forms))
	}
	tokens.mu.Unlock()
	// The gateway keeps token URLs in the profile.
	if err := o.ConfigureRefresh(ctx, "mcp-e2e", variable, map[string]string{"client_id": "c", "refresh_token": "r", "token_url": "https://evil.example/token"}, []string{"refresh_token"}, time.Now().Add(time.Hour)); err == nil {
		t.Fatal("the gateway took a token_url from the material")
	}
	code, body := do("GET", "/api/providers", "")
	var l providerList
	if code != 200 || json.Unmarshal([]byte(body), &l) != nil || strings.Contains(body, "-SECRET") {
		t.Fatal(code, body)
	}
	if p, ok := provider(l, "mcp-e2e"); !ok || p.Refresh == nil || p.Refresh.Status != "refreshed" || p.MCP == nil {
		t.Fatalf("listed: %+v", p)
	}
	// Reconnecting the same provider (a new grant, a new epoch).
	tokens.mu.Lock()
	tokens.current = "rt-SECRET-1"
	tokens.mu.Unlock()
	v = ot.start(`{"name":"mcp-e2e","scopes":[],"reconnect":true}`)
	callbackGet(t, v.RedirectURI, "code=good-code&state="+stateOf(t, v.AuthorizeURL))
	if done := ot.wait(v.ID, "done", "failed"); done.Status != "done" || done.Warning != "" {
		t.Fatalf("reconnect against the gateway: %+v", done)
	}

	// The sandbox gets a placeholder, never the token.
	w := newSandbox("iwato-mcp-e2e")
	w.Providers = []string{"mcp-e2e"}
	if err := o.Start(ctx, w); err != nil {
		t.Fatal("start:", err)
	}
	defer o.Delete(context.Background(), w, true)
	p, err := client.Start(ctx, conn, openshellWorkspace, w.Name, []string{"sh", "-c", "echo MCP=$" + variable}, client.Options{})
	if err != nil {
		t.Fatal("exec:", err)
	}
	out, _ := io.ReadAll(p)
	p.Wait()
	if strings.Contains(string(out), "SECRET") || !regexp.MustCompile(`(?m)^MCP=`+placeholderPrefix+`:\S*`+variable+`$`).Match(out) {
		t.Fatalf("the sandbox's environment:\n%s", out)
	}
	t.Logf("sandbox: %s", strings.TrimSpace(string(out)))

	// The gateway takes a rule naming methods beyond the core next to the
	// tools (ADR 0039). Saving applies to the sandboxes Iwato lists.
	if err := s.updateSandboxes(func(list []Sandbox) ([]Sandbox, error) { return append(list, w), nil }); err != nil {
		t.Fatal(err)
	}
	if code, body := do("POST", "/api/providers/mcp-e2e/tools", `{"tools":["list_jobs","create_job"],"methods":["events/list"]}`); code != 200 || !strings.Contains(body, `"sandboxes":["`+w.Name+`"]`) {
		t.Fatal("allowed methods against the gateway:", code, body)
	}

	// OpenShell's own merge, which a proposal goes through, takes a REST
	// rule beside the MCP endpoint (ADR 0045).
	files := v1.NetworkPolicyRule{Name: "files", Binaries: []v1.PolicyNetworkBinary{{Path: "/usr/bin/curl"}}, Endpoints: []v1.PolicyNetworkEndpoint{{
		Host: "mcp.e2e.example", Port: 443, Ports: []uint32{443}, Path: "/files/**", Protocol: "rest", Enforcement: v1.NetworkEnforcementModeEnforce,
		Rules: []v1.L7Rule{{Allow: &v1.L7Allow{Method: "GET", Path: "/files/**"}}}}}}
	if _, err := sdk.Config().Update(ctx, openshellWorkspace, &v1.ConfigUpdate{Name: w.Name, MergeOperations: []v1.PolicyMergeOperation{{AddRule: &v1.AddNetworkRule{RuleName: "files", Rule: files}}}}); err != nil {
		t.Fatal("a REST rule beside the MCP endpoint:", err)
	}
}
