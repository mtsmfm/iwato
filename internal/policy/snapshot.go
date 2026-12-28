package policy

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
)

const OpenNetworkRuleName = "iwato_open_network"

// SnapshotOptions configures optional instance-level constraints compiled into
// an immutable Snapshot.
type SnapshotOptions struct {
	Revision       uint64
	ForbiddenAddrs []netip.AddrPort // e.g. Iwato's own admin / local ingress port
}

// Snapshot is an immutable, pre-compiled network policy ready for lock-free
// concurrent evaluation across active proxy streams and UI previews (ADR 0052).
type Snapshot struct {
	revision       uint64
	openNetwork    bool
	forbiddenAddrs []netip.AddrPort
	hostEndpoints  []compiledEndpoint // Host != ""
	ipEndpoints    []compiledEndpoint // Host == "" && !openNetwork
}

type compiledEndpoint struct {
	ruleName                     string
	binaries                     []PathMatcher
	anyBinary                    bool
	hostMatcher                  HostMatcher
	ports                        []uint32
	hasEndpointPath              bool
	endpointPath                 PathMatcher
	pathSpecificity              int
	protocol                     InspectProtocol
	tlsSkip                      bool
	auditOnly                    bool
	access                       AccessPreset
	allows                       []compiledL7Rule
	denies                       []compiledL7Rule
	explicitAllowedIPs           []netip.Prefix
	allowEncodedSlash            bool
	websocketCredentialRewrite   bool
	requestBodyCredentialRewrite bool
	persistedQueriesMode         string
	graphqlPersisted             map[string]GraphQLOperation
	graphqlMaxBodyBytes          uint32
	jsonRPCMaxBodyBytes          uint32
	mcpVersions                  []string
	mcpStrictToolNames           bool
	mcpAllowAllKnownMethods      bool
	boundProvider                string
}

type compiledL7Rule struct {
	rawMethod     string      // JSON-RPC and MCP method, in its own case
	rpcMethod     PathMatcher // rawMethod as MCP's glob
	method        string      // uppercase or "*" or "" for HTTP / WebSocket
	hasPath       bool
	path          PathMatcher
	command       string
	query         map[string][]PathMatcher
	operationType string
	operationName []PathMatcher
	fields        []PathMatcher
	params        map[string][]PathMatcher
}

