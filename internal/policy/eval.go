package policy

import (
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// ConnectInput describes a TCP / CONNECT / TLS-SNI connection attempt before
// L7 termination.
type ConnectInput struct {
	Host   string
	Port   uint16
	Binary string // optional binary path when known
}

// ConnectDecision tells iwato-netd how to handle an incoming outbound stream at
// connection time (deny immediately, pass through raw TLS/TCP, or terminate TLS
// for L7 HTTP/WebSocket/MCP/GraphQL inspection).
type ConnectDecision struct {
	Allowed             bool
	Reason              string
	Host                string
	IsIPLiteral         bool
	LiteralIP           netip.Addr
	Port                uint16
	HostOwned           bool // true when >=1 explicit host-naming rule covers (host, port)
	TerminateTLS        bool // true when L7 inspection applies
	NeedsHostGuardCheck bool // true when admitted solely by the network mode
	CredentialMode      CredentialMode
	ExplicitAllowedIPs  []netip.Prefix
	MatchedRules        []string
}

// RequestInput describes an L7 request (HTTP/1.1, HTTP/2, GraphQL, MCP,
// WebSocket upgrade, or WebSocket client frame) evaluated after TLS
// termination or on cleartext HTTP.
type RequestInput struct {
	Host               string
	Port               uint16
	Binary             string
	Method             string      // HTTP method, or "WEBSOCKET_TEXT" / "WEBSOCKET_BINARY" for WS frames
	RawPath            string      // raw URL path before percent-decoding (e.g. req.URL.EscapedPath())
	RawQuery           string      // raw URL query string without '?'
	Headers            http.Header // request headers
	Body               []byte      // request body when GraphQL / MCP / body-rewrite applies
	IsWebSocketUpgrade bool        // true for HTTP GET carrying Upgrade: websocket
	IsWebSocketFrame   bool        // true for post-upgrade client->server WS frames
	HasBody            bool        // the request has a body, empty or not known to be
}

// RequestDecision is the outcome of the pure-Go L7 policy evaluation pipeline.
type RequestDecision struct {
	Allowed                      bool
	Reason                       string
	SnapshotRevision             uint64
	Host                         string
	Port                         uint16
	WirePath                     string // the canonical path to forward upstream, never RawPath
	HostOwned                    bool
	NeedsHostGuardCheck          bool
	ReadOnly                     bool // allowed only as a read of a host no rule names (ADR 0054)
	Protocol                     InspectProtocol
	CredentialMode               CredentialMode
	BoundProvider                string // non-empty only when CredentialMode == CredentialModeExplicit and an allowing endpoint binds a provider
	RequestBodyCredentialRewrite bool
	ExplicitAllowedIPs           []netip.Prefix
	MatchedRule                  string
}

// EvaluateConnect executes Stages 1-5 at TCP/TLS connect time.
func (s *Snapshot) EvaluateConnect(in ConnectInput) ConnectDecision {
	if in.Port == 0 {
		return ConnectDecision{Reason: "invalid_port"}
	}
	host, isIP, ipAddr, err := NormalizeHost(in.Host)
	if err != nil {
		return ConnectDecision{Reason: "invalid_host: " + err.Error()}
	}
	if host == "policy.local" || (isIP && ipAddr == netip.MustParseAddr("127.0.0.55")) {
		return ConnectDecision{Reason: "reserved_policy_local"}
	}
	if isIP && isForbiddenAddr(ipAddr, in.Port, s.forbiddenAddrs) {
		return ConnectDecision{Reason: "protected_iwato_port"}
	}

	matched, named := s.endpointsFor(host, in.Port, in.Binary)
	if len(matched) > 0 {
		dec := ConnectDecision{
			Allowed:        true,
			Host:           host,
			IsIPLiteral:    isIP,
			LiteralIP:      ipAddr,
			Port:           in.Port,
			HostOwned:      true,
			CredentialMode: CredentialModeExplicit,
		}
		for _, ce := range matched {
			if ce.blocked && ce.path.matchAll {
				return ConnectDecision{Reason: "unsupported_rule", Host: host, Port: in.Port, HostOwned: true, MatchedRules: []string{ce.ruleName}}
			}
			if !slices.Contains(dec.MatchedRules, ce.ruleName) {
				dec.MatchedRules = append(dec.MatchedRules, ce.ruleName)
			}
			if ce.blocked || len(ce.denies) > 0 || !ce.path.matchAll || !ce.tlsSkip && ce.protocol != ProtoNone {
				dec.TerminateTLS = true
			}
			if !ce.denyOnly {
				dec.ExplicitAllowedIPs = append(dec.ExplicitAllowedIPs, ce.grantedIPs()...)
			}
		}
		if isIP {
			if err := CheckDestinationIP(ipAddr, in.Port, dec.ExplicitAllowedIPs, s.forbiddenAddrs); err != nil {
				return ConnectDecision{Reason: "blocked_ip: " + err.Error(), Host: host, Port: in.Port, HostOwned: true}
			}
		}
		return dec
	}
	if isIP {
		// ADR 0051: the open network never takes direct IP literals.
		return ConnectDecision{Reason: "direct_ip_denied", Host: host, IsIPLiteral: true, LiteralIP: ipAddr, Port: in.Port}
	}

	// Unowned domain fallback: OpenNetwork permits ports 80 and 443 anonymously, subject to Host Guard.
	if s.openNetwork && !named && (in.Port == 80 || in.Port == 443) {
		return ConnectDecision{
			Allowed:             true,
			Host:                host,
			Port:                in.Port,
			HostOwned:           false,
			TerminateTLS:        false,
			NeedsHostGuardCheck: true,
			CredentialMode:      CredentialModeForbidden,
			MatchedRules:        []string{OpenNetworkRuleName},
		}
	}
	if s.readNetwork && !named && (in.Port == 80 || in.Port == 443) {
		return ConnectDecision{
			Allowed:             true,
			Host:                host,
			Port:                in.Port,
			TerminateTLS:        true,
			NeedsHostGuardCheck: true,
			CredentialMode:      CredentialModeForbidden,
			MatchedRules:        []string{ReadNetworkRuleName},
		}
	}

	return ConnectDecision{Reason: "no_matching_rule", Host: host, Port: in.Port}
}

// endpointsFor returns the endpoints covering a destination, and whether any
// rule names the host, on whatever port or for whatever program: such a host
// never uses the open network.
func (s *Snapshot) endpointsFor(host string, port uint16, binary string) (eps []compiledEndpoint, named bool) {
	for _, ce := range s.endpoints {
		if ce.host.Match(host) {
			named = true
			if !slices.Contains(ce.ports, uint32(port)) {
				continue
			}
			// The denies for some programs also hold for one that is not known.
			ce.denyOnly = !ce.takesProgram(binary)
			if !ce.denyOnly || binary == "" && len(ce.denies) > 0 {
				eps = append(eps, ce)
			}
		}
	}
	if !slices.ContainsFunc(eps, func(ce compiledEndpoint) bool { return !ce.denyOnly }) {
		return nil, named
	}
	return eps, named
}

// EvaluateRequest executes the pure-Go L7 policy pipeline (Stages 1-5) for an
// inspected HTTP/1.1, HTTP/2, GraphQL, MCP, or WebSocket request.
func (s *Snapshot) EvaluateRequest(in RequestInput) RequestDecision {
	base := RequestDecision{
		SnapshotRevision: s.revision,
		Port:             in.Port,
	}
	if in.Port == 0 {
		base.Reason = "invalid_port"
		return base
	}
	host, isIP, ipAddr, err := NormalizeHost(in.Host)
	if err != nil {
		base.Reason = "invalid_host: " + err.Error()
		return base
	}
	base.Host = host
	if host == "policy.local" || (isIP && ipAddr == netip.MustParseAddr("127.0.0.55")) {
		base.Reason = "reserved_policy_local"
		return base
	}
	if isIP && isForbiddenAddr(ipAddr, in.Port, s.forbiddenAddrs) {
		base.Reason = "protected_iwato_port"
		return base
	}

	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		base.Reason = "missing_method"
		return base
	}

	reqPath, wirePath, err := CanonicalizePath(in.RawPath)
	if err != nil {
		base.Reason = "invalid_path: " + err.Error()
		return base
	}
	base.WirePath = wirePath
	isWS := in.IsWebSocketUpgrade || in.IsWebSocketFrame

	matched, named := s.endpointsFor(host, in.Port, in.Binary)
	if len(matched) == 0 {
		if isIP {
			base.Reason = "direct_ip_denied"
			return base
		}
		if s.openNetwork && !named && (in.Port == 80 || in.Port == 443) {
			base.Allowed = true
			base.NeedsHostGuardCheck = true
			base.Protocol = ProtoREST
			if isWS {
				base.Protocol = ProtoWebSocket
			}
			base.CredentialMode = CredentialModeForbidden
			base.MatchedRule = OpenNetworkRuleName
			return base
		}
		if s.readNetwork && !named && (in.Port == 80 || in.Port == 443) {
			base.Protocol, base.CredentialMode, base.MatchedRule = ProtoREST, CredentialModeForbidden, ReadNetworkRuleName
			switch {
			case method != http.MethodGet && method != http.MethodHead || isWS || in.HasBody:
				base.Reason = "only_reads"
			case in.Headers.Get("Authorization") != "":
				base.Reason = "only_anonymous_reads"
			default:
				base.Allowed, base.NeedsHostGuardCheck, base.ReadOnly = true, true, true
			}
			return base
		}
		base.Reason = "no_matching_rule"
		return base
	}
	base.HostOwned = named

	req := request{RequestInput: in, path: reqPath}
	req.Method = method
	req.query, req.queryErr = url.ParseQuery(in.RawQuery)

	// 1. A deny on any endpoint covering the path wins.
	var onPath []compiledEndpoint
	inspected, bodySpecificity := false, -1
	for _, ce := range matched {
		if !ce.path.Match(reqPath) {
			continue
		}
		if reason := ce.deniesRequest(req); reason != "" {
			base.Reason, base.MatchedRule, base.Protocol = reason, ce.ruleName, ce.protocol
			return base
		}
		if ce.denyOnly {
			continue
		}
		onPath = append(onPath, ce)
		inspected = inspected || ce.protocol != ProtoNone
		if ce.inspectsBody() && !isWS {
			bodySpecificity = max(bodySpecificity, ce.specificity)
		}
	}

	// 2. Any endpoint may allow the request, but an uninspected one adds nothing
	// where an inspected one covers the path (ADR 0051), nor a REST one where a
	// more specific one inspects the body. Of those that allow it, the most
	// specific one alone decides the credential and its rewriting (ADR 0022).
	var chosen *compiledEndpoint
	reason := "path_not_permitted"
	conflict := false
	var allowedIPs []netip.Prefix // the address belongs to the host: any allowing endpoint grants it
	for i := range onPath {
		ce := &onPath[i]
		if ce.protocol == ProtoNone && inspected || !ce.inspectsBody() && ce.specificity < bodySpecificity {
			continue
		}
		if why := ce.refuses(req); why != "" {
			reason = why
			continue
		}
		allowedIPs = append(allowedIPs, ce.grantedIPs()...)
		switch {
		case chosen == nil || ce.specificity > chosen.specificity:
			chosen, conflict = ce, false
		case ce.specificity < chosen.specificity || ce.boundProvider == "":
		case chosen.boundProvider == "":
			chosen = ce
		case ce.boundProvider != chosen.boundProvider:
			conflict = true
		}
	}
	switch {
	case chosen == nil:
		base.Reason = reason
		return base
	case conflict:
		base.Reason = "conflicting_provider_bindings"
		return base
	}
	if isIP {
		if err := CheckDestinationIP(ipAddr, in.Port, allowedIPs, s.forbiddenAddrs); err != nil {
			base.Reason = "blocked_ip: " + err.Error()
			return base
		}
	}
	base.Allowed = true
	base.Protocol = chosen.protocol
	base.CredentialMode = CredentialModeExplicit
	base.BoundProvider = chosen.boundProvider
	base.MatchedRule = chosen.ruleName
	base.RequestBodyCredentialRewrite = chosen.requestBodyCredentialRewrite
	base.ExplicitAllowedIPs = allowedIPs
	return base
}

