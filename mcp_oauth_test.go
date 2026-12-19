package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeMCPServer is an MCP server with its protected-resource metadata and
// authorization server (one TLS test server). No test reaches the network.
type fakeMCPServer struct {
	srv *httptest.Server
	mu  sync.Mutex
	// tokenEndpoint overrides the advertised token endpoint.
	tokenEndpoint string
	registered    []map[string]any
	exchanged     []url.Values
	// noRefresh leaves the refresh token out of the answer.
	noRefresh bool
	// authMethods overrides token_endpoint_auth_methods_supported
	// (client_secret_basic: a confidential client); basic is the last
	// exchange's Basic credentials.
	authMethods []string
	basic       string
	// registration, when set, is the registration's whole answer.
	registration map[string]any
	// mcpCalls are the methods /mcp was asked.
	mcpCalls []string
}

func (f *fakeMCPServer) oauth() *mcpOAuth {
	return &mcpOAuth{Client: f.srv.Client()}
}

// url is the MCP server's URL.
func (f *fakeMCPServer) url() string { return f.srv.URL + "/mcp" }

func mapKeys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func callbackGet(t *testing.T, redirect, query string) (int, string) {
	t.Helper()
	resp, err := http.Get(redirect + "?" + query)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func stateOf(t *testing.T, authorize string) string {
	u, err := url.Parse(authorize)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("state")
}

// waitClosed waits until nothing serves the redirect's address. It asks for a
// path the handler answers with a 404 (no state change) instead of only
// connecting: under OpenShell's sandbox broker a closed listener can stay in
// LISTEN, accepting connections that nobody answers, until the broker
// reclaims it.
func waitClosed(t *testing.T, redirect string) {
	t.Helper()
	u, _ := url.Parse(redirect)
	client := http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("http://" + u.Host + "/")
		if err != nil {
			return
		}
		resp.Body.Close()
		if time.Now().After(deadline) {
			t.Fatal("the callback listener stays open")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// serveMCP is the MCP server's endpoint: initialize opens a session,
// tools/list answers two pages, the first as an event stream after a
// notification.
func (f *fakeMCPServer) serveMCP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer at-SECRET-1" {
		w.WriteHeader(401)
		return
	}
	if r.Method == "DELETE" {
		return
	}
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Cursor string `json:"cursor"`
		} `json:"params"`
	}
	if json.NewDecoder(r.Body).Decode(&msg) != nil {
		w.WriteHeader(400)
		return
	}
	f.mu.Lock()
	f.mcpCalls = append(f.mcpCalls, msg.Method+" "+r.Header.Get("Mcp-Session-Id")+" "+r.Header.Get("MCP-Protocol-Version"))
	f.mu.Unlock()
	answer := func(result any) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}
	}
	tool := func(name string, read bool) map[string]any {
		return map[string]any{"name": name, "inputSchema": map[string]any{"type": "object"}, "annotations": map[string]any{"readOnlyHint": read}}
	}
	switch {
	case msg.Method == "initialize":
		w.Header().Set("Mcp-Session-Id", "sess-1")
		jsonResponse(w, 200, answer(map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}}))
	case msg.Method == "notifications/initialized":
		w.WriteHeader(202)
	case msg.Method == "tools/list" && msg.Params.Cursor == "":
		w.Header().Set("Content-Type", "text/event-stream")
		b, _ := json.Marshal(answer(map[string]any{"tools": []any{tool("list_jobs", true), tool("create_job", false)}, "nextCursor": "p2"}))
		io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/message\"}\n\nevent: message\ndata: "+string(b)+"\n\n")
	case msg.Method == "tools/list" && msg.Params.Cursor == "p2":
		jsonResponse(w, 200, answer(map[string]any{"tools": []any{tool("get_job", true), tool("bad name", true)}}))
	default:
		w.WriteHeader(400)
	}
}

// oauthFlowTest drives a sign-in flow through the server's API, for the
// MCP server at url (start adds it to a body without one).
type oauthFlowTest struct {
	t   *testing.T
	s   *Server
	do  func(method, path, body string) (int, string)
	url string
}

