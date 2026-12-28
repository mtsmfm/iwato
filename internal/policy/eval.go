package policy

import (
	"fmt"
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
	NeedsHostGuardCheck bool // true when admitted solely via unowned OpenNetwork fallback
	CredentialMode      CredentialMode
	ExplicitAllowedIPs  []netip.Prefix
	MatchedRules        []string
}

// RequestInput describes an L7 request (HTTP/1.1, HTTP/2, GraphQL, MCP,
// JSON-RPC, WebSocket upgrade, or WebSocket client frame) evaluated after TLS
// termination or on cleartext HTTP.
type RequestInput struct {
	Host               string
	Port               uint16
	Binary             string
	Method             string      // HTTP method, or "WEBSOCKET_TEXT" / "WEBSOCKET_BINARY" for WS frames
	RawPath            string      // raw URL path before percent-decoding (e.g. req.URL.EscapedPath())
	RawQuery           string      // raw URL query string without '?'
	Headers            http.Header // request headers
	Body               []byte      // request body when GraphQL / MCP / JSON-RPC / body-rewrite applies
	IsWebSocketUpgrade bool        // true for HTTP GET carrying Upgrade: websocket
	IsWebSocketFrame   bool        // true for post-upgrade client->server WS frames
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
	Protocol                     InspectProtocol
	CredentialMode               CredentialMode
	BoundProvider                string // non-empty only when CredentialMode == CredentialModeExplicit and an allowing endpoint binds a provider
	WebsocketCredentialRewrite   bool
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

	// A host any rule names never falls through to the open network.
	matched, named := s.endpointsFor(host, ipAddr, in.Port, in.Binary)
	if len(matched) > 0 {
		dec := ConnectDecision{
			Allowed:        true,
			Host:           host,
			IsIPLiteral:    isIP,
			LiteralIP:      ipAddr,
			Port:           in.Port,
			HostOwned:      named,
			CredentialMode: credentialModeFor(named),
		}
		for _, ce := range matched {
			if !slices.Contains(dec.MatchedRules, ce.ruleName) {
				dec.MatchedRules = append(dec.MatchedRules, ce.ruleName)
			}
			if !ce.tlsSkip && ce.protocol != ProtoNone {
				dec.TerminateTLS = true
			}
			dec.ExplicitAllowedIPs = append(dec.ExplicitAllowedIPs, ce.explicitAllowedIPs...)
		}
		if isIP {
			if err := CheckDestinationIP(ipAddr, in.Port, dec.ExplicitAllowedIPs, s.forbiddenAddrs); err != nil {
				return ConnectDecision{Reason: "blocked_ip: " + err.Error(), Host: host, Port: in.Port, HostOwned: named}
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

	return ConnectDecision{Reason: "no_matching_rule", Host: host, Port: in.Port}
}

// endpointsFor returns the endpoints covering a destination, and whether any
// rule names the host, on whatever port. The hostless rules (allowed_ips only) apply to IP literals no
// rule names.
func (s *Snapshot) endpointsFor(host string, ip netip.Addr, port uint16, binary string) (eps []compiledEndpoint, named bool) {
	for _, ce := range s.hostEndpoints {
		if ce.hostMatcher.Match(host) {
			named = true
			if ce.matchesPortAndBinary(port, binary) {
				eps = append(eps, ce)
			}
		}
	}
	if named || !ip.IsValid() {
		return eps, named
	}
	for _, ce := range s.ipEndpoints {
		if len(ce.explicitAllowedIPs) > 0 && ce.matchesPortAndBinary(port, binary) &&
			CheckDestinationIP(ip, port, ce.explicitAllowedIPs, s.forbiddenAddrs) == nil {
			eps = append(eps, ce)
		}
	}
	return eps, false
}

func credentialModeFor(named bool) CredentialMode {
	if named {
		return CredentialModeExplicit
	}
	return CredentialModeForbidden
}

// EvaluateRequest executes the pure-Go L7 policy pipeline (Stages 1-5) for an
// inspected HTTP/1.1, HTTP/2, GraphQL, MCP, JSON-RPC, or WebSocket request.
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

	matched, named := s.endpointsFor(host, ipAddr, in.Port, in.Binary)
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
		base.Reason = "no_matching_rule"
		return base
	}
	base.HostOwned = named

	queryVals, queryErr := url.ParseQuery(in.RawQuery)

	// 1. A deny on any endpoint covering the path wins, before the candidates
	// are narrowed by protocol, encoded slash or specificity.
	var onPath []compiledEndpoint
	for _, ce := range matched {
		if !ce.hasEndpointPath || ce.endpointPath.Match(reqPath) {
			onPath = append(onPath, ce)
		}
	}
	for _, ce := range onPath {
		if ce.auditOnly || isWS && ce.isSpecialized() || !isWS && ce.protocol == ProtoWebSocket {
			continue
		}
		if denied, reason := endpointDeniesRequest(&ce, in, method, reqPath, queryVals, queryErr); denied {
			base.Reason = reason
			base.MatchedRule = ce.ruleName
			base.Protocol = ce.protocol
			return base
		}
	}

	// 2. Narrow to the endpoints that inspect this request. An uninspected one
	// adds no L7 allow where an inspected one covers the path (ADR 0051), and a
	// broad REST rule does not bypass a more specific GraphQL, MCP or JSON-RPC one.
	inspected := slices.ContainsFunc(onPath, func(ce compiledEndpoint) bool { return ce.protocol != ProtoNone })
	maxSpec := -1
	for _, ce := range onPath {
		if !isWS && ce.isSpecialized() {
			maxSpec = max(maxSpec, ce.pathSpecificity)
		}
	}
	candidates := slices.DeleteFunc(onPath, func(ce compiledEndpoint) bool {
		return ce.protocol == ProtoNone && inspected ||
			ce.protocol != ProtoNone && isWS != (ce.protocol == ProtoWebSocket) ||
			!ce.isSpecialized() && ce.pathSpecificity < maxSpec
	})
	if len(candidates) == 0 {
		base.Reason = "path_not_permitted"
		if isWS {
			base.Reason = "websocket_not_permitted"
		}
		return base
	}
	if hasEncodedSlash(reqPath) {
		candidates = slices.DeleteFunc(candidates, func(ce compiledEndpoint) bool { return !ce.allowEncodedSlash })
		if len(candidates) == 0 {
			base.Reason = "encoded_slash_denied"
			return base
		}
	}

	// 3. OR-sum of Allows.
	var allowing []compiledEndpoint
	var lastDenyReason string
	for _, ce := range candidates {
		ok, reason := endpointAllowsRequest(&ce, in, method, reqPath, queryVals, queryErr)
		if ok || ce.auditOnly {
			allowing = append(allowing, ce)
		} else if reason != "" {
			lastDenyReason = reason
		}
	}
	if len(allowing) == 0 {
		if lastDenyReason == "" {
			lastDenyReason = "l7_denied"
		}
		base.Reason = lastDenyReason
		return base
	}

	// The most specific allowing endpoint decides the credential (ADR 0022); at
	// equal specificity a bound one goes first, and two providers conflict.
	chosen := allowing[0]
	for _, ce := range allowing[1:] {
		switch {
		case ce.pathSpecificity > chosen.pathSpecificity,
			ce.pathSpecificity == chosen.pathSpecificity && chosen.boundProvider == "":
			chosen = ce
		}
	}
	for _, ce := range allowing {
		if ce.pathSpecificity == chosen.pathSpecificity && ce.boundProvider != "" && ce.boundProvider != chosen.boundProvider {
			base.Reason = fmt.Sprintf("conflicting_provider_bindings: %s vs %s", chosen.boundProvider, ce.boundProvider)
			return base
		}
	}

	if isIP {
		var ipGrants []netip.Prefix
		for _, ce := range allowing {
			ipGrants = append(ipGrants, ce.explicitAllowedIPs...)
		}
		if err := CheckDestinationIP(ipAddr, in.Port, ipGrants, s.forbiddenAddrs); err != nil {
			base.Reason = "blocked_ip: " + err.Error()
			return base
		}
	}

	base.Allowed = true
	base.Protocol = chosen.protocol
	base.CredentialMode = credentialModeFor(named)
	if named {
		base.BoundProvider = chosen.boundProvider
	}
	base.MatchedRule = chosen.ruleName
	for _, ce := range allowing {
		base.WebsocketCredentialRewrite = base.WebsocketCredentialRewrite || ce.websocketCredentialRewrite
		base.RequestBodyCredentialRewrite = base.RequestBodyCredentialRewrite || ce.requestBodyCredentialRewrite
		base.ExplicitAllowedIPs = append(base.ExplicitAllowedIPs, ce.explicitAllowedIPs...)
	}
	return base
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

func endpointDeniesRequest(ce *compiledEndpoint, in RequestInput, method, reqPath string, queryVals url.Values, queryErr error) (bool, string) {
	if len(ce.denies) == 0 {
		return false, ""
	}
	switch ce.protocol {
	case ProtoGraphQL:
		if method == "POST" || (method == "GET" && strings.Contains(in.RawQuery, "query=")) {
			ops, err := ExtractGraphQLOperations(method, in.Headers.Values("Content-Type"), in.RawQuery, in.Body, ce.graphqlMaxBodyBytes, ce.graphqlPersisted, ce.persistedQueriesMode)
			if err != nil {
				return true, "invalid_graphql: " + err.Error()
			}
			for _, op := range ops {
				for _, dr := range ce.denies {
					if matchGraphQLRule(dr, method, reqPath, queryVals, queryErr, op, true) {
						return true, "explicit_deny"
					}
				}
			}
			return false, ""
		}
	case ProtoMCP, ProtoJSONRPC:
		if method == "POST" {
			calls, err := ParseJSONRPCPayload(in.Body, ce.jsonRPCMaxBodyBytes)
			if err != nil {
				return true, "invalid_jsonrpc: " + err.Error()
			}
			for _, call := range calls {
				if call.IsResponse {
					continue
				}
				for _, dr := range ce.denies {
					if matchJSONRPCRule(ce, dr, reqPath, call, true) {
						return true, "explicit_deny"
					}
				}
			}
			return false, ""
		}
	}
	for _, dr := range ce.denies {
		if len(dr.params) > 0 && (ce.protocol == ProtoMCP || ce.protocol == ProtoJSONRPC) {
			continue // about calls: this request (an event stream, a session's end) has none
		}
		if matchPlainRule(dr, method, reqPath, queryVals, queryErr, true) {
			return true, "explicit_deny"
		}
	}
	return false, ""
}

func endpointAllowsRequest(ce *compiledEndpoint, in RequestInput, method, reqPath string, queryVals url.Values, queryErr error) (bool, string) {
	switch ce.protocol {
	case ProtoNone:
		return true, ""

	case ProtoREST:
		if len(ce.allows) == 0 {
			if accessAllowsHTTPMethod(ce.access, method) {
				return true, ""
			}
			return false, "method_not_allowed"
		}
		for _, ar := range ce.allows {
			if matchPlainRule(ar, method, reqPath, queryVals, queryErr, false) {
				return true, ""
			}
		}
		return false, "rest_rule_mismatch"

	case ProtoWebSocket:
		if in.IsWebSocketUpgrade {
			if method != "GET" {
				return false, "websocket_upgrade_requires_get"
			}
			if ce.access == AccessReadOnly || ce.access == AccessReadWrite || ce.access == AccessFull {
				return true, ""
			}
			for _, ar := range ce.allows {
				if matchPlainRule(ar, "GET", reqPath, queryVals, queryErr, false) {
					return true, ""
				}
			}
			return false, "websocket_upgrade_denied"
		}
		if in.IsWebSocketFrame {
			if ce.access == AccessReadWrite || ce.access == AccessFull {
				return true, ""
			}
			for _, ar := range ce.allows {
				if matchPlainRule(ar, method, reqPath, queryVals, queryErr, false) {
					return true, ""
				}
			}
			return false, "websocket_frame_denied"
		}
		return false, "websocket_expected_upgrade_or_frame"

	case ProtoGraphQL:
		if method == "HEAD" || method == "OPTIONS" {
			if ce.access != AccessUnspecified {
				return true, ""
			}
		}
		ops, err := ExtractGraphQLOperations(method, in.Headers.Values("Content-Type"), in.RawQuery, in.Body, ce.graphqlMaxBodyBytes, ce.graphqlPersisted, ce.persistedQueriesMode)
		if err != nil {
			return false, "invalid_graphql: " + err.Error()
		}
		for _, op := range ops {
			if !graphqlOpAllowed(ce, method, reqPath, queryVals, queryErr, op) {
				return false, fmt.Sprintf("graphql_%s_denied", op.Type)
			}
		}
		return true, ""

	case ProtoMCP:
		ver := strings.TrimSpace(in.Headers.Get("MCP-Protocol-Version"))
		if ver == "" {
			ver = DefaultMCPProtocolVersion
		}
		if len(ce.mcpVersions) > 0 && !slices.Contains(ce.mcpVersions, ver) {
			return false, "mcp_version_not_allowed"
		}
		// Streamable HTTP MCP session GET (SSE) / DELETE / OPTIONS on the MCP path.
		if method == "GET" || method == "DELETE" || method == "OPTIONS" {
			return true, ""
		}
		if method != "POST" {
			return false, "mcp_method_not_allowed"
		}
		calls, err := ParseJSONRPCPayload(in.Body, ce.jsonRPCMaxBodyBytes)
		if err != nil {
			return false, "invalid_mcp_jsonrpc: " + err.Error()
		}
		for _, call := range calls {
			if call.IsResponse {
				continue
			}
			if !mcpCallAllowed(ce, reqPath, call) {
				return false, "mcp_call_denied: " + call.Method
			}
		}
		return true, ""

	case ProtoJSONRPC:
		if method != "POST" {
			return false, "jsonrpc_requires_post"
		}
		calls, err := ParseJSONRPCPayload(in.Body, ce.jsonRPCMaxBodyBytes)
		if err != nil {
			return false, "invalid_jsonrpc: " + err.Error()
		}
		for _, call := range calls {
			if call.IsResponse {
				continue
			}
			if ce.access == AccessFull {
				continue
			}
			matched := false
			for _, ar := range ce.allows {
				if matchJSONRPCRule(ce, ar, reqPath, call, false) {
					matched = true
					break
				}
			}
			if !matched {
				return false, "jsonrpc_call_denied: " + call.Method
			}
		}
		return true, ""
	}
	return false, "unsupported_protocol"
}

func accessAllowsHTTPMethod(access AccessPreset, method string) bool {
	switch access {
	case AccessReadOnly:
		return method == "GET" || method == "HEAD" || method == "OPTIONS"
	case AccessReadWrite:
		return method == "GET" || method == "HEAD" || method == "OPTIONS" || method == "POST" || method == "PUT" || method == "PATCH"
	case AccessFull:
		return true
	default:
		return false
	}
}

// matchPlainRule matches a rule against a request whose body is not inspected.
// Conditions on a GraphQL operation, params or command cannot be checked there:
// an allow does not apply, a deny does.
func matchPlainRule(r compiledL7Rule, method, reqPath string, queryVals url.Values, queryErr error, deny bool) bool {
	if !deny && (r.operationType != "" || len(r.operationName) > 0 || len(r.fields) > 0 || len(r.params) > 0 || r.command != "") {
		return false
	}
	return matchHTTPRule(r, method, reqPath, queryVals, queryErr, deny)
}

// matchHTTPRule: for an allow every value of a query key must match; for a
// deny one is enough, as is a query that does not parse.
func matchHTTPRule(r compiledL7Rule, method, reqPath string, queryVals url.Values, queryErr error, deny bool) bool {
	// HEAD is GET without the response body, for allows and denies alike.
	if r.method != "" && r.method != "*" && r.method != method && !(method == "HEAD" && r.method == "GET") {
		return false
	}
	if r.hasPath && !r.path.Match(reqPath) {
		return false
	}
	if len(r.query) > 0 && queryErr != nil {
		return deny
	}
	for k, ms := range r.query {
		matches := func(v string) bool { return matchAny(ms, v) }
		mismatches := func(v string) bool { return !matches(v) }
		vals := queryVals[k]
		if len(vals) == 0 ||
			deny && !slices.ContainsFunc(vals, matches) ||
			!deny && slices.ContainsFunc(vals, mismatches) {
			return false
		}
	}
	return true
}

func graphqlOpAllowed(ce *compiledEndpoint, method, reqPath string, queryVals url.Values, queryErr error, op ParsedGraphQLOp) bool {
	switch ce.access {
	case AccessReadOnly:
		if op.Type == "query" {
			return true
		}
	case AccessReadWrite:
		if op.Type == "query" || op.Type == "mutation" {
			return true
		}
	case AccessFull:
		return true
	}
	for _, ar := range ce.allows {
		if matchGraphQLRule(ar, method, reqPath, queryVals, queryErr, op, false) {
			return true
		}
	}
	return false
}

func matchGraphQLRule(r compiledL7Rule, method, reqPath string, queryVals url.Values, queryErr error, op ParsedGraphQLOp, isDeny bool) bool {
	if !matchHTTPRule(r, method, reqPath, queryVals, queryErr, isDeny) {
		return false
	}
	if r.operationType != "" && r.operationType != "*" && r.operationType != op.Type {
		return false
	}
	if len(r.operationName) > 0 && !matchAny(r.operationName, op.Name) {
		return false
	}
	if len(r.fields) > 0 {
		permitted := func(f string) bool { return matchAny(r.fields, f) }
		if isDeny {
			// One denied top-level field is enough.
			return slices.ContainsFunc(op.Fields, permitted)
		}
		// An allow has to cover every top-level field.
		return len(op.Fields) > 0 && !slices.ContainsFunc(op.Fields, func(f string) bool { return !permitted(f) })
	}
	return true
}

func mcpCallAllowed(ce *compiledEndpoint, reqPath string, call JSONRPCCall) bool {
	if call.Method == "tools/call" {
		toolName := call.Params["name"]
		if toolName == "" {
			return false
		}
		if ce.mcpStrictToolNames && !IsValidStrictMCPToolName(toolName) {
			return false
		}
		if ce.access == AccessFull {
			return true
		}
		for _, ar := range ce.allows {
			if matchJSONRPCRule(ce, ar, reqPath, call, false) {
				return true
			}
		}
		return false
	}
	if ce.access == AccessFull {
		return true
	}
	if ce.mcpAllowAllKnownMethods && MCPCoreMethods[call.Method] {
		return true
	}
	for _, ar := range ce.allows {
		if matchJSONRPCRule(ce, ar, reqPath, call, false) {
			return true
		}
	}
	return false
}

func matchJSONRPCRule(ce *compiledEndpoint, r compiledL7Rule, reqPath string, call JSONRPCCall, deny bool) bool {
	switch {
	case r.rawMethod == "":
		if !deny {
			return false
		}
	case ce.protocol == ProtoJSONRPC:
		if r.rawMethod != "*" && r.rawMethod != call.Method {
			return false
		}
	case !r.rpcMethod.Match(call.Method):
		return false
	}
	// A server's own MCP methods are allowed only by their exact name.
	if !deny && ce.protocol == ProtoMCP && r.rawMethod != call.Method && !MCPCoreMethods[call.Method] && call.Method != "tools/call" {
		return false
	}
	if r.hasPath && !r.path.Match(reqPath) {
		return false
	}
	for k, ms := range r.params {
		val, ok := call.Params[k]
		if !ok && deny && (call.ParamsUnreadable || call.Unreadable[k]) {
			continue
		}
		if !ok || !matchAny(ms, val) {
			return false
		}
	}
	return true
}
