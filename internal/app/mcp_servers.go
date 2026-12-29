package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"iwato/internal/policy"
)

// Remote MCP servers the owner connects by their URL (ADR 0036). Each is
// one provider with a profile of its own (iwato-mcp-NAME: the discovered
// token URL; the credential in MCP_NAME_TOKEN, for the server's host only)
// and an initial rule (the MCP endpoint inspected as MCP, tools/call
// allowed for the tools the owner chooses, at first those the server marks
// readOnlyHint: a proposal cannot name a tool, policy.local drops it). Iwato makes both
// at sign-in from an MCPServer in iwato.json, and again from it when it
// starts; Prepare imports the profiles with Iwato's own.

// mcpTypeID is the page's type for a new MCP server: not a profile.
const mcpTypeID = "iwato-mcp"

// MCPServer is a connected server, by provider.
type MCPServer struct {
	Provider string `json:"provider"`
	// URL is what the sandbox registers (the owner's, query included);
	// Resource the resource the grant is for (the metadata's).
	URL      string `json:"url"`
	Resource string `json:"resource"`
	TokenURL string `json:"tokenURL"`
	// Confidential: the client has a secret (in the gateway's refresh
	// material; never here).
	Confidential bool `json:"confidential,omitempty"`
	// ReadTools are the tools the server marks read-only, allowed unless
	// the owner denies them (DeniedTools); OtherTools the rest it listed,
	// of which the owner allows AllowedTools (allowed()). ToolsError: why
	// the list could not be read.
	ReadTools    []string `json:"readTools,omitempty"`
	OtherTools   []string `json:"otherTools,omitempty"`
	AllowedTools []string `json:"allowedTools,omitempty"`
	DeniedTools  []string `json:"deniedTools,omitempty"`
	ToolsError   string   `json:"toolsError,omitempty"`
	// AllowedMethods are the methods beyond MCP's core the owner allows
	// (events/list and the like): OpenShell allows such a method only by a
	// rule naming it, and a proposal cannot add one (ADR 0039).
	AllowedMethods []string `json:"allowedMethods,omitempty"`
	// Scope is what the token response granted.
	Scope string `json:"scope,omitempty"`
}

// mcpURLPattern bounds the URLs Iwato takes: no characters a shell, a
// YAML file or a path glob would read otherwise (the guide quotes the URL
// in single quotes; the rule's path is the URL's).
var mcpURLPattern = regexp.MustCompile(`^https://[a-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~-]+)*/?(\?[A-Za-z0-9._~%&=+-]*)?$`)

// parseMCPURL checks the owner's URL and returns the resource (the URL
// without its query), the host and the port.
func parseMCPURL(raw string) (resource, host string, port uint32, err error) {
	raw = strings.TrimSpace(raw)
	u, perr := url.Parse(raw)
	if perr != nil || len(raw) > 2000 || !mcpURLPattern.MatchString(raw) || u.Hostname() == "" {
		return "", "", 0, errCode("mcp_url_invalid", nil, "MCP サーバーの URL は https:// で始まる URL にしてください (英数字と . _ ~ - / のパス)")
	}
	port = 443
	if p := u.Port(); p != "" {
		var n uint32
		if _, err := fmt.Sscan(p, &n); err != nil || n == 0 || n > 65535 {
			return "", "", 0, errCode("mcp_url_invalid", nil, "MCP サーバーの URL のポートが正しくありません")
		}
		port = n
	}
	u.RawQuery, u.ForceQuery = "", false
	return u.String(), u.Hostname(), port, nil
}

// mcpProfileID is the provider's profile: iwato-mcp-NAME (OpenShell's ids
// have no empty parts, so a name with "--" or a trailing "-" gets a hash).
func mcpProfileID(provider string) string {
	var parts []string
	for _, p := range strings.Split(provider, "-") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	slug := strings.Join(parts, "-")
	id := "iwato-mcp-" + slug
	if slug != provider {
		h := sha256.Sum256([]byte(provider))
		id += "-" + hex.EncodeToString(h[:4])
	}
	return id
}

