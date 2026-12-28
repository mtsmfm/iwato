package policy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Endpoints and provider profiles as YAML, in OpenShell's format. Unknown fields
// are errors.

type ProfileDoc struct {
	ID               string            `yaml:"id"`
	ResourceVersion  uint64            `yaml:"resource_version,omitempty"`
	Annotations      map[string]string `yaml:"annotations,omitempty"`
	DisplayName      string            `yaml:"display_name"`
	Description      string            `yaml:"description,omitempty"`
	Category         string            `yaml:"category,omitempty"`
	Credentials      []CredentialDoc   `yaml:"credentials,omitempty"`
	Endpoints        []EndpointDoc     `yaml:"endpoints,omitempty"`
	Binaries         []BinaryDoc       `yaml:"binaries,omitempty"`
	InferenceCapable bool              `yaml:"inference_capable,omitempty"`
	Discovery        *DiscoveryDoc     `yaml:"discovery,omitempty"`
	Source           string            `yaml:"source,omitempty"`
	Scope            string            `yaml:"scope,omitempty"`
}

type CredentialDoc struct {
	Name         string         `yaml:"name"`
	Description  string         `yaml:"description,omitempty"`
	EnvVars      []string       `yaml:"env_vars,omitempty,flow"`
	Required     bool           `yaml:"required,omitempty"`
	AuthStyle    string         `yaml:"auth_style,omitempty"`
	HeaderName   string         `yaml:"header_name,omitempty"`
	QueryParam   string         `yaml:"query_param,omitempty"`
	Refresh      *RefreshDoc    `yaml:"refresh,omitempty"`
	PathTemplate string         `yaml:"path_template,omitempty"`
	TokenGrant   map[string]any `yaml:"token_grant,omitempty"`
}

type RefreshDoc struct {
	Strategy             string        `yaml:"strategy,omitempty"`
	TokenURL             string        `yaml:"token_url,omitempty"`
	Scopes               []string      `yaml:"scopes,omitempty,flow"`
	RefreshBeforeSeconds int64         `yaml:"refresh_before_seconds,omitempty"`
	RefreshBefore        string        `yaml:"refresh_before,omitempty"`
	MaxLifetimeSeconds   int64         `yaml:"max_lifetime_seconds,omitempty"`
	MaxLifetime          string        `yaml:"max_lifetime,omitempty"`
	Material             []MaterialDoc `yaml:"material,omitempty"`
	AdditionalOutputs    []OutputDoc   `yaml:"additional_outputs,omitempty"`
}

type MaterialDoc struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description,omitempty"`
	Required    bool   `yaml:"required,omitempty"`
	Secret      bool   `yaml:"secret,omitempty"`
}

type OutputDoc struct {
	Output     string `yaml:"output"`
	Credential string `yaml:"credential"`
}

type DiscoveryDoc struct {
	Credentials []string `yaml:"credentials,omitempty,flow"`
}

type EndpointDoc struct {
	Host     string   `yaml:"host"`
	Port     uint32   `yaml:"port,omitempty"`
	Ports    []uint32 `yaml:"ports,omitempty,flow"`
	Path     string   `yaml:"path,omitempty"`
	Protocol string   `yaml:"protocol,omitempty"`
	TLS      string   `yaml:"tls,omitempty"`
	Access   string   `yaml:"access,omitempty"`
	// Enforcement is enforce or audit.
	Enforcement string `yaml:"enforcement,omitempty"`
	// Rules and DenyRules are pointers: a present but empty list is an
	// error (OpenShell: it would deny everything, or nothing).
	Rules                        *[]RuleDoc              `yaml:"rules,omitempty"`
	DenyRules                    *[]MatchDoc             `yaml:"deny_rules,omitempty"`
	AllowedIPs                   []string                `yaml:"allowed_ips,omitempty,flow"`
	AllowEncodedSlash            bool                    `yaml:"allow_encoded_slash,omitempty"`
	WebsocketCredentialRewrite   bool                    `yaml:"websocket_credential_rewrite,omitempty"`
	RequestBodyCredentialRewrite bool                    `yaml:"request_body_credential_rewrite,omitempty"`
	AllowUninspectedCredentials  bool                    `yaml:"allow_uninspected_credentials,omitempty"`
	PersistedQueries             string                  `yaml:"persisted_queries,omitempty"`
	GraphqlPersistedQueries      map[string]GraphQLOpDoc `yaml:"graphql_persisted_queries,omitempty"`
	GraphqlMaxBodyBytes          uint32                  `yaml:"graphql_max_body_bytes,omitempty"`
	JSONRPCMaxBodyBytes          uint32                  `yaml:"json_rpc_max_body_bytes,omitempty"`
	MCP                          *MCPDoc                 `yaml:"mcp,omitempty"`
	CredentialSigning            string                  `yaml:"credential_signing,omitempty"`
	SigningService               string                  `yaml:"signing_service,omitempty"`
	SigningRegion                string                  `yaml:"signing_region,omitempty"`
}

