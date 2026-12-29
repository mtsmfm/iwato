package policy

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
)

// The rules that stand for a sandbox's network mode, for the hosts no rule names:
// anything to public hosts (ADR 0051), or only reading from them (ADR 0054).
const (
	OpenNetworkRuleName = "iwato_open_network"
	ReadNetworkRuleName = "iwato_read_network"
)

// NetworkModeRule reports whether name is reserved for a network mode.
func NetworkModeRule(name string) bool {
	return name == OpenNetworkRuleName || name == ReadNetworkRuleName
}

// SnapshotOptions are the instance's constraints on a Snapshot.
type SnapshotOptions struct {
	Revision       uint64
	ForbiddenAddrs []netip.AddrPort // Iwato's own admin and local ingress ports
}

// Snapshot is an immutable compiled policy, safe for concurrent use.
type Snapshot struct {
	revision       uint64
	openNetwork    bool
	readNetwork    bool
	forbiddenAddrs []netip.AddrPort
	endpoints      []compiledEndpoint
}

// Dropped is a part of a policy the native runtime does not support. It never
// allows more than what was written: an allow is left out, and an endpoint whose
// deny (or anything else) is not understood refuses everything it covers.
type Dropped struct {
	Rule     string
	Endpoint int // index in the rule
	Reason   string
	Blocked  bool // the whole endpoint is refused
}

type compiledEndpoint struct {
	ruleName                     string
	blocked                      bool // see Dropped
	denyOnly                     bool // set per request, see endpointsFor
	binaries                     []PathMatcher
	anyBinary                    bool
	host                         HostMatcher
	ports                        []uint32
	path                         PathMatcher
	specificity                  int
	protocol                     InspectProtocol
	tlsSkip                      bool
	access                       AccessPreset
	allows                       []compiledRule
	denies                       []compiledRule
	explicitAllowedIPs           []netip.Prefix
	allowEncodedSlash            bool
	requestBodyCredentialRewrite bool
	maxBodyBytes                 uint32
	mcpVersions                  []string
	mcpStrictToolNames           bool
	mcpAllowAllKnownMethods      bool
	boundProvider                string
}

// compiledRule is an allow or a deny. method is upper case, but for MCP, whose
// methods are "*" or a name.
type compiledRule struct {
	method        string
	path          PathMatcher
	query         map[string][]PathMatcher
	operationType string        // GraphQL
	tools         []PathMatcher // MCP tools/call; nil is any
}

// CompileSnapshot compiles a policy's rules. What it cannot carry over is
// refused and listed, for the owner to allow again.
func CompileSnapshot(rules map[string]Rule, opts SnapshotOptions) (*Snapshot, []Dropped) {
	snap := &Snapshot{revision: opts.Revision, forbiddenAddrs: slices.Clone(opts.ForbiddenAddrs)}
	var dropped []Dropped
	for _, key := range slices.Sorted(maps.Keys(rules)) {
		r := rules[key]
		name := r.Name
		if name == "" {
			name = key
		}
		if name == OpenNetworkRuleName {
			snap.openNetwork = true
			continue
		}
		if name == ReadNetworkRuleName {
			snap.readNetwork = true
			continue
		}
		for i, e := range r.Endpoints {
			drop := func(blocked bool, err error) {
				dropped = append(dropped, Dropped{Rule: name, Endpoint: i, Reason: err.Error(), Blocked: blocked})
			}
			if err := checkHost(e.Host); err != nil && len(e.DenyRules) == 0 {
				drop(false, err)
				continue
			}
			ce, err := compileEndpoint(e, func(err error) { drop(false, err) })
			if err == nil {
				ce.binaries, ce.anyBinary, err = compileBinaries(r.Binaries)
			}
			if err != nil {
				path, perr := CompileEndpointPath(e.Path)
				if perr != nil && len(e.DenyRules) == 0 {
					drop(false, err) // it matches no request
					continue
				}
				drop(true, err)
				host := e.Host
				if checkHost(host) != nil {
					host = "**" // which hosts it meant is not known
				}
				ce = compiledEndpoint{blocked: true, anyBinary: true, host: CompileHostGlob(host), ports: EffectivePorts(e), path: PathMatcher{matchAll: true}}
				if perr == nil {
					ce.path = path
				}
			}
			ce.ruleName = name
			snap.endpoints = append(snap.endpoints, ce)
		}
	}
	return snap, dropped
}