func newFakeMCPServer(t *testing.T) *fakeMCPServer {
	f := &fakeMCPServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, map[string]any{"resource": f.srv.URL + "/mcp", "authorization_servers": []string{f.srv.URL + "/tenant1"},
			"bearer_methods_supported": []string{"header"}, "scopes_supported": []string{"jobs:read", "jobs:write"}})
	})
	mux.HandleFunc("/mcp", f.serveMCP)
	mux.HandleFunc("/.well-known/oauth-authorization-server/tenant1", func(w http.ResponseWriter, r *http.Request) {
		te := f.srv.URL + "/oauth/token"
		f.mu.Lock()
		if f.tokenEndpoint != "" {
			te = f.tokenEndpoint
		}
		methods := []string{"none", "client_secret_post"}
		if f.authMethods != nil {
			methods = f.authMethods
		}
		f.mu.Unlock()
		jsonResponse(w, 200, map[string]any{
			"issuer":                                f.srv.URL + "/tenant1",
			"authorization_endpoint":                f.srv.URL + "/authorize",
			"token_endpoint":                        te,
			"registration_endpoint":                 f.srv.URL + "/tenant1/dcr/register",
			"code_challenge_methods_supported":      []string{"S256"},
			"token_endpoint_auth_methods_supported": methods,
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
			"response_types_supported":              []string{"code", "token"},
		})
	})
	mux.HandleFunc("/tenant1/dcr/register", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad", 400)
			return
		}
		f.mu.Lock()
		f.registered = append(f.registered, body)
		answer := f.registration
		f.mu.Unlock()
		if answer != nil {
			jsonResponse(w, 201, answer)
			return
		}
		resp := map[string]any{"client_id": "client-123", "token_endpoint_auth_method": "none", "redirect_uris": body["redirect_uris"]}
		if m := body["token_endpoint_auth_method"]; m != "none" {
			resp["token_endpoint_auth_method"], resp["client_secret"] = m, "cs-SECRET-1"
		}
		jsonResponse(w, 201, resp)
	})
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		if r.ParseForm() != nil || r.Method != "POST" {
			http.Error(w, "bad", 400)
			return
		}
		f.mu.Lock()
		f.exchanged = append(f.exchanged, r.PostForm)
		f.basic = r.Header.Get("Authorization")
		noRefresh := f.noRefresh
		f.mu.Unlock()
		if r.PostForm.Get("code") != "good-code" {
			jsonResponse(w, 400, map[string]string{"error": "invalid_grant", "error_description": "code good-code-ECHO was not issued"})
			return
		}
		resp := map[string]any{"access_token": "at-SECRET-1", "token_type": "Bearer", "expires_in": 3600, "scope": "offline_access read:me"}
		if !noRefresh {
			resp["refresh_token"] = "rt-SECRET-1"
			resp["refresh_token_expires_in"] = 7776000
		}
		jsonResponse(w, 200, resp)
	})
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (o *oauthFlowTest) start(body string) flowView {
	o.t.Helper()
	var m map[string]any
	if json.Unmarshal([]byte(body), &m) != nil {
		o.t.Fatal(body)
	}
	if _, ok := m["url"]; !ok && o.url != "" {
		m["url"] = o.url
	}
	b, _ := json.Marshal(m)
	code, resp := o.do("POST", "/api/oauth/mcp/start", string(b))
	var v flowView
	if code != 200 || json.Unmarshal([]byte(resp), &v) != nil {
		o.t.Fatal(code, resp)
	}
	return v
}

func (o *oauthFlowTest) flow(id string) flowView {
	o.t.Helper()
	code, resp := o.do("GET", "/api/oauth/mcp/flows/"+id, "")
	var v flowView
	if code != 200 || json.Unmarshal([]byte(resp), &v) != nil {
		o.t.Fatal(code, resp)
	}
	if strings.Contains(resp, "SECRET") || strings.Contains(resp, "good-code") {
		o.t.Fatal("a value reached the page:", resp)
	}
	return v
}

func (o *oauthFlowTest) wait(id string, statuses ...string) flowView {
	o.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v := o.flow(id)
		if slices.Contains(statuses, v.Status) {
			return v
		}
		if time.Now().After(deadline) {
			o.t.Fatalf("flow stays %s: %+v", v.Status, v)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