type RuleDoc struct {
	Allow *MatchDoc `yaml:"allow,omitempty,flow"`
}

// MatchDoc is an allow rule or a deny rule (the same fields).
type MatchDoc struct {
	Method        string                `yaml:"method,omitempty"`
	Path          string                `yaml:"path,omitempty"`
	Command       string                `yaml:"command,omitempty"`
	Query         map[string]MatcherDoc `yaml:"query,omitempty"`
	OperationType string                `yaml:"operation_type,omitempty"`
	OperationName string                `yaml:"operation_name,omitempty"`
	Fields        []string              `yaml:"fields,omitempty,flow"`
	Params        map[string]MatcherDoc `yaml:"params,omitempty"`
	// Tool is params.name for MCP (input only).
	Tool *MatcherDoc `yaml:"tool,omitempty"`
}

type GraphQLOpDoc struct {
	OperationType string   `yaml:"operation_type,omitempty"`
	OperationName string   `yaml:"operation_name,omitempty"`
	Fields        []string `yaml:"fields,omitempty,flow"`
}

type MCPDoc struct {
	Versions                []string `yaml:"versions,omitempty,flow"`
	StrictToolNames         *bool    `yaml:"strict_tool_names,omitempty"`
	AllowAllKnownMCPMethods *bool    `yaml:"allow_all_known_mcp_methods,omitempty"`
}

// MatcherDoc is a glob as a string, or {glob, any}.
type MatcherDoc struct {
	Glob string
	Any  []string
}

func (m *MatcherDoc) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&m.Glob)
	}
	return strictMapping(n, map[string]any{"glob": &m.Glob, "any": &m.Any})
}

func (m MatcherDoc) MarshalYAML() (any, error) {
	if len(m.Any) == 0 {
		return m.Glob, nil
	}
	return struct {
		Glob string   `yaml:"glob,omitempty"`
		Any  []string `yaml:"any,flow"`
	}{m.Glob, m.Any}, nil
}

// BinaryDoc is a path, or {path}.
type BinaryDoc struct{ Path string }

func (b *BinaryDoc) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&b.Path)
	}
	return strictMapping(n, map[string]any{"path": &b.Path})
}

func (b BinaryDoc) MarshalYAML() (any, error) { return b.Path, nil }

// strictMapping decodes a mapping's keys into fields, refusing other keys
// (yaml.Node.Decode does not inherit the decoder's KnownFields).
func strictMapping(n *yaml.Node, fields map[string]any) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: expected a string or a mapping", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		dst, ok := fields[k.Value]
		if !ok {
			return fmt.Errorf("line %d: field %s not found", k.Line, k.Value)
		}
		if err := v.Decode(dst); err != nil {
			return err
		}
	}
	return nil
}

// The names of the enums, by value.
var (
	tlsNames         = []string{"", "skip", "terminate", "passthrough"}
	enforcementNames = []string{"", "enforce", "audit"}
	accessNames      = []string{"", "read-only", "read-write", "full"}
)

var refreshStrategies = []string{"", "static", "external", "oauth2_refresh_token", "oauth2_client_credentials", "google_service_account_jwt", "aws_sts_assume_role", "github_app_installation"}

