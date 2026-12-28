package policy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type yamlBindingDoc struct {
	Provider string `yaml:"provider"`
}

type yamlEndpointDoc struct {
	Host                         string                  `yaml:"host,omitempty"`
	Port                         uint32                  `yaml:"port,omitempty"`
	Ports                        []uint32                `yaml:"ports,omitempty,flow"`
	Path                         string                  `yaml:"path,omitempty"`
	Protocol                     string                  `yaml:"protocol,omitempty"`
	TLS                          string                  `yaml:"tls,omitempty"`
	Access                       string                  `yaml:"access,omitempty"`
	Enforcement                  string                  `yaml:"enforcement,omitempty"`
	Rules                        *[]yamlL7RuleDoc        `yaml:"rules,omitempty"`
	DenyRules                    *[]yamlMatchDoc         `yaml:"deny_rules,omitempty"`
	AllowedIPs                   []string                `yaml:"allowed_ips,omitempty,flow"`
	AllowEncodedSlash            bool                    `yaml:"allow_encoded_slash,omitempty"`
	WebsocketCredentialRewrite   bool                    `yaml:"websocket_credential_rewrite,omitempty"`
	RequestBodyCredentialRewrite bool                    `yaml:"request_body_credential_rewrite,omitempty"`
	AllowUninspectedCredentials  bool                    `yaml:"allow_uninspected_credentials,omitempty"`
	PersistedQueries             string                  `yaml:"persisted_queries,omitempty"`
	GraphqlPersistedQueries      map[string]yamlGQLOpDoc `yaml:"graphql_persisted_queries,omitempty"`
	GraphqlMaxBodyBytes          uint32                  `yaml:"graphql_max_body_bytes,omitempty"`
	JSONRPCMaxBodyBytes          uint32                  `yaml:"json_rpc_max_body_bytes,omitempty"`
	MCP                          *yamlMCPDoc             `yaml:"mcp,omitempty"`
	CredentialSigning            string                  `yaml:"credential_signing,omitempty"`
	SigningService               string                  `yaml:"signing_service,omitempty"`
	SigningRegion                string                  `yaml:"signing_region,omitempty"`
	CredentialBinding            *yamlBindingDoc         `yaml:"credential_binding,omitempty"`
	AdvisorProposed              bool                    `yaml:"advisor_proposed,omitempty"`
}

type yamlL7RuleDoc struct {
	Allow *yamlMatchDoc `yaml:"allow,omitempty,flow"`
}

type yamlMatchDoc struct {
	Method        string                    `yaml:"method,omitempty"`
	Path          string                    `yaml:"path,omitempty"`
	Command       string                    `yaml:"command,omitempty"`
	Query         map[string]yamlMatcherDoc `yaml:"query,omitempty"`
	OperationType string                    `yaml:"operation_type,omitempty"`
	OperationName string                    `yaml:"operation_name,omitempty"`
	Fields        []string                  `yaml:"fields,omitempty,flow"`
	Params        map[string]yamlMatcherDoc `yaml:"params,omitempty"`
	Tool          *yamlMatcherDoc           `yaml:"tool,omitempty"`
}

type yamlGQLOpDoc struct {
	OperationType string   `yaml:"operation_type,omitempty"`
	OperationName string   `yaml:"operation_name,omitempty"`
	Fields        []string `yaml:"fields,omitempty,flow"`
}

type yamlMCPDoc struct {
	Versions                []string `yaml:"versions,omitempty,flow"`
	StrictToolNames         *bool    `yaml:"strict_tool_names,omitempty"`
	AllowAllKnownMCPMethods *bool    `yaml:"allow_all_known_mcp_methods,omitempty"`
}

type yamlMatcherDoc struct {
	Glob string
	Any  []string
}

func (m *yamlMatcherDoc) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&m.Glob)
	}
	return decodeStrictYAMLMap(n, map[string]any{"glob": &m.Glob, "any": &m.Any})
}

type yamlBinaryDoc struct{ Path string }

func (b *yamlBinaryDoc) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&b.Path)
	}
	return decodeStrictYAMLMap(n, map[string]any{"path": &b.Path})
}

func decodeStrictYAMLMap(n *yaml.Node, fields map[string]any) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: expected string or mapping", n.Line)
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		dst, ok := fields[k.Value]
		if !ok {
			return fmt.Errorf("line %d: unknown field %s", k.Line, k.Value)
		}
		if err := v.Decode(dst); err != nil {
			return err
		}
	}
	return nil
}

