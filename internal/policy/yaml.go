package policy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// PresetMeta holds metadata parsed from presets/*.yaml and presets/providers/*.yaml.
type PresetMeta struct {
	ID       string
	Label    string
	Note     string
	Default  bool
	Requires []string
	Params   []PresetParam
}

type PresetParam struct {
	Name    string
	Label   string
	Pattern string
}

type storePolicyDoc struct {
	Version         uint32                 `yaml:"version"`
	NetworkPolicies map[string]yamlRuleDoc `yaml:"network_policies"`
}

type presetFileDoc struct {
	ID              string                 `yaml:"id"`
	Label           string                 `yaml:"label"`
	Note            string                 `yaml:"note,omitempty"`
	Default         bool                   `yaml:"default,omitempty"`
	Requires        []string               `yaml:"requires,omitempty"`
	Params          []presetParamYAML      `yaml:"params,omitempty"`
	NetworkPolicies map[string]yamlRuleDoc `yaml:"network_policies"`
}

type presetParamYAML struct {
	Name        string `yaml:"name"`
	Label       string `yaml:"label"`
	Placeholder string `yaml:"placeholder,omitempty"`
	Pattern     string `yaml:"pattern"`
}

type yamlRuleDoc struct {
	Name      string            `yaml:"name,omitempty"`
	Endpoints []yamlEndpointDoc `yaml:"endpoints"`
	Binaries  []yamlBinaryDoc   `yaml:"binaries,omitempty"`
}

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

func (m yamlMatcherDoc) MarshalYAML() (any, error) {
	if len(m.Any) == 0 {
		return m.Glob, nil
	}
	return struct {
		Glob string   `yaml:"glob,omitempty"`
		Any  []string `yaml:"any,flow"`
	}{m.Glob, m.Any}, nil
}

type yamlBinaryDoc struct{ Path string }

func (b *yamlBinaryDoc) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&b.Path)
	}
	return decodeStrictYAMLMap(n, map[string]any{"path": &b.Path})
}

func (b yamlBinaryDoc) MarshalYAML() (any, error) { return b.Path, nil }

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

// ParsePolicyYAML parses a canonical policy.yaml document (as stored in
// policies/NAME.git) into pure-Go Rule values without protobuf dependencies.
func ParsePolicyYAML(data []byte) (map[string]Rule, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var doc storePolicyDoc
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("expected a single YAML document")
	}
	return convertYAMLRules(doc.NetworkPolicies)
}