func (e EndpointDoc) Endpoint() (Endpoint, error) {
	if e.Host == "" && len(e.AllowedIPs) == 0 {
		return Endpoint{}, errors.New("missing field host")
	}
	tlsMode := slices.Index(tlsNames, e.TLS)
	if tlsMode < 0 {
		return Endpoint{}, fmt.Errorf("unknown tls %q", e.TLS)
	}
	access := slices.Index(accessNames, e.Access)
	if access < 0 {
		return Endpoint{}, fmt.Errorf("unknown access %q (read-only, read-write or full)", e.Access)
	}
	enforcement := slices.Index(enforcementNames, e.Enforcement)
	if enforcement < 0 {
		return Endpoint{}, fmt.Errorf("unknown enforcement %q (enforce or audit)", e.Enforcement)
	}
	ep := Endpoint{
		Host:                         e.Host,
		Port:                         e.Port,
		Ports:                        slices.Clone(e.Ports),
		Path:                         e.Path,
		Protocol:                     e.Protocol,
		TLS:                          TLSMode(tlsMode),
		Access:                       AccessPreset(access),
		Enforcement:                  EnforcementMode(enforcement),
		AllowedIPs:                   slices.Clone(e.AllowedIPs),
		AllowEncodedSlash:            e.AllowEncodedSlash,
		WebsocketCredentialRewrite:   e.WebsocketCredentialRewrite,
		RequestBodyCredentialRewrite: e.RequestBodyCredentialRewrite,
		AllowUninspectedCredentials:  e.AllowUninspectedCredentials,
		PersistedQueries:             e.PersistedQueries,
		GraphqlMaxBodyBytes:          e.GraphqlMaxBodyBytes,
		JSONRPCMaxBodyBytes:          e.JSONRPCMaxBodyBytes,
		CredentialSigning:            e.CredentialSigning,
		SigningService:               e.SigningService,
		SigningRegion:                e.SigningRegion,
	}
	if len(ep.Ports) == 0 && ep.Port != 0 {
		ep.Ports = []uint32{ep.Port}
	}
	if len(ep.Ports) > 0 {
		ep.Port = ep.Ports[0]
	}
	if e.Rules != nil {
		if len(*e.Rules) == 0 {
			return Endpoint{}, errors.New("rules list cannot be empty (would deny all traffic); use access: full or remove rules")
		}
		for i, r := range *e.Rules {
			lr := L7Rule{}
			if r.Allow != nil {
				a, err := r.Allow.toL7Allow()
				if err != nil {
					return Endpoint{}, fmt.Errorf("rules[%d]: %w", i, err)
				}
				lr.Allow = &a
			}
			ep.Rules = append(ep.Rules, lr)
		}
	}
	if e.DenyRules != nil {
		if len(*e.DenyRules) == 0 {
			return Endpoint{}, errors.New("deny_rules list cannot be empty (would have no effect); remove it")
		}
		for i, d := range *e.DenyRules {
			a, err := d.toL7Allow()
			if err != nil {
				return Endpoint{}, fmt.Errorf("deny_rules[%d]: %w", i, err)
			}
			ep.DenyRules = append(ep.DenyRules, L7DenyRule(a))
		}
	}
	if len(e.GraphqlPersistedQueries) > 0 {
		ep.GraphqlPersistedQueries = make(map[string]GraphQLOperation, len(e.GraphqlPersistedQueries))
		for k, op := range e.GraphqlPersistedQueries {
			ep.GraphqlPersistedQueries[k] = GraphQLOperation{
				OperationType: op.OperationType,
				OperationName: op.OperationName,
				Fields:        slices.Clone(op.Fields),
			}
		}
	}
	if e.MCP != nil {
		ep.Mcp = &MCPOptions{
			Versions:                slices.Clone(e.MCP.Versions),
			StrictToolNames:         e.MCP.StrictToolNames,
			AllowAllKnownMcpMethods: e.MCP.AllowAllKnownMCPMethods,
		}
	}
	return ep, nil
}