// CompileSnapshot compiles a sandbox's network_policies map into an immutable
// Snapshot. Invalid globs or CIDRs return an error so broken rules fail closed.
func CompileSnapshot(rules map[string]Rule, opts SnapshotOptions) (*Snapshot, error) {
	snap := &Snapshot{
		revision:       opts.Revision,
		forbiddenAddrs: slices.Clone(opts.ForbiddenAddrs),
	}

	for _, key := range slices.Sorted(maps.Keys(rules)) {
		r := rules[key]
		ruleName := r.Name
		if ruleName == "" {
			ruleName = key
		}
		if ruleName == OpenNetworkRuleName {
			snap.openNetwork = true
			continue
		}
		anyBin := false // without binaries no program is allowed, as in OpenShell
		var binMatchers []PathMatcher
		for _, b := range r.Binaries {
			if b.Path == "" || b.Path == "/**" || b.Path == "**" {
				anyBin = true
				binMatchers = nil
				break
			}
			bm, err := CompileRuleGlob(b.Path, '/')
			if err != nil {
				return nil, fmt.Errorf("rule %s binary %q: %w", ruleName, b.Path, err)
			}
			binMatchers = append(binMatchers, bm)
		}

		for idx, e := range r.Endpoints {
			ports := EffectivePorts(e)
			if len(ports) == 0 {
				continue
			}
			proto, err := parseInspectProtocol(e.Protocol)
			if err != nil {
				return nil, fmt.Errorf("rule %s endpoints[%d]: %w", ruleName, idx, err)
			}
			ce := compiledEndpoint{
				ruleName:                     ruleName,
				binaries:                     binMatchers,
				anyBinary:                    anyBin,
				hostMatcher:                  CompileHostGlob(e.Host),
				ports:                        ports,
				protocol:                     proto,
				tlsSkip:                      e.TLS == TLSModeSkip,
				auditOnly:                    e.Enforcement == EnforcementAudit || (e.Enforcement == EnforcementUnspecified && proto != ProtoNone),
				access:                       e.Access,
				allowEncodedSlash:            e.AllowEncodedSlash,
				websocketCredentialRewrite:   e.WebsocketCredentialRewrite,
				requestBodyCredentialRewrite: e.RequestBodyCredentialRewrite,
				persistedQueriesMode:         strings.ToLower(strings.TrimSpace(e.PersistedQueries)),
				graphqlMaxBodyBytes:          e.GraphqlMaxBodyBytes,
				jsonRPCMaxBodyBytes:          e.JSONRPCMaxBodyBytes,
				mcpStrictToolNames:           true,
			}
			if e.CredentialBinding != nil {
				ce.boundProvider = strings.TrimSpace(e.CredentialBinding.Provider)
				if ce.auditOnly && ce.boundProvider != "" {
					return nil, fmt.Errorf("rule %s endpoints[%d]: audit-mode endpoint cannot bind provider %q", ruleName, idx, ce.boundProvider)
				}
			}
			if e.Path != "" {
				pm, err := CompileEndpointPath(e.Path)
				if err != nil {
					return nil, fmt.Errorf("rule %s endpoints[%d] path %q: %w", ruleName, idx, e.Path, err)
				}
				ce.hasEndpointPath = true
				ce.endpointPath = pm
				ce.pathSpecificity = countPathSpecificity(e.Path)
			}
			if len(e.AllowedIPs) > 0 {
				prefixes, err := ParseAllowedPrefixes(e.AllowedIPs)
				if err != nil {
					return nil, fmt.Errorf("rule %s endpoints[%d]: %w", ruleName, idx, err)
				}
				ce.explicitAllowedIPs = prefixes
			}
			// Writing a rule for an IP address grants that address, private or not;
			// approving a proposal for one does not (as OpenShell).
			if _, isIP, ip, err := NormalizeHost(e.Host); err == nil && isIP && !e.AdvisorProposed {
				ce.explicitAllowedIPs = append(ce.explicitAllowedIPs, netip.PrefixFrom(ip.Unmap(), ip.Unmap().BitLen()))
			}
			if len(e.GraphqlPersistedQueries) > 0 {
				ce.graphqlPersisted = make(map[string]GraphQLOperation, len(e.GraphqlPersistedQueries))
				for h, op := range e.GraphqlPersistedQueries {
					ce.graphqlPersisted[strings.ToLower(h)] = op
				}
			}
			if e.Mcp != nil {
				if len(e.Mcp.Versions) > 0 {
					ce.mcpVersions = slices.Clone(e.Mcp.Versions)
				}
				if e.Mcp.StrictToolNames != nil {
					ce.mcpStrictToolNames = *e.Mcp.StrictToolNames
				}
				if e.Mcp.AllowAllKnownMcpMethods != nil {
					ce.mcpAllowAllKnownMethods = *e.Mcp.AllowAllKnownMcpMethods
				}
			}
			if proto == ProtoMCP && len(ce.mcpVersions) == 0 {
				ce.mcpVersions = []string{"2025-11-25"} // OpenShell's default
			}

			for rIdx, lr := range e.Rules {
				if lr.Allow == nil {
					continue
				}
				cr, err := compileL7Match(*lr.Allow, proto)
				if err != nil {
					return nil, fmt.Errorf("rule %s endpoints[%d] rules[%d]: %w", ruleName, idx, rIdx, err)
				}
				ce.allows = append(ce.allows, cr)
			}
			for dIdx, dr := range e.DenyRules {
				cr, err := compileL7Match(L7Allow(dr), proto)
				if err != nil {
					return nil, fmt.Errorf("rule %s endpoints[%d] deny_rules[%d]: %w", ruleName, idx, dIdx, err)
				}
				ce.denies = append(ce.denies, cr)
			}

			if e.Host != "" {
				snap.hostEndpoints = append(snap.hostEndpoints, ce)
			} else {
				snap.ipEndpoints = append(snap.ipEndpoints, ce)
			}
		}
	}
	return snap, nil
}

