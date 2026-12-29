package app

import (
	"context"
	"iwato/internal/policy"
	"sync"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
)

// gatewayReads keeps what one policy change has read from the gateway
// (the latest revision, the effective policy, the providers), so that its
// checks and the change itself read each once. A write through applyOps
// or ReplacePolicyRules forgets the sandbox's policy.
type gatewayReads struct {
	mu     sync.Mutex
	status map[string]*policy.Status
	config map[string]*v1.SandboxConfig
	// The providers and where they are attached (providerState).
	provRead bool
	provList []ProviderInfo
	attached map[string][]string
}

type gatewayReadsKey struct{}

// withGatewayReads starts keeping the reads made with the context.
func withGatewayReads(ctx context.Context) context.Context {
	return context.WithValue(ctx, gatewayReadsKey{}, &gatewayReads{status: map[string]*policy.Status{}, config: map[string]*v1.SandboxConfig{}})
}

func readsOf(ctx context.Context) *gatewayReads {
	r, _ := ctx.Value(gatewayReadsKey{}).(*gatewayReads)
	return r
}