// BodyLimit is how much of a request's body EvaluateRequest reads: 0 when none,
// and with more than it the request is refused.
func (s *Snapshot) BodyLimit(in RequestInput) int {
	host, _, _, err := NormalizeHost(in.Host)
	if err != nil {
		return 0
	}
	path, _, err := CanonicalizePath(in.RawPath)
	if err != nil {
		return 0
	}
	limit := 0
	eps, _ := s.endpointsFor(host, in.Port, in.Binary)
	for _, ce := range eps {
		if ce.path.Match(path) && ce.inspectsBody() {
			if ce.maxBodyBytes == 0 {
				limit = max(limit, DefaultMaxBodyBytes)
			}
			limit = max(limit, int(ce.maxBodyBytes))
		}
	}
	return limit
}

// VerifyDestinationIPs runs Stage 6 (single-resolution post-DNS IP guard)
// against all candidate IPs returned by the trusted resolver and returns the
// verified IPs permitted for upstream dialing. If ANY resolved IP fails or list
// is empty, it returns only the permitted IPs (failing closed when none pass).
func (s *Snapshot) VerifyDestinationIPs(port uint16, explicitAllowed []netip.Prefix, resolved []netip.Addr) ([]netip.Addr, error) {
	if len(resolved) == 0 {
		return nil, fmt.Errorf("%w: no destination IPs resolved", ErrBlockedIP)
	}
	out := make([]netip.Addr, 0, len(resolved))
	var firstErr error
	for _, ip := range resolved {
		if err := CheckDestinationIP(ip, port, explicitAllowed, s.forbiddenAddrs); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out = append(out, ip.Unmap())
	}
	if len(out) == 0 {
		return nil, firstErr
	}
	return out, nil
}