func (s *Snapshot) Revision() uint64 { return s.revision }

func parseInspectProtocol(raw string) (InspectProtocol, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "tcp":
		return ProtoNone, nil
	case "rest", "http", "grpc":
		return ProtoREST, nil
	case "graphql":
		return ProtoGraphQL, nil
	case "websocket", "ws":
		return ProtoWebSocket, nil
	case "mcp":
		return ProtoMCP, nil
	case "json_rpc", "json-rpc":
		return ProtoJSONRPC, nil
	default:
		return ProtoNone, fmt.Errorf("unsupported protocol %q", raw)
	}
}

func compileL7Match(a L7Allow, proto InspectProtocol) (compiledL7Rule, error) {
	rawM := strings.TrimSpace(a.Method)
	cr := compiledL7Rule{
		rawMethod:     rawM,
		method:        strings.ToUpper(rawM),
		command:       strings.TrimSpace(a.Command),
		operationType: strings.ToLower(strings.TrimSpace(a.OperationType)),
	}
	var err error
	if proto == ProtoMCP || proto == ProtoJSONRPC {
		if _, tool := a.Params["name"]; rawM == "" && tool && proto == ProtoMCP {
			cr.rawMethod, cr.method = "tools/call", "TOOLS/CALL" // "tool: NAME"
		}
		if proto == ProtoJSONRPC && cr.rawMethod != "*" && strings.ContainsAny(cr.rawMethod, "*?[") {
			return compiledL7Rule{}, fmt.Errorf("JSON-RPC method %q: only a name or * is supported", cr.rawMethod)
		}
		for k := range a.Params {
			if strings.Contains(k, ".") {
				return compiledL7Rule{}, fmt.Errorf("params %q: nested params are not supported", k)
			}
		}
		if cr.rpcMethod, err = CompileRuleGlob(cr.rawMethod, '.'); err != nil {
			return compiledL7Rule{}, err
		}
	}
	if name := strings.TrimSpace(a.OperationName); name != "" {
		if cr.operationName, err = compileValueGlobs([]string{name}); err != nil {
			return compiledL7Rule{}, err
		}
	}
	if cr.fields, err = compileValueGlobs(a.Fields); err != nil {
		return compiledL7Rule{}, err
	}
	if cr.query, err = compileMatchers(a.Query); err != nil {
		return compiledL7Rule{}, err
	}
	if cr.params, err = compileMatchers(a.Params); err != nil {
		return compiledL7Rule{}, err
	}
	if a.Path != "" {
		pm, err := CompileRuleGlob(a.Path, '/')
		if err != nil {
			return compiledL7Rule{}, err
		}
		cr.hasPath = true
		cr.path = pm
	}
	return cr, nil
}

func compileMatchers(in map[string]QueryMatcher) (map[string][]PathMatcher, error) {
	out := make(map[string][]PathMatcher, len(in))
	for k, qm := range in {
		patterns := slices.Clone(qm.Any)
		if qm.Glob != "" {
			patterns = append(patterns, qm.Glob)
		}
		ms, err := compileValueGlobs(patterns)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out[k] = ms
	}
	return out, nil
}

// countPathSpecificity is OpenShell's route rank.
func countPathSpecificity(p string) int {
	n := 0
	for _, r := range p {
		if r != '*' {
			n++
		}
	}
	return n
}

func (ce *compiledEndpoint) matchesPortAndBinary(port uint16, binary string) bool {
	if !slices.Contains(ce.ports, uint32(port)) {
		return false
	}
	if ce.anyBinary || binary == "" {
		return true
	}
	for _, bm := range ce.binaries {
		if bm.Match(binary) {
			return true
		}
	}
	return false
}

// isSpecialized: the protocols whose request bodies are inspected.
func (ce *compiledEndpoint) isSpecialized() bool {
	return ce.protocol == ProtoMCP || ce.protocol == ProtoGraphQL || ce.protocol == ProtoJSONRPC
}