func (m MatchDoc) toL7Allow() (L7Allow, error) {
	a := L7Allow{
		Method:        m.Method,
		Path:          m.Path,
		Command:       m.Command,
		OperationType: m.OperationType,
		OperationName: m.OperationName,
		Fields:        slices.Clone(m.Fields),
	}
	if len(m.Query) > 0 {
		a.Query = make(map[string]QueryMatcher, len(m.Query))
		for k, v := range m.Query {
			a.Query[k] = QueryMatcher{Glob: v.Glob, Any: slices.Clone(v.Any)}
		}
	}
	if len(m.Params) > 0 {
		a.Params = make(map[string]QueryMatcher, len(m.Params))
		for k, v := range m.Params {
			a.Params[k] = QueryMatcher{Glob: v.Glob, Any: slices.Clone(v.Any)}
		}
	}
	if m.Tool != nil {
		if _, dup := a.Params["name"]; dup {
			return L7Allow{}, errors.New("MCP rules must use either tool or params.name, not both")
		}
		if a.Params == nil {
			a.Params = map[string]QueryMatcher{}
		}
		a.Params["name"] = QueryMatcher{Glob: m.Tool.Glob, Any: slices.Clone(m.Tool.Any)}
	}
	return a, nil
}

// EndpointDocOf is e without its credential binding and advisor_proposed.
func EndpointDocOf(e Endpoint) EndpointDoc {
	d := EndpointDoc{Host: e.Host, Path: e.Path, Protocol: e.Protocol,
		TLS:         tlsNames[e.TLS],
		Access:      accessNames[e.Access],
		Enforcement: enforcementNames[e.Enforcement],
		AllowedIPs:  e.AllowedIPs, AllowEncodedSlash: e.AllowEncodedSlash, WebsocketCredentialRewrite: e.WebsocketCredentialRewrite,
		RequestBodyCredentialRewrite: e.RequestBodyCredentialRewrite, AllowUninspectedCredentials: e.AllowUninspectedCredentials,
		PersistedQueries: e.PersistedQueries, GraphqlMaxBodyBytes: e.GraphqlMaxBodyBytes, JSONRPCMaxBodyBytes: e.JSONRPCMaxBodyBytes,
		CredentialSigning: e.CredentialSigning, SigningService: e.SigningService, SigningRegion: e.SigningRegion}
	if ports := EffectivePorts(e); len(ports) == 1 {
		d.Port = ports[0]
	} else {
		d.Ports = ports
	}
	matchers := func(in map[string]QueryMatcher) map[string]MatcherDoc {
		if len(in) == 0 {
			return nil
		}
		out := map[string]MatcherDoc{}
		for k, m := range in {
			out[k] = MatcherDoc{Glob: m.Glob, Any: m.Any}
		}
		return out
	}
	if len(e.Rules) > 0 {
		rules := []RuleDoc{}
		for _, r := range e.Rules {
			rd := RuleDoc{}
			if a := r.Allow; a != nil {
				rd.Allow = &MatchDoc{Method: a.Method, Path: a.Path, Command: a.Command, Query: matchers(a.Query), OperationType: a.OperationType,
					OperationName: a.OperationName, Fields: a.Fields, Params: matchers(a.Params)}
			}
			rules = append(rules, rd)
		}
		d.Rules = &rules
	}
	if len(e.DenyRules) > 0 {
		deny := []MatchDoc{}
		for _, a := range e.DenyRules {
			deny = append(deny, MatchDoc{Method: a.Method, Path: a.Path, Command: a.Command, Query: matchers(a.Query), OperationType: a.OperationType,
				OperationName: a.OperationName, Fields: a.Fields, Params: matchers(a.Params)})
		}
		d.DenyRules = &deny
	}
	if len(e.GraphqlPersistedQueries) > 0 {
		d.GraphqlPersistedQueries = map[string]GraphQLOpDoc{}
		for k, op := range e.GraphqlPersistedQueries {
			d.GraphqlPersistedQueries[k] = GraphQLOpDoc{OperationType: op.OperationType, OperationName: op.OperationName, Fields: op.Fields}
		}
	}
	if m := e.Mcp; m != nil && (len(m.Versions) > 0 || m.StrictToolNames != nil || m.AllowAllKnownMcpMethods != nil) {
		d.MCP = &MCPDoc{Versions: m.Versions, StrictToolNames: m.StrictToolNames, AllowAllKnownMCPMethods: m.AllowAllKnownMcpMethods}
	}
	return d
}