// grantedIPs: next to other endpoints' addresses, one without any of its own
// still takes the public ones (publicIPs).
func (ce *compiledEndpoint) grantedIPs() []netip.Prefix {
	if len(ce.explicitAllowedIPs) == 0 {
		return []netip.Prefix{publicIPs}
	}
	return ce.explicitAllowedIPs
}

// request is a RequestInput as the rules read it.
type request struct {
	RequestInput
	path     string
	query    url.Values
	queryErr error
}

func (r *request) isWS() bool { return r.IsWebSocketUpgrade || r.IsWebSocketFrame }

// deniesRequest returns why the endpoint refuses the request whatever else allows it,
// or "".
func (ce *compiledEndpoint) deniesRequest(req request) string {
	if ce.blocked {
		return "unsupported_rule"
	}
	if len(ce.denies) == 0 || req.IsWebSocketFrame && ce.inspectsBody() || !req.isWS() && ce.protocol == ProtoWebSocket {
		return ""
	}
	switch {
	case ce.protocol == ProtoGraphQL && req.Method != "HEAD" && req.Method != "OPTIONS":
		if req.IsWebSocketUpgrade && req.queryErr == nil && !slices.ContainsFunc(slices.Collect(maps.Keys(req.query)), func(k string) bool { return strings.EqualFold(k, "query") }) {
			return "" // its operations are in the messages
		}
		ops, err := ce.graphQL(req)
		if err != nil {
			return err.Error()
		}
		for _, r := range ce.denies {
			if r.matchesHTTP(req, true) && (r.operationType == "" || slices.Contains(ops, r.operationType)) {
				return "explicit_deny"
			}
		}
		return ""
	case ce.protocol == ProtoMCP:
		var calls []mcpCall
		if req.Method == "POST" {
			var err error
			if calls, err = parseMCP(req.Body, ce.maxBodyBytes); err != nil {
				return err.Error()
			}
		}
		for _, r := range ce.denies {
			if !r.path.Match(req.path) {
				continue
			}
			// "*" also covers what carries no call: the event stream, a session's end.
			if (r.method == "*" || slices.ContainsFunc(calls, r.matchesCall)) && r.matchesQuery(req, true) {
				return "explicit_deny"
			}
		}
		return ""
	}
	for _, r := range ce.denies {
		if r.matchesHTTP(req, true) {
			return "explicit_deny"
		}
	}
	return ""
}

