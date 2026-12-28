// Package policy defines Iwato's network policy value types, YAML parsers,
// immutable PolicySnapshot compiler, 7-stage L7 evaluator, post-DNS IP guard,
// and slot-based AttachmentID credential substitutor (ADR 0052).
package policy

import (
	"time"

	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

// Policy rule value types. While OpenShell remains in internal/app until the
// one-shot cutover PR, these alias sdk-go's dependency-free value structs
// (which carry zero gRPC or protobuf dependencies); at cutover they become
// standalone struct declarations with identical fields.
type (
	SandboxPolicy     = types.SandboxPolicy
	Rule              = types.NetworkPolicyRule
	Endpoint          = types.PolicyNetworkEndpoint
	Binary            = types.PolicyNetworkBinary
	L7Rule            = types.L7Rule
	L7Allow           = types.L7Allow
	L7DenyRule        = types.L7DenyRule
	QueryMatcher      = types.L7QueryMatcher
	GraphQLOperation  = types.GraphqlOperation
	MCPOptions        = types.McpOptions
	CredentialBinding = types.NetworkCredentialBinding

	Chunk          = types.PolicyChunk // a proposal
	MergeOperation = types.PolicyMergeOperation
	AddRule        = types.AddNetworkRule
	RemoveRule     = types.RemoveNetworkRule
	RemoveEndpoint = types.RemoveNetworkEndpoint
	RemoveBinary   = types.RemoveNetworkBinary
	AddAllowRules  = types.AddAllowRules
	AddDenyRules   = types.AddDenyRules
	Status         = types.PolicyStatusResult
	Revision       = types.SandboxPolicyRevision

	TLSMode         = types.NetworkTLSMode
	EnforcementMode = types.NetworkEnforcementMode
	AccessPreset    = types.NetworkAccessPreset
)

const (
	TLSModeUnspecified = types.NetworkTLSModeUnspecified
	TLSModeSkip        = types.NetworkTLSModeSkip
	TLSModeTerminate   = types.NetworkTLSModeTerminate
	TLSModePassthrough = types.NetworkTLSModePassthrough

	EnforcementUnspecified = types.NetworkEnforcementModeUnspecified
	EnforcementEnforce     = types.NetworkEnforcementModeEnforce
	EnforcementAudit       = types.NetworkEnforcementModeAudit

	LoadStatusPending = types.PolicyLoadStatusPending
	LoadStatusLoaded  = types.PolicyLoadStatusLoaded
	LoadStatusFailed  = types.PolicyLoadStatusFailed

	AccessUnspecified = types.NetworkAccessPresetUnspecified
	AccessReadOnly    = types.NetworkAccessPresetReadOnly
	AccessReadWrite   = types.NetworkAccessPresetReadWrite
	AccessFull        = types.NetworkAccessPresetFull
)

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

// Profile is a pure-Go provider profile parsed from profiles/*.yaml without
// OpenShell protobuf dependencies.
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