func (s *Snapshot) Revision() uint64 { return s.revision }

// compileBinaries: without binaries no program is allowed, as in OpenShell.
func compileBinaries(bins []Binary) (ms []PathMatcher, all bool, err error) {
	for _, b := range bins {
		m, err := CompileRuleGlob(b.Path, '/')
		if err != nil {
			return nil, false, err
		}
		ms = append(ms, m)
		all = all || m.matchAll
	}
	return ms, all, nil
}

// compileEndpoint reports the parts it can leave out through drop, and returns
// an error when the endpoint has to be refused as a whole.
func compileEndpoint(e Endpoint, drop func(error)) (compiledEndpoint, error) {
	ce := compiledEndpoint{
		host:                         CompileHostGlob(e.Host),
		ports:                        EffectivePorts(e),
		specificity:                  countPathSpecificity(e.Path),
		tlsSkip:                      e.TLS == TLSModeSkip,
		access:                       e.Access,
		allowEncodedSlash:            e.AllowEncodedSlash,
		requestBodyCredentialRewrite: e.RequestBodyCredentialRewrite,
		mcpStrictToolNames:           true,
		mcpVersions:                  []string{"2025-11-25"}, // OpenShell's default
	}
	if err := checkHost(e.Host); err != nil {
		return ce, err
	}
	if len(e.Rules) > 0 {
		ce.access = AccessUnspecified // the rules narrow it, also those left out below
	}
	var err error
	if ce.protocol, err = parseInspectProtocol(e.Protocol); err != nil {
		return ce, err
	}
	if ce.path, err = CompileEndpointPath(e.Path); err != nil {
		return ce, err
	}
	if (ce.protocol == ProtoNone || ce.tlsSkip) && (len(e.Rules) > 0 || e.Access != AccessUnspecified && e.Access != AccessFull) {
		return ce, errors.New("access and rules need a protocol, and no tls: skip")
	}
	if ce.protocol != ProtoNone && e.Enforcement != EnforcementEnforce {
		drop(errors.New("audit mode is not supported: the rules are enforced"))
	}
	// Requests pass without these, and their handles stay handles.
	if e.WebsocketCredentialRewrite {
		drop(errors.New("credentials inside WebSocket messages are not supported"))
	}
	if e.CredentialSigning != "" {
		drop(errors.New("signing requests is not supported"))
	}
	if e.CredentialBinding != nil {
		ce.boundProvider = strings.TrimSpace(e.CredentialBinding.Provider)
	}
	if ce.explicitAllowedIPs, err = ParseAllowedPrefixes(e.AllowedIPs); err != nil {
		return ce, err
	}
	// Writing a rule for an IP address grants that address, private or not;
	// approving a proposal for one does not (as OpenShell).
	if _, isIP, ip, err := NormalizeHost(e.Host); err == nil && isIP && !e.AdvisorProposed {
		ce.explicitAllowedIPs = append(ce.explicitAllowedIPs, netip.PrefixFrom(ip.Unmap(), ip.Unmap().BitLen()))
	}
	switch ce.protocol {
	case ProtoGraphQL:
		ce.maxBodyBytes = e.GraphqlMaxBodyBytes
		if len(e.GraphqlPersistedQueries) > 0 {
			drop(errors.New("persisted queries are not supported"))
		}
	case ProtoMCP:
		ce.maxBodyBytes = e.JSONRPCMaxBodyBytes
		if m := e.Mcp; m != nil {
			if len(m.Versions) > 0 {
				ce.mcpVersions = slices.Clone(m.Versions)
			}
			if m.StrictToolNames != nil {
				ce.mcpStrictToolNames = *m.StrictToolNames
			}
			ce.mcpAllowAllKnownMethods = m.AllowAllKnownMcpMethods != nil && *m.AllowAllKnownMcpMethods
		}
	}
	for _, r := range e.Rules {
		if r.Allow == nil {
			continue
		}
		cr, err := compileRule(*r.Allow, ce.protocol)
		if err != nil {
			drop(fmt.Errorf("allow left out: %w", err))
			continue
		}
		ce.allows = append(ce.allows, cr)
	}
	for _, d := range e.DenyRules {
		cr, err := compileRule(L7Allow(d), ce.protocol)
		if err != nil {
			return ce, fmt.Errorf("deny: %w", err)
		}
		ce.denies = append(ce.denies, cr)
	}
	return ce, nil
}