// refuses returns why the endpoint does not allow the request, or "".
func (ce *compiledEndpoint) refuses(req request) string {
	if hasEncodedSlash(req.path) && !ce.allowEncodedSlash {
		return "encoded_slash_denied"
	}
	if ce.protocol != ProtoNone && req.isWS() != (ce.protocol == ProtoWebSocket) {
		if req.isWS() {
			return "websocket_not_permitted"
		}
		return "path_not_permitted"
	}
	allowed := func(r compiledRule) bool { return r.matchesHTTP(req, false) }
	switch ce.protocol {
	case ProtoNone:
		return ""
	case ProtoREST:
		if accessAllowsHTTPMethod(ce.access, req.Method) || slices.ContainsFunc(ce.allows, allowed) {
			return ""
		}
		return "method_not_allowed"
	case ProtoWebSocket:
		if req.IsWebSocketUpgrade && req.Method != "GET" {
			return "websocket_upgrade_requires_get"
		}
		if ce.access == AccessReadWrite || ce.access == AccessFull || ce.access == AccessReadOnly && req.IsWebSocketUpgrade ||
			slices.ContainsFunc(ce.allows, allowed) {
			return ""
		}
		return "websocket_denied"
	case ProtoGraphQL:
		if (req.Method == "HEAD" || req.Method == "OPTIONS") && ce.access != AccessUnspecified {
			return ""
		}
		ops, err := ce.graphQL(req)
		if err != nil {
			return err.Error()
		}
		for _, op := range ops {
			if ce.access == AccessFull || op == "query" && ce.access != AccessUnspecified || op == "mutation" && ce.access == AccessReadWrite {
				continue
			}
			if !slices.ContainsFunc(ce.allows, func(r compiledRule) bool { return allowed(r) && (r.operationType == "" || r.operationType == op) }) {
				return "graphql_" + op + "_denied"
			}
		}
		return ""
	case ProtoMCP:
		return ce.refusesMCP(req)
	}
	return "unsupported_protocol"
}