func (e yamlEndpointDoc) toEndpoint() (Endpoint, error) {
	if e.Host == "" && len(e.AllowedIPs) == 0 {
		return Endpoint{}, errors.New("missing host")
	}
	tlsMode, err := parseTLSMode(e.TLS)
	if err != nil {
		return Endpoint{}, err
	}
	access, err := parseAccessPreset(e.Access)
	if err != nil {
		return Endpoint{}, err
	}
	enf, err := parseEnforcementMode(e.Enforcement)
	if err != nil {
		return Endpoint{}, err
	}
	ep := Endpoint{
		Host:                         e.Host,
		Port:                         e.Port,
		Ports:                        slices.Clone(e.Ports),
		Path:                         e.Path,
		Protocol:                     e.Protocol,
		TLS:                          tlsMode,
		Access:                       access,
		Enforcement:                  enf,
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
		AdvisorProposed:              e.AdvisorProposed,
	}
	if len(ep.Ports) == 0 && ep.Port != 0 {
		ep.Ports = []uint32{ep.Port}
	}
	if len(ep.Ports) > 0 && ep.Port == 0 {
		ep.Port = ep.Ports[0]
	}
	if e.CredentialBinding != nil {
		if e.CredentialBinding.Provider == "" {
			return Endpoint{}, errors.New("credential_binding missing provider")
		}
		ep.CredentialBinding = &CredentialBinding{Provider: e.CredentialBinding.Provider}
	}
	if e.Rules != nil {
		if len(*e.Rules) == 0 {
			return Endpoint{}, errors.New("rules list cannot be empty")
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
			return Endpoint{}, errors.New("deny_rules list cannot be empty")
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

func (m yamlMatchDoc) toL7Allow() (L7Allow, error) {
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
			return L7Allow{}, errors.New("MCP rules cannot set both tool and params.name")
		}
		if a.Params == nil {
			a.Params = map[string]QueryMatcher{}
		}
		a.Params["name"] = QueryMatcher{Glob: m.Tool.Glob, Any: slices.Clone(m.Tool.Any)}
	}
	return a, nil
}

// --- Provider Profile YAML Parser (pure Go, zero protobufs) ---

type yamlProfileDoc struct {
	ID               string              `yaml:"id"`
	ResourceVersion  uint64              `yaml:"resource_version,omitempty"`
	Annotations      map[string]string   `yaml:"annotations,omitempty"`
	DisplayName      string              `yaml:"display_name"`
	Description      string              `yaml:"description,omitempty"`
	Category         string              `yaml:"category,omitempty"`
	Credentials      []yamlCredentialDoc `yaml:"credentials,omitempty"`
	Endpoints        []yamlEndpointDoc   `yaml:"endpoints,omitempty"`
	Binaries         []yamlBinaryDoc     `yaml:"binaries,omitempty"`
	InferenceCapable bool                `yaml:"inference_capable,omitempty"`
	Discovery        *struct {
		Credentials []string `yaml:"credentials,omitempty"`
	} `yaml:"discovery,omitempty"`
	Source string `yaml:"source,omitempty"`
	Scope  string `yaml:"scope,omitempty"`
}

type yamlCredentialDoc struct {
	Name         string          `yaml:"name"`
	Description  string          `yaml:"description,omitempty"`
	EnvVars      []string        `yaml:"env_vars,omitempty"`
	Required     bool            `yaml:"required,omitempty"`
	AuthStyle    string          `yaml:"auth_style,omitempty"`
	HeaderName   string          `yaml:"header_name,omitempty"`
	QueryParam   string          `yaml:"query_param,omitempty"`
	Refresh      *yamlRefreshDoc `yaml:"refresh,omitempty"`
	PathTemplate string          `yaml:"path_template,omitempty"`
	TokenGrant   map[string]any  `yaml:"token_grant,omitempty"`
}

type yamlRefreshDoc struct {
	Strategy             string            `yaml:"strategy,omitempty"`
	TokenURL             string            `yaml:"token_url,omitempty"`
	Scopes               []string          `yaml:"scopes,omitempty"`
	RefreshBeforeSeconds int64             `yaml:"refresh_before_seconds,omitempty"`
	RefreshBefore        string            `yaml:"refresh_before,omitempty"`
	MaxLifetimeSeconds   int64             `yaml:"max_lifetime_seconds,omitempty"`
	MaxLifetime          string            `yaml:"max_lifetime,omitempty"`
	Material             []yamlMaterialDoc `yaml:"material,omitempty"`
	AdditionalOutputs    []yamlOutputDoc   `yaml:"additional_outputs,omitempty"`
}

type yamlMaterialDoc struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description,omitempty"`
	Required    bool   `yaml:"required,omitempty"`
	Secret      bool   `yaml:"secret,omitempty"`
}

type yamlOutputDoc struct {
	Output     string `yaml:"output"`
	Credential string `yaml:"credential"`
}

// ParseProfileYAML parses a provider profile YAML (profiles/*.yaml) into a
// pure-Go Profile struct with strict field checking.
func ParseProfileYAML(data []byte) (*Profile, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var doc yamlProfileDoc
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
	for i, cd := range doc.Credentials {
		if cd.Name == "" {
			return nil, fmt.Errorf("credentials[%d]: missing name", i)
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
			for _, m := range r.Material {
				if m.Name == "" {
					return nil, errors.New("refresh.material: missing name")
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
		ep, err := ed.toEndpoint()
		if err != nil {
			return nil, fmt.Errorf("endpoints[%d]: %w", i, err)
		}
		p.Endpoints = append(p.Endpoints, ep)
	}
	for i, b := range doc.Binaries {
		if b.Path == "" {
			return nil, fmt.Errorf("binaries[%d]: missing path", i)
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
	num, ok := strings.CutSuffix(s, "s")
	if !ok || num == "" {
		return 0, fmt.Errorf("%s: invalid duration %q", field, s)
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid duration %q", field, s)
	}
	return time.Duration(f * float64(time.Second)), nil
}

func parseTLSMode(s string) (TLSMode, error) {
	switch s {
	case "":
		return TLSModeUnspecified, nil
	case "skip":
		return TLSModeSkip, nil
	case "terminate":
		return TLSModeTerminate, nil
	case "passthrough":
		return TLSModePassthrough, nil
	default:
		return 0, fmt.Errorf("unknown tls %q", s)
	}
}

func parseAccessPreset(s string) (AccessPreset, error) {
	switch s {
	case "":
		return AccessUnspecified, nil
	case "read-only":
		return AccessReadOnly, nil
	case "read-write":
		return AccessReadWrite, nil
	case "full":
		return AccessFull, nil
	default:
		return 0, fmt.Errorf("unknown access %q", s)
	}
}

func parseEnforcementMode(s string) (EnforcementMode, error) {
	switch s {
	case "":
		return EnforcementUnspecified, nil
	case "enforce":
		return EnforcementEnforce, nil
	case "audit":
		return EnforcementAudit, nil
	default:
		return 0, fmt.Errorf("unknown enforcement %q", s)
	}
}