// ParseProfileYAML parses a provider profile YAML (profiles/*.yaml) into a
// Profile with strict field checking.
func ParseProfileYAML(data []byte) (*Profile, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var doc ProfileDoc
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("a profile file holds one YAML document")
	}
	if doc.ID == "" {
		return nil, errors.New("missing field id")
	}
	if doc.DisplayName == "" {
		return nil, errors.New("missing field display_name")
	}
	p := &Profile{
		ID:               doc.ID,
		DisplayName:      doc.DisplayName,
		Description:      doc.Description,
		Category:         strings.ReplaceAll(strings.ToLower(strings.TrimSpace(doc.Category)), "-", "_"),
		Annotations:      maps.Clone(doc.Annotations),
		InferenceCapable: doc.InferenceCapable,
	}
	if p.Category == "" {
		p.Category = "other"
	}
	if !slices.Contains([]string{"other", "inference", "agent", "source_control", "messaging", "data", "knowledge"}, p.Category) {
		return nil, fmt.Errorf("unsupported provider profile category: %s", doc.Category)
	}
	for i, cd := range doc.Credentials {
		if cd.Name == "" {
			return nil, fmt.Errorf("credentials[%d]: missing field name", i)
		}
		if cd.AuthStyle == "path" || cd.PathTemplate != "" {
			return nil, fmt.Errorf("credential %s: a credential in the URL path is not supported yet", cd.Name)
		}
		pc := ProfileCredential{
			Name:        cd.Name,
			Description: cd.Description,
			EnvVars:     slices.Clone(cd.EnvVars),
			Required:    cd.Required,
			AuthStyle:   cd.AuthStyle,
			HeaderName:  cd.HeaderName,
			QueryParam:  cd.QueryParam,
			TokenGrant:  cd.TokenGrant != nil,
		}
		if r := cd.Refresh; r != nil {
			rb, err := parseProfileDur("refresh_before", r.RefreshBefore, r.RefreshBeforeSeconds)
			if err != nil {
				return nil, err
			}
			ml, err := parseProfileDur("max_lifetime", r.MaxLifetime, r.MaxLifetimeSeconds)
			if err != nil {
				return nil, err
			}
			rs := &RefreshSpec{
				Strategy:      strings.ReplaceAll(strings.ToLower(strings.TrimSpace(r.Strategy)), "-", "_"),
				TokenURL:      r.TokenURL,
				Scopes:        slices.Clone(r.Scopes),
				RefreshBefore: rb,
				MaxLifetime:   ml,
			}
			if !slices.Contains(refreshStrategies, rs.Strategy) {
				return nil, fmt.Errorf("unsupported provider refresh strategy: %s", r.Strategy)
			}
			for _, m := range r.Material {
				if m.Name == "" {
					return nil, errors.New("refresh.material: missing field name")
				}
				rs.Material = append(rs.Material, RefreshMaterial{
					Name:        m.Name,
					Description: m.Description,
					Required:    m.Required,
					Secret:      m.Secret,
				})
			}
			for _, o := range r.AdditionalOutputs {
				rs.AdditionalOutputs = append(rs.AdditionalOutputs, RefreshOutput{
					Output:     o.Output,
					Credential: o.Credential,
				})
			}
			pc.Refresh = rs
		}
		p.Credentials = append(p.Credentials, pc)
	}
	for i, ed := range doc.Endpoints {
		if ed.Host == "" {
			return nil, fmt.Errorf("endpoints[%d]: missing field host", i)
		}
		ep, err := ed.Endpoint()
		if err != nil {
			return nil, fmt.Errorf("endpoints[%d]: %w", i, err)
		}
		p.Endpoints = append(p.Endpoints, ep)
	}
	for i, b := range doc.Binaries {
		if b.Path == "" {
			return nil, fmt.Errorf("binaries[%d]: missing field path", i)
		}
		p.Binaries = append(p.Binaries, Binary{Path: b.Path})
	}
	if doc.Discovery != nil {
		p.Discovery = slices.Clone(doc.Discovery.Credentials)
	}
	return p, nil
}

func parseProfileDur(field, s string, seconds int64) (time.Duration, error) {
	if s != "" && seconds != 0 {
		return 0, fmt.Errorf("%s and %s_seconds are both set", field, field)
	}
	if s == "" {
		return time.Duration(seconds) * time.Second, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || strings.ContainsAny(strings.TrimSuffix(s, "s"), "hmnuµμ") {
		return 0, fmt.Errorf("%s: %q is not a duration like \"300s\"", field, s)
	}
	return d, nil
}