// mcpVariable is the provider's environment variable: unique per
// provider, and apart from every other profile's.
func mcpVariable(provider string) string {
	return "MCP_" + strings.ToUpper(strings.ReplaceAll(provider, "-", "_")) + "_TOKEN"
}

// mcpNameBase is a new provider's name from the URL: the host's first
// label that names the service (mcp.linear.app: linear).
func mcpNameBase(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "mcp"
	}
	labels := strings.Split(u.Hostname(), ".")
	if len(labels) > 1 {
		labels = labels[:len(labels)-1]
	}
	for _, l := range labels {
		if l == "mcp" || l == "api" || l == "www" {
			continue
		}
		if n := providerNameBase(l); providerNamePattern.MatchString(n) && !strings.HasPrefix(n, "provider-") {
			return n
		}
	}
	return "mcp"
}

// mcpGuide is the command that registers the server in the sandbox's
// Claude Code (single quotes: Claude Code expands ${...} itself on each
// connection).
func mcpGuide(provider, rawURL, variable string) string {
	return "claude mcp add --transport http " + provider + " '" + rawURL + "' --header 'Authorization: Bearer ${" + variable + "}'"
}

// splitTools sorts the server's tools into those the rule may name as
// read-only and the rest.
func splitTools(tools []mcpTool) (read, other []string) {
	for _, t := range tools {
		if t.ReadOnly && mcpToolName.MatchString(t.Name) {
			read = append(read, t.Name)
		} else {
			other = append(other, truncate(t.Name, 128))
		}
	}
	slices.Sort(read)
	slices.Sort(other)
	return slices.Compact(read), slices.Compact(other)
}

// The MCP revisions the rule accepts: all OpenShell supports (a request
// without the header is read as 2025-03-26).
var mcpRuleVersions = []string{"2025-03-26", "2025-06-18", "2025-11-25", "2026-07-28"}

// mcpBaseMethods are the core methods the rule allows when it names no
// read tool: with allow_all_known_mcp_methods and no tool rule, OpenShell
// would let every tools/call through.
var mcpBaseMethods = []string{
	"initialize", "ping", "notifications/initialized", "notifications/cancelled", "notifications/progress", "notifications/roots/list_changed",
	"tools/list", "resources/list", "resources/templates/list", "resources/read", "prompts/list", "prompts/get", "completion/complete",
	"logging/setLevel", "server/discover",
}

