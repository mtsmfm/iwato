// Package policy defines Iwato's network policy value types (ADR 0052).
// During Phase 1 of the OpenShell exit, these alias OpenShell's value structs
// so migrated internal/app files drop direct sdk-go imports with zero
// behavior change before switching to standalone structs.
package policy

import (
	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"
)

type (
	SandboxPolicy     = v1.SandboxPolicy
	Rule              = v1.NetworkPolicyRule
	Endpoint          = v1.PolicyNetworkEndpoint
	Binary            = v1.PolicyNetworkBinary
	L7Rule            = v1.L7Rule
	L7Allow           = v1.L7Allow
	L7DenyRule        = v1.L7DenyRule
	QueryMatcher      = v1.L7QueryMatcher
	GraphQLOperation  = v1.GraphqlOperation
	MCPOptions        = types.McpOptions
	CredentialBinding = types.NetworkCredentialBinding

	TLSMode         = v1.NetworkTLSMode
	EnforcementMode = v1.NetworkEnforcementMode
	AccessPreset    = v1.NetworkAccessPreset
)

const (
	TLSModeUnspecified = v1.NetworkTLSModeUnspecified
	TLSModeTerminate   = v1.NetworkTLSModeTerminate
	TLSModeSkip        = v1.NetworkTLSModeSkip
	TLSModePassthrough = v1.NetworkTLSModePassthrough

	EnforcementUnspecified = v1.NetworkEnforcementModeUnspecified
	EnforcementAudit       = v1.NetworkEnforcementModeAudit
	EnforcementEnforce     = v1.NetworkEnforcementModeEnforce

	AccessUnspecified = v1.NetworkAccessPresetUnspecified
	AccessReadOnly    = v1.NetworkAccessPresetReadOnly
	AccessReadWrite   = v1.NetworkAccessPresetReadWrite
	AccessFull        = v1.NetworkAccessPresetFull
)
