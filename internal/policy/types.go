// Package policy defines Iwato's network policy value types, YAML parsers,
// immutable PolicySnapshot compiler, 7-stage L7 evaluator, post-DNS IP guard,
// and slot-based AttachmentID credential substitutor (ADR 0052).
package policy

import "time"

// Rule is a network rule: which programs may reach which endpoints. The format and
// its meaning are OpenShell's.
type Rule struct {
	Name      string
	Endpoints []Endpoint
	Binaries  []Binary
}

type Binary struct{ Path string }

// Endpoint is one destination of a rule. Port is the first of Ports.
type Endpoint struct {
	Host                         string
	Port                         uint32
	Ports                        []uint32
	Path                         string
	Protocol                     string
	TLS                          TLSMode
	Enforcement                  EnforcementMode
	Access                       AccessPreset
	Rules                        []L7Rule
	DenyRules                    []L7DenyRule
	AllowedIPs                   []string
	AllowEncodedSlash            bool
	WebsocketCredentialRewrite   bool
	RequestBodyCredentialRewrite bool
	AllowUninspectedCredentials  bool
	PersistedQueries             string
	GraphqlPersistedQueries      map[string]GraphQLOperation
	GraphqlMaxBodyBytes          uint32
	JSONRPCMaxBodyBytes          uint32
	Mcp                          *MCPOptions
	CredentialSigning            string
	SigningService               string
	SigningRegion                string
	CredentialBinding            *CredentialBinding
	// AdvisorProposed: from a proposal, so its host alone does not open internal
	// addresses.
	AdvisorProposed bool
}

type CredentialBinding struct{ Provider string }

type L7Rule struct{ Allow *L7Allow }

type L7Allow struct {
	Method        string
	Path          string
	Command       string
	Query         map[string]QueryMatcher
	OperationType string
	OperationName string
	Fields        []string
	Params        map[string]QueryMatcher
}

type L7DenyRule L7Allow

type QueryMatcher struct {
	Glob string
	Any  []string
}

type MCPOptions struct {
	StrictToolNames         *bool
	AllowAllKnownMcpMethods *bool
	Versions                []string
}

type GraphQLOperation struct {
	OperationType string
	OperationName string
	Fields        []string
}

type (
	TLSMode         int
	EnforcementMode int
	AccessPreset    int
)

const (
	TLSModeUnspecified TLSMode = iota
	TLSModeSkip
	TLSModeTerminate
	TLSModePassthrough
)

const (
	EnforcementUnspecified EnforcementMode = iota
	EnforcementEnforce
	EnforcementAudit
)

const (
	AccessUnspecified AccessPreset = iota
	AccessReadOnly
	AccessReadWrite
	AccessFull
)

// Chunk is a proposal.
type Chunk struct {
	ID              string
	Status          string
	RuleName        string
	ProposedRule    *Rule
	Rationale       string
	CreatedAt       time.Time
	DecidedAt       time.Time
	RejectionReason string
}

// MergeOperation is one change of a policy: one of its fields is set.
type MergeOperation struct {
	AddRule        *AddRule
	RemoveEndpoint *RemoveEndpoint
	RemoveRule     *RemoveRule
	AddDenyRules   *AddDenyRules
	AddAllowRules  *AddAllowRules
	RemoveBinary   *RemoveBinary
}

type AddRule struct {
	RuleName string
	Rule     Rule
}

type RemoveEndpoint struct {
	RuleName string
	Host     string
	Port     uint32
}

type RemoveRule struct{ RuleName string }

type RemoveBinary struct {
	RuleName   string
	BinaryPath string
}

// L7RuleTarget is the endpoint an operation is on.
type L7RuleTarget struct {
	RuleName  string
	Host      string
	Ports     []uint32
	Path      *string
	Binaries  []Binary
	AnyBinary bool
}

type AddDenyRules struct {
	Target    *L7RuleTarget
	DenyRules []L7DenyRule
}

type AddAllowRules struct {
	Target *L7RuleTarget
	Rules  []L7Rule
}

// CredentialMode governs whether an admitted request may carry provider
// credential handles in declared authentication slots (ADR 0052).
type CredentialMode uint8

const (
	// CredentialModeForbidden rejects any request carrying an opaque credential
	// handle in a declared auth slot with HTTP 403 (used by unowned/open-network
	// and contextual grants).
	CredentialModeForbidden CredentialMode = iota
	// CredentialModeExplicit permits handles only for the provider explicitly
	// bound to the allowing host-naming endpoint.
	CredentialModeExplicit
)

func (m CredentialMode) String() string {
	switch m {
	case CredentialModeForbidden:
		return "forbidden"
	case CredentialModeExplicit:
		return "explicit"
	default:
		return "unknown"
	}
}

// InspectProtocol identifies the L7 protocol contract of an endpoint.
type InspectProtocol uint8

const (
	ProtoNone InspectProtocol = iota
	ProtoREST
	ProtoGraphQL
	ProtoWebSocket
	ProtoMCP
)

func (p InspectProtocol) String() string {
	switch p {
	case ProtoNone:
		return "l4"
	case ProtoREST:
		return "rest"
	case ProtoGraphQL:
		return "graphql"
	case ProtoWebSocket:
		return "websocket"
	case ProtoMCP:
		return "mcp"
	default:
		return "unknown"
	}
}

// Profile is a provider profile parsed from profiles/*.yaml.
type Profile struct {
	ID               string
	DisplayName      string
	Description      string
	Category         string
	Annotations      map[string]string
	Credentials      []ProfileCredential
	Endpoints        []Endpoint
	Binaries         []Binary
	Discovery        []string
	InferenceCapable bool
}

// ProfileCredential defines one named secret or attribute of a Profile and the
// HTTP/JSON slot where handles for it are resolved.
type ProfileCredential struct {
	Name        string
	Description string
	EnvVars     []string
	Required    bool
	AuthStyle   string // "bearer", "header", "basic", ""
	HeaderName  string
	QueryParam  string
	Refresh     *RefreshSpec
	TokenGrant  bool // it asks for a token exchange, which is not supported
}

// RefreshSpec describes OAuth or token refresh parameters on a ProfileCredential.
type RefreshSpec struct {
	Strategy          string
	TokenURL          string
	Scopes            []string
	RefreshBefore     time.Duration
	MaxLifetime       time.Duration
	Material          []RefreshMaterial
	AdditionalOutputs []RefreshOutput
}

type RefreshMaterial struct {
	Name        string
	Description string
	Required    bool
	Secret      bool
}

type RefreshOutput struct {
	Output     string
	Credential string
}

// EffectivePorts returns the deduplicated, sorted non-zero ports of e.
func EffectivePorts(e Endpoint) []uint32 {
	var out []uint32
	add := func(p uint32) {
		if p == 0 {
			return
		}
		for _, cur := range out {
			if cur == p {
				return
			}
		}
		out = append(out, p)
	}
	for _, p := range e.Ports {
		add(p)
	}
	if len(out) == 0 {
		add(e.Port)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