// mcpMethodName is a method the owner may allow by name: no glob
// characters, as OpenShell allows a method beyond the core only by an exact
// name. tools/call is not one: without a tool's name it allows every tool.
var mcpMethodName = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,128}$`)

func mcpMethodAllowed(method string) bool {
	return mcpMethodName.MatchString(method) && method != "tools/call"
}

// profile is the provider's profile as Iwato imports it.
func (m MCPServer) profile() (providerProfile, error) {
	_, host, port, err := parseMCPURL(m.URL)
	if err != nil {
		return providerProfile{}, err
	}
	variable := mcpVariable(m.Provider)
	material := []materialDoc{
		{Name: "client_id", Description: "OAuth client ID (dynamic client registration)", Required: true},
		{Name: "refresh_token", Description: "OAuth refresh token", Required: true, Secret: true},
		{Name: "resource", Description: "Resource indicator (RFC 8707)"},
	}
	if m.Confidential {
		material = append(material,
			materialDoc{Name: "client_secret", Description: "OAuth client secret (this registration's)", Required: true, Secret: true},
			materialDoc{Name: "token_endpoint_auth_method", Description: "client_secret_post or client_secret_basic"})
	}
	doc := profileDoc{
		ID:          mcpProfileID(m.Provider),
		DisplayName: "MCP " + host + " (Iwato)",
		Description: "Remote MCP server " + truncate(m.URL, 300) + " with an OAuth grant the gateway refreshes",
		Category:    "agent",
		Annotations: map[string]string{credentialHostsKey: fmt.Sprintf("%s:%d", host, port)},
		Credentials: []credentialDoc{{
			Name: "access_token", Description: "MCP OAuth access token", EnvVars: []string{variable}, Required: true,
			AuthStyle: "bearer", HeaderName: "authorization",
			Refresh: &refreshDoc{Strategy: "oauth2_refresh_token", TokenURL: m.TokenURL, RefreshBefore: "300s", MaxLifetime: "3600s", Material: material},
		}},
		// Claude Code, as in profiles/iwato-claude-subscription.yaml.
		Binaries: []binaryDoc{{Path: "/home/dev/.local/share/claude/versions/*"}, {Path: "/home/dev/.local/share/mise/installs/claude/*/claude"}},
	}
	b, err := yaml.Marshal(doc)
	if err != nil {
		return providerProfile{}, err
	}
	pm, err := parseProfileYAML(b)
	if err == nil {
		err = checkProfile(pm)
	}
	if err != nil {
		return providerProfile{}, fmt.Errorf("MCP server %s: profile: %w", m.Provider, err)
	}
	return providerProfile{ID: doc.ID, Label: doc.DisplayName, Group: groupAgent, Note: m.URL, OAuth: true, OAuthFlow: "mcp",
		Credentials: []profileCredential{{Name: "access_token", Label: "アクセストークン", Env: []string{variable}}},
		Guide:       mcpGuide(m.Provider, m.URL, variable), DefaultName: m.Provider, CredentialHosts: []string{fmt.Sprintf("%s:%d", host, port)}, yaml: b}, nil
}

// mcpRESTPath and the provider's name are the path of the blocked REST
// endpoint beside the MCP one (ADR 0045). OpenShell refuses a REST proposal on the host of an MCP
// endpoint unless the policy has a REST endpoint there already. The name
// keeps two providers on one host apart (their credentials differ).
const mcpRESTPath = "/.iwato-blocked/"

// rule is the provider's initial rule, a preset with the parameter
// provider as presets/providers/*.yaml.
func (m MCPServer) rule() (*networkPreset, error) {
	resource, host, port, err := parseMCPURL(m.URL)
	if err != nil {
		return nil, err
	}
	u, _ := url.Parse(resource)
	t, f := true, false
	ep := endpointDoc{Host: host, Port: port, Path: strings.TrimSuffix(u.Path, "/") + "/**", Protocol: "mcp", Enforcement: "enforce",
		MCP: &mcpDoc{Versions: mcpRuleVersions, StrictToolNames: &t, AllowAllKnownMCPMethods: &t}}
	var rules []ruleDoc
	if tools := m.allowed(); len(tools) > 0 {
		rules = []ruleDoc{{Allow: &matchDoc{Method: "tools/call", Params: map[string]matcherDoc{"name": {Any: tools}}}}}
	} else {
		ep.MCP.AllowAllKnownMCPMethods = &f
		for _, method := range mcpBaseMethods {
			rules = append(rules, ruleDoc{Allow: &matchDoc{Method: method}})
		}
	}
	for _, method := range m.AllowedMethods {
		rules = append(rules, ruleDoc{Allow: &matchDoc{Method: method}})
	}
	ep.Rules = &rules
	// OpenShell takes no endpoint without an allow; the deny rule wins.
	blocked := endpointDoc{Host: host, Port: port, Path: mcpRESTPath + m.Provider, Protocol: "rest", Enforcement: "enforce", Access: "read-only",
		DenyRules: &[]matchDoc{{Method: "*", Path: "**"}}}
	doc := presetDoc{ID: "mcp-server", Label: "MCP server",
		Params: []presetParamDoc{{Name: "provider", Label: "provider", Pattern: "[a-z][a-z0-9-]*"}},
		NetworkPolicies: map[string]presetRuleDoc{
			"provider_${provider}": {Binaries: []binaryDoc{{Path: "/**"}}, Endpoints: []boundEndpointDoc{{endpointDoc: ep}}},
			// A rule of its own: the policy tab removes endpoints by host
			// and port, which would take the MCP one too.
			"provider_${provider}_blocked": {Binaries: []binaryDoc{{Path: "/**"}}, Endpoints: []boundEndpointDoc{{endpointDoc: blocked}}}}}
	b, err := yaml.Marshal(doc)
	if err != nil {
		return nil, err
	}
	p, err := parsePresetYAML(b, "provider")
	if err != nil {
		return nil, fmt.Errorf("MCP server %s: rule: %w", m.Provider, err)
	}
	return p, nil
}

// mcpRegistry are the connected servers' rules and records, by profile
// (their profiles are in extraProfiles).
var mcpRegistry = struct {
	sync.RWMutex
	servers map[string]MCPServer
	rules   map[string]*networkPreset
}{servers: map[string]MCPServer{}, rules: map[string]*networkPreset{}}

// registerMCPServer makes the server's profile and rule and registers them.
func registerMCPServer(m MCPServer) (providerProfile, error) {
	p, err := m.profile()
	if err != nil {
		return providerProfile{}, err
	}
	r, err := m.rule()
	if err != nil {
		return providerProfile{}, err
	}
	registerProfile(p)
	mcpRegistry.Lock()
	mcpRegistry.servers[p.ID], mcpRegistry.rules[p.ID] = m, r
	mcpRegistry.Unlock()
	return p, nil
}

// connectMCPServer imports the server's profile into the gateway, keeps
// the server in iwato.json and registers it (with providerMu held).
func (s *Server) connectMCPServer(ctx context.Context, m MCPServer) error {
	store, ok := s.rt.(profileStore)
	if !ok {
		return errors.New("providers unavailable")
	}
	p, err := m.profile()
	if err == nil {
		_, err = m.rule()
	}
	if err == nil {
		err = store.PutProviderProfile(ctx, p)
	}
	if err == nil {
		err = s.saveMCPServer(m)
	}
	if err == nil {
		_, err = registerMCPServer(m)
	}
	return err
}

// disconnectMCPServer takes the server's profile out of the gateway (once
// its provider is gone) and forgets the server (with providerMu held).
func (s *Server) disconnectMCPServer(ctx context.Context, provider string) {
	if store, ok := s.rt.(profileStore); ok {
		if err := store.DeleteProviderProfile(ctx, mcpProfileID(provider)); err != nil {
			log.Printf("MCP server %s: delete the profile: %v", provider, safeText(english(err)))
		}
	}
	if err := s.dropMCPServer(provider); err != nil {
		log.Printf("MCP server %s: %v", provider, english(err))
	}
	unregisterMCPServer(provider)
}

func unregisterMCPServer(provider string) {
	id := mcpProfileID(provider)
	unregisterProfile(id)
	mcpRegistry.Lock()
	delete(mcpRegistry.servers, id)
	delete(mcpRegistry.rules, id)
	mcpRegistry.Unlock()
}

// mcpServerOf is the server of a provider's profile.
func mcpServerOf(profile string) (MCPServer, bool) {
	mcpRegistry.RLock()
	defer mcpRegistry.RUnlock()
	m, ok := mcpRegistry.servers[profile]
	return m, ok
}

func mcpRule(profile string) (*networkPreset, bool) {
	mcpRegistry.RLock()
	defer mcpRegistry.RUnlock()
	r, ok := mcpRegistry.rules[profile]
	return r, ok
}

// loadMCPServers registers the servers in the configuration (at start and
// after a reset), the earlier ones dropped.
func (s *Server) loadMCPServers() {
	mcpRegistry.Lock()
	for id := range mcpRegistry.servers {
		unregisterProfile(id)
	}
	clear(mcpRegistry.servers)
	clear(mcpRegistry.rules)
	mcpRegistry.Unlock()
	s.mu.Lock()
	list := slices.Clone(s.config.MCPServers)
	s.mu.Unlock()
	for _, m := range list {
		if _, err := registerMCPServer(m); err != nil {
			log.Printf("MCP server %s: %v", m.Provider, english(err))
		}
	}
}

// saveMCPServer keeps the server in iwato.json, replacing the provider's.
func (s *Server) saveMCPServer(m MCPServer) error {
	return s.updateConfig(func(c *Config) error {
		c.MCPServers = slices.DeleteFunc(slices.Clone(c.MCPServers), func(x MCPServer) bool { return x.Provider == m.Provider })
		c.MCPServers = append(c.MCPServers, m)
		slices.SortFunc(c.MCPServers, func(a, b MCPServer) int { return strings.Compare(a.Provider, b.Provider) })
		return nil
	})
}

func (s *Server) dropMCPServer(provider string) error {
	return s.updateConfig(func(c *Config) error {
		c.MCPServers = slices.DeleteFunc(slices.Clone(c.MCPServers), func(x MCPServer) bool { return x.Provider == provider })
		return nil
	})
}

// MCPView is a connected server for the page.
type MCPView struct {
	URL        string   `json:"url"`
	Guide      string   `json:"guide"`
	ReadTools  []string `json:"readTools"`
	OtherTools []string `json:"otherTools"`
	// AllowedTools: those the rule allows, of both.
	AllowedTools   []string `json:"allowedTools"`
	AllowedMethods []string `json:"allowedMethods"`
	ToolsError     string   `json:"toolsError,omitempty"`
	Scope          string   `json:"scope,omitempty"`
}

func (m MCPServer) view() *MCPView {
	return &MCPView{URL: m.URL, Guide: mcpGuide(m.Provider, m.URL, mcpVariable(m.Provider)), ReadTools: append([]string{}, m.ReadTools...),
		OtherTools: append([]string{}, m.OtherTools...), AllowedTools: append([]string{}, m.allowed()...), AllowedMethods: append([]string{}, m.AllowedMethods...), ToolsError: m.ToolsError, Scope: m.Scope}
}

// allowed is the tools the rule allows.
func (m MCPServer) allowed() []string {
	read := slices.DeleteFunc(slices.Clone(m.ReadTools), func(t string) bool { return slices.Contains(m.DeniedTools, t) })
	return slices.Concat(read, m.AllowedTools)
}

// mcpType is the page's entry for a new MCP server in the type selector.
var mcpType = providerProfile{ID: mcpTypeID, Label: "MCP サーバー (OAuth)", Group: groupAgent, OAuth: true, OAuthFlow: "mcp",
	Note: "リモートの MCP サーバーに URL で OAuth 接続します (dynamic client registration に対応したもの)。MCP_名前_TOKEN。サーバーが読み取り専用 (readOnlyHint) と示すツールだけを最初に許可します。",
	// tools=all: Atlassian lists every tool under its own name, not behind
	// its execute tools, which name the tool in their arguments (OpenShell
	// matches only the name of the tool called).
	Hint:        "Atlassian (Jira、Confluence) は https://mcp.atlassian.com/v2/mcp?tools=all です (URL の欄の候補にあります)。tools=all がないと、ほとんどのツールが execute 系のツールの中から呼ばれ、読み取りとして許可できません。",
	Credentials: []profileCredential{}}

// setMCPTools sets the tools the owner allows, the read ones included, and
// the methods beyond the core (POST /api/providers/NAME/tools {tools,
// methods}), and gives the sandboxes OpenShell has the provider attached to
// the new rule.
func (s *Server) setMCPTools(w http.ResponseWriter, r *http.Request, name string) {
	var body struct {
		Tools   []string `json:"tools"`
		Methods []string `json:"methods"`
	}
	if decode(w, r, &body) != nil {
		fail(w, 400, "invalid request")
		return
	}
	rt, ok := s.rt.(providerRuntime)
	if !ok {
		fail(w, 501, "providers unavailable")
		return
	}
	s.providerMu.Lock()
	defer s.providerMu.Unlock()
	m, ok := mcpServerOf(mcpProfileID(name))
	if !ok {
		failCode(w, 409, "oauth_not_mcp", map[string]any{"name": name}, name+" は URL で接続した MCP サーバーのプロバイダーではありません")
		return
	}
	others := []string{}
	for _, t := range body.Tools {
		// The rule can name only what strict_tool_names takes.
		if !slices.Contains(m.ReadTools, t) && !slices.Contains(m.OtherTools, t) || !mcpToolName.MatchString(t) {
			fail(w, 400, "unknown tool")
			return
		}
		if slices.Contains(m.OtherTools, t) {
			others = append(others, t)
		}
	}
	for _, method := range body.Methods {
		if !mcpMethodAllowed(method) {
			failCode(w, 400, "mcp_method_invalid", map[string]any{"method": truncate(method, 128)}, "method "+truncate(method, 128)+" は許可できません。名前をそのまま書いてください (* などは使えず、tools/call はツールで選びます)")
			return
		}
	}
	slices.Sort(others)
	m.AllowedTools = slices.Compact(others)
	m.AllowedMethods = slices.Compact(slices.Sorted(slices.Values(body.Methods)))
	m.DeniedTools = slices.DeleteFunc(slices.Clone(m.ReadTools), func(t string) bool { return slices.Contains(body.Tools, t) })
	if err := s.saveMCPServer(m); err != nil {
		failErr(w, 500, err)
		return
	}
	if _, err := registerMCPServer(m); err != nil {
		failErr(w, 500, err)
		return
	}
	ctx, cancel := timeout(s.ctx, 60*time.Second)
	defer cancel()
	_, attached, err := s.providerState(ctx, rt)
	if err != nil {
		fail(w, 409, safeCLIError(err))
		return
	}
	initial, err := providerInitialRules(mcpProfileID(name), name)
	if err != nil {
		failErr(w, 500, err)
		return
	}
	applied, failed, detail := []string{}, []string{}, ""
	for _, sb := range s.sandboxList() {
		if !slices.Contains(attached[sb.Name], name) {
			continue
		}
		stored, err := s.hasPolicy(ctx, sb)
		if err == nil && !stored {
			continue // its first start takes the tools as they are then
		}
		if err == nil {
			err = s.setProviderEndpoints(ctx, sb, name, initial)
		}
		if err != nil {
			log.Printf("provider %s: the tools for sandbox %s: %v", name, sb.Name, safeText(english(err)))
			failed, detail = append(failed, sb.Name), safeCLIError(err)
			continue
		}
		applied = append(applied, sb.Name)
	}
	if len(failed) > 0 {
		failCode(w, 409, "mcp_tools_apply_failed", map[string]any{"sandboxes": failed, "detail": detail}, "保存しましたが、サンドボックス "+strings.Join(failed, ", ")+" の規則には反映できませんでした (もう一度保存すると反映し直します): "+detail)
		return
	}
	jsonResponse(w, 200, map[string]any{"ok": true, "sandboxes": applied})
}

func (s *Server) setProviderEndpoints(ctx context.Context, sb Sandbox, provider string, want map[string]policy.Rule) error {
	rt, ok := s.rt.(providerPolicyRuntime)
	if !ok {
		return nil
	}
	defer s.lockPolicy(sb.Name)()
	change, err := rt.SetProviderEndpoints(ctx, sb, provider, want)
	if err != nil {
		return err
	}
	s.recordPolicyChange(sb.Name, change)
	return nil
}