// EncodePolicyYAML encodes version and rules into canonical policy.yaml bytes.
func EncodePolicyYAML(version uint32, rules map[string]Rule) ([]byte, error) {
	if version == 0 {
		version = 1
	}
	doc := storePolicyDoc{
		Version:         version,
		NetworkPolicies: map[string]yamlRuleDoc{},
	}
	for _, key := range slices.Sorted(maps.Keys(rules)) {
		r := rules[key]
		rd := yamlRuleDoc{
			Endpoints: make([]yamlEndpointDoc, 0, len(r.Endpoints)),
			Binaries:  make([]yamlBinaryDoc, 0, len(r.Binaries)),
		}
		for _, e := range r.Endpoints {
			rd.Endpoints = append(rd.Endpoints, toYAMLEndpointDoc(e))
		}
		for _, b := range r.Binaries {
			rd.Binaries = append(rd.Binaries, yamlBinaryDoc{Path: b.Path})
		}
		doc.NetworkPolicies[key] = rd
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ParsePresetYAML parses a preset or provider-rule YAML template, validating
// and substituting ${param} placeholders before decoding strict YAML.
func ParsePresetYAML(data []byte, params map[string]string) (PresetMeta, map[string]Rule, error) {
	// First pass: decode header/params after replacing ${name} with safe probe tokens if needed,
	// or substitute provided params directly after extracting param definitions.
	expanded := string(data)
	for k, v := range params {
		expanded = strings.ReplaceAll(expanded, "${"+k+"}", v)
	}
	dec := yaml.NewDecoder(strings.NewReader(expanded))
	dec.KnownFields(true)
	var doc presetFileDoc
	if err := dec.Decode(&doc); err != nil {
		return PresetMeta{}, nil, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return PresetMeta{}, nil, errors.New("expected a single YAML document")
	}
	meta := PresetMeta{
		ID:       doc.ID,
		Label:    doc.Label,
		Note:     doc.Note,
		Default:  doc.Default,
		Requires: slices.Clone(doc.Requires),
	}
	for _, p := range doc.Params {
		meta.Params = append(meta.Params, PresetParam{Name: p.Name, Label: p.Label, Pattern: p.Pattern})
		val, ok := params[p.Name]
		if !ok {
			return PresetMeta{}, nil, fmt.Errorf("missing preset parameter %q", p.Name)
		}
		re, err := regexp.Compile("^(?:" + p.Pattern + ")$")
		if err != nil || !re.MatchString(val) {
			return PresetMeta{}, nil, fmt.Errorf("parameter %q=%q does not match %s", p.Name, val, p.Pattern)
		}
	}
	rules, err := convertYAMLRules(doc.NetworkPolicies)
	if err != nil {
		return PresetMeta{}, nil, err
	}
	return meta, rules, nil
}

func convertYAMLRules(in map[string]yamlRuleDoc) (map[string]Rule, error) {
	out := make(map[string]Rule, len(in))
	for key, d := range in {
		if d.Name != "" && d.Name != key {
			return nil, fmt.Errorf("rule %s: name %q mismatches map key", key, d.Name)
		}
		r := Rule{Name: key}
		for _, b := range d.Binaries {
			r.Binaries = append(r.Binaries, Binary{Path: b.Path})
		}
		for i, ed := range d.Endpoints {
			ep, err := ed.toEndpoint()
			if err != nil {
				return nil, fmt.Errorf("rule %s endpoints[%d]: %w", key, i, err)
			}
			r.Endpoints = append(r.Endpoints, ep)
		}
		out[key] = r
	}
	return out, nil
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

func toYAMLEndpointDoc(e Endpoint) yamlEndpointDoc {
	d := yamlEndpointDoc{
		Host:                         e.Host,
		Path:                         e.Path,
		Protocol:                     e.Protocol,
		TLS:                          formatTLSMode(e.TLS),
		Access:                       formatAccessPreset(e.Access),
		Enforcement:                  formatEnforcementMode(e.Enforcement),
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
	if ports := EffectivePorts(e); len(ports) == 1 {
		d.Port = ports[0]
	} else {
		d.Ports = ports
	}
	if e.CredentialBinding != nil && e.CredentialBinding.Provider != "" {
		d.CredentialBinding = &yamlBindingDoc{Provider: e.CredentialBinding.Provider}
	}
	toM := func(in map[string]QueryMatcher) map[string]yamlMatcherDoc {
		if len(in) == 0 {
			return nil
		}
		out := make(map[string]yamlMatcherDoc, len(in))
		for k, v := range in {
			out[k] = yamlMatcherDoc{Glob: v.Glob, Any: slices.Clone(v.Any)}
		}
		return out
	}
	if len(e.Rules) > 0 {
		rules := make([]yamlL7RuleDoc, 0, len(e.Rules))
		for _, r := range e.Rules {
			var rd yamlL7RuleDoc
			if a := r.Allow; a != nil {
				rd.Allow = &yamlMatchDoc{
					Method: a.Method, Path: a.Path, Command: a.Command,
					Query: toM(a.Query), OperationType: a.OperationType,
					OperationName: a.OperationName, Fields: slices.Clone(a.Fields),
					Params: toM(a.Params),
				}
			}
			rules = append(rules, rd)
		}
		d.Rules = &rules
	}
	if len(e.DenyRules) > 0 {
		denies := make([]yamlMatchDoc, 0, len(e.DenyRules))
		for _, a := range e.DenyRules {
			denies = append(denies, yamlMatchDoc{
				Method: a.Method, Path: a.Path, Command: a.Command,
				Query: toM(a.Query), OperationType: a.OperationType,
				OperationName: a.OperationName, Fields: slices.Clone(a.Fields),
				Params: toM(a.Params),
			})
		}
		d.DenyRules = &denies
	}
	if len(e.GraphqlPersistedQueries) > 0 {
		d.GraphqlPersistedQueries = make(map[string]yamlGQLOpDoc, len(e.GraphqlPersistedQueries))
		for k, op := range e.GraphqlPersistedQueries {
			d.GraphqlPersistedQueries[k] = yamlGQLOpDoc{
				OperationType: op.OperationType,
				OperationName: op.OperationName,
				Fields:        slices.Clone(op.Fields),
			}
		}
	}
	if m := e.Mcp; m != nil && (len(m.Versions) > 0 || m.StrictToolNames != nil || m.AllowAllKnownMcpMethods != nil) {
		d.MCP = &yamlMCPDoc{
			Versions:                slices.Clone(m.Versions),
			StrictToolNames:         m.StrictToolNames,
			AllowAllKnownMCPMethods: m.AllowAllKnownMcpMethods,
		}
	}
	return d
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
		pc := ProfileCredential{
			Name:         cd.Name,
			Description:  cd.Description,
			EnvVars:      slices.Clone(cd.EnvVars),
			Required:     cd.Required,
			AuthStyle:    cd.AuthStyle,
			HeaderName:   cd.HeaderName,
			QueryParam:   cd.QueryParam,
			PathTemplate: cd.PathTemplate,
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

func formatTLSMode(m TLSMode) string {
	switch m {
	case TLSModeSkip:
		return "skip"
	case TLSModeTerminate:
		return "terminate"
	case TLSModePassthrough:
		return "passthrough"
	default:
		return ""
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

func formatAccessPreset(a AccessPreset) string {
	switch a {
	case AccessReadOnly:
		return "read-only"
	case AccessReadWrite:
		return "read-write"
	case AccessFull:
		return "full"
	default:
		return ""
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

func formatEnforcementMode(m EnforcementMode) string {
	switch m {
	case EnforcementEnforce:
		return "enforce"
	case EnforcementAudit:
		return "audit"
	default:
		return ""
	}
}