func (ce *compiledEndpoint) refusesMCP(req request) string {
	var calls []mcpCall
	switch req.Method {
	case "GET", "DELETE", "OPTIONS": // the event stream, a session's end
	case "POST":
		var err error
		if calls, err = parseMCP(req.Body, ce.maxBodyBytes); err != nil {
			return err.Error()
		}
	default:
		return "mcp_method_not_allowed"
	}
	version := strings.TrimSpace(req.Headers.Get("MCP-Protocol-Version"))
	// initialize negotiates the version in its body and comes without the header.
	if initialize := len(calls) == 1 && calls[0].method == "initialize"; version != "" || !initialize {
		if version == "" {
			version = DefaultMCPProtocolVersion
		}
		if !slices.Contains(ce.mcpVersions, version) {
			return "mcp_version_not_allowed"
		}
	}
	for _, c := range calls {
		core := slices.Contains(mcpCoreMethods, c.method)
		switch {
		case c.method == mcpToolCall && ce.mcpStrictToolNames && !validMCPToolName(c.tool):
			return "mcp_tool_name_not_allowed"
		case ce.access == AccessFull, core && ce.mcpAllowAllKnownMethods:
			continue
		}
		if !slices.ContainsFunc(ce.allows, func(r compiledRule) bool {
			// A server's own methods are allowed only by name.
			return r.path.Match(req.path) && r.matchesQuery(req, false) && r.matchesCall(c) && (r.method != "*" || core || c.method == mcpToolCall)
		}) {
			return "mcp_call_denied: " + c.method
		}
	}
	return ""
}

func (ce *compiledEndpoint) graphQL(req request) ([]string, error) {
	return graphQLOperations(req.Method, req.Headers.Values("Content-Type"), req.RawQuery, req.Body, ce.maxBodyBytes)
}

func accessAllowsHTTPMethod(access AccessPreset, method string) bool {
	switch access {
	case AccessReadOnly:
		return slices.Contains([]string{"GET", "HEAD", "OPTIONS"}, method)
	case AccessReadWrite:
		return slices.Contains([]string{"GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH"}, method)
	}
	return access == AccessFull
}

func (r compiledRule) matchesCall(c mcpCall) bool {
	return (r.method == "*" || r.method == c.method) && (r.tools == nil || matchAny(r.tools, c.tool))
}

func (r compiledRule) matchesHTTP(req request, deny bool) bool {
	// HEAD is GET without the response body, for allows and denies alike.
	if r.method != "*" && r.method != req.Method && !(req.Method == "HEAD" && r.method == "GET") {
		return false
	}
	return r.path.Match(req.path) && r.matchesQuery(req, deny)
}

// matchesQuery: for an allow every value of a query key must match; for a deny
// one is enough, as is a query that does not parse.
func (r compiledRule) matchesQuery(req request, deny bool) bool {
	if len(r.query) > 0 && req.queryErr != nil {
		return deny
	}
	for k, ms := range r.query {
		matches := func(v string) bool { return matchAny(ms, v) }
		mismatches := func(v string) bool { return !matches(v) }
		vals := req.query[k]
		if len(vals) == 0 || deny && !slices.ContainsFunc(vals, matches) || !deny && slices.ContainsFunc(vals, mismatches) {
			return false
		}
	}
	return true
}
