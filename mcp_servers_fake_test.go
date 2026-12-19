//go:build uitest

package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// mcpStart starts a flow for an MCP server through the API.
func (o *oauthTest) mcpStart(body string) flowView {
	o.t.Helper()
	code, resp := o.do("POST", "/api/oauth/mcp/start", body)
	var v flowView
	if code != 200 || json.Unmarshal([]byte(resp), &v) != nil {
		o.t.Fatal(code, resp)
	}
	return v
}

// A server named by its URL: its name from the host, a client named after
// the provider, the tools read with the new token; the provider gets a
// profile and a rule of its own, which go with it.
func TestMCPServerFlow(t *testing.T) {
	o := newOAuthTest(t)
	url := o.fake.srv.URL + "/mcp"
	if code, body := o.do("GET", "/api/oauth/mcp?url="+url, ""); code != 200 || !strings.Contains(body, `{"name":"jobs:read","default":true}`) || !strings.Contains(body, `"confidential":false`) {
		t.Fatal(code, body)
	}
	if code, body := o.do("GET", "/api/oauth/mcp?url=http://x.example/mcp", ""); code != 400 || !strings.Contains(body, "mcp_url_invalid") {
		t.Fatal(code, body)
	}
	if code, body := o.do("POST", "/api/oauth/mcp/start", `{"name":"github-work","reconnect":true}`); code != 409 || !strings.Contains(body, "oauth_not_mcp") {
		t.Fatal(code, body)
	}
	v := o.mcpStart(`{"url":"` + url + `","scopes":["jobs:read"]}`)
	if v.Kind != "mcp" || v.Name != "mcp" || !slices.Equal(v.Scopes, []string{"jobs:read"}) || o.fake.registered[0]["client_name"] != "Iwato (mcp)" {
		t.Fatalf("%+v %v", v, o.fake.registered)
	}
	callbackGet(t, v.RedirectURI, "code=good-code&state="+stateOf(t, v.AuthorizeURL))
	done := o.wait(v.ID, "done", "failed")
	if done.Status != "done" || done.Warning != "" || done.Server == nil || !slices.Equal(done.Server.ReadTools, []string{"get_job", "list_jobs"}) || !slices.Equal(done.Server.OtherTools, []string{"bad name", "create_job"}) ||
		done.Guide != "claude mcp add --transport http mcp '"+url+"' --header 'Authorization: Bearer ${MCP_MCP_TOKEN}'" {
		t.Fatalf("%+v", done)
	}
	if want := []string{"create mcp iwato-mcp-mcp MCP_MCP_TOKEN", "configure mcp MCP_MCP_TOKEN", "rotate mcp"}; !slices.Equal(o.rt.log(), want) {
		t.Fatal(o.rt.log())
	}
	if m := o.rt.material[0]; m["resource"] != url || m["client_id"] != "client-123" || m["client_secret"] != "" || !slices.Equal(o.rt.secretKeys[0], []string{"refresh_token"}) {
		t.Fatal(m)
	}
	if c := o.s.config.MCPServers; len(c) != 1 || c[0].Provider != "mcp" || c[0].TokenURL != o.fake.srv.URL+"/oauth/token" || c[0].Resource != url {
		t.Fatalf("%+v", c)
	}
	p, ok := provider(listProviders(t, o.do), "mcp")
	if !ok || p.MCP == nil || p.MCP.URL != url || !slices.Equal(p.MCP.ReadTools, []string{"get_job", "list_jobs"}) || p.Refresh == nil {
		t.Fatalf("%+v", p)
	}
	if rules, err := providerInitialRules("iwato-mcp-mcp", "mcp"); err != nil || len(rules) != 1 {
		t.Fatal(rules, err)
	}
	if strings.Contains(o.logs.String(), "SECRET") {
		t.Fatal("a value in the log:", o.logs.String())
	}
	// Deleting the provider takes its profile, rule and record away.
	if code, resp := o.do("POST", "/api/providers/mcp/delete", `{}`); code != 200 {
		t.Fatal(code, resp)
	}
	if _, ok := profileByID("iwato-mcp-mcp"); ok || len(o.s.config.MCPServers) != 0 {
		t.Fatal("the server is still known")
	}
	if rules, _ := providerInitialRules("iwato-mcp-mcp", "mcp"); len(rules) != 0 {
		t.Fatal(rules)
	}
}

// A confidential client: its secret and how it authenticates go to the
// gateway with the refresh token, the secret marked secret.
func TestMCPServerFlowConfidential(t *testing.T) {
	o := newOAuthTest(t)
	o.fake.authMethods = []string{"client_secret_basic"}
	v := o.mcpStart(`{"name":"board","url":"` + o.fake.srv.URL + `/mcp","scopes":[]}`)
	callbackGet(t, v.RedirectURI, "code=good-code&state="+stateOf(t, v.AuthorizeURL))
	if done := o.wait(v.ID, "done", "failed"); done.Status != "done" {
		t.Fatalf("%+v", done)
	}
	t.Cleanup(func() { unregisterMCPServer("board") })
	if m := o.rt.material[0]; m["client_secret"] != "cs-SECRET-1" || m["token_endpoint_auth_method"] != "client_secret_basic" || !slices.Equal(o.rt.secretKeys[0], []string{"refresh_token", "client_secret"}) {
		t.Fatal(m, o.rt.secretKeys)
	}
	if p, _ := profileByID("iwato-mcp-board"); !strings.Contains(string(p.yaml), "client_secret") {
		t.Fatal(string(p.yaml))
	}
}