// checkHost refuses the glob characters a host pattern would take literally: a
// deny would miss. An IPv6 address may have its brackets.
func checkHost(h string) error {
	if h == "" {
		return errors.New("a rule without a host is not supported")
	}
	if _, isIP, _, _ := NormalizeHost(h); !isIP && strings.ContainsAny(h, `{}[]?\`) {
		return fmt.Errorf("host %q: only * and ** are supported", h)
	}
	return nil
}

func parseInspectProtocol(raw string) (InspectProtocol, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "tcp":
		return ProtoNone, nil
	case "rest":
		return ProtoREST, nil
	case "graphql":
		return ProtoGraphQL, nil
	case "websocket":
		return ProtoWebSocket, nil
	case "mcp":
		return ProtoMCP, nil
	default:
		return ProtoNone, fmt.Errorf("protocol %q is not supported", raw)
	}
}

func compileRule(a L7Allow, proto InspectProtocol) (compiledRule, error) {
	cr := compiledRule{method: strings.TrimSpace(a.Method), operationType: strings.ToLower(strings.TrimSpace(a.OperationType))}
	switch {
	case a.Command != "":
		return cr, errors.New("command is not supported")
	case a.OperationName != "" || len(a.Fields) > 0:
		return cr, errors.New("conditions on GraphQL names and fields are not supported")
	case cr.operationType != "" && proto != ProtoGraphQL:
		return cr, errors.New("operation_type needs protocol graphql")
	case !slices.Contains([]string{"", "*", "query", "mutation", "subscription"}, cr.operationType):
		return cr, fmt.Errorf("operation_type %q is not supported", a.OperationType)
	}
	if cr.operationType == "*" {
		cr.operationType = ""
	}
	tool, named := a.Params["name"]
	if len(a.Params) > 1 || len(a.Params) == 1 && !named || named && proto != ProtoMCP {
		return cr, errors.New("params are supported only as an MCP tool's name")
	}
	var err error
	if proto == ProtoMCP {
		if named {
			if cr.method != "" && cr.method != "*" && cr.method != "tools/call" {
				return cr, fmt.Errorf("a tool's name does not go with method %q", a.Method)
			}
			cr.method = "tools/call"
			if cr.tools, err = compileMatcher(tool); err != nil {
				return cr, err
			}
		}
		if cr.method != "*" && (cr.method == "" || strings.ContainsAny(cr.method, `*?[]{}\`)) {
			return cr, fmt.Errorf("MCP method %q: only a name or * is supported", a.Method)
		}
	} else if cr.method = strings.ToUpper(cr.method); cr.method == "" {
		if proto != ProtoGraphQL {
			return cr, errors.New("a rule needs a method")
		}
		cr.method = "*"
	}
	cr.path = PathMatcher{matchAll: true}
	if a.Path != "" {
		if cr.path, err = compileRulePath(a.Path); err != nil {
			return cr, err
		}
	}
	cr.query = make(map[string][]PathMatcher, len(a.Query))
	for k, qm := range a.Query {
		if cr.query[k], err = compileMatcher(qm); err != nil {
			return cr, fmt.Errorf("query %s: %w", k, err)
		}
	}
	return cr, nil
}

func compileMatcher(qm QueryMatcher) ([]PathMatcher, error) {
	patterns := slices.Clone(qm.Any)
	if qm.Glob != "" {
		patterns = append(patterns, qm.Glob)
	}
	if len(patterns) == 0 {
		return nil, errors.New("a condition without a value")
	}
	var out []PathMatcher
	for _, p := range patterns {
		m, err := CompileRuleGlob(p, '.')
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// countPathSpecificity is OpenShell's route rank.
func countPathSpecificity(p string) int { return len([]rune(strings.ReplaceAll(p, "*", ""))) }

// takesProgram: a program that is not known gets only the rules for any program.
func (ce *compiledEndpoint) takesProgram(binary string) bool {
	return ce.anyBinary || binary != "" && matchAny(ce.binaries, binary)
}

// inspectsBody: the protocols whose request bodies decide.
func (ce *compiledEndpoint) inspectsBody() bool {
	return ce.protocol == ProtoMCP || ce.protocol == ProtoGraphQL
}
