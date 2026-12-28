package app

import (
	"regexp"
	"slices"
	"strings"

	"iwato/internal/policy"
)

// OpenShell's audit mode lets every request through and only logs it: no
// proposal comes of it (OpenShell's denial aggregator never sees L7
// traffic). Iwato reads those logs back, so the owner can pick the
// requests an audited endpoint really needs and switch it to enforce with
// just those ("enforce" in PolicyEdit).
//
// An enforced endpoint that denies a request (its method or path is not
// allowed) makes no proposal either: the L7 relay (l7/relay.rs) sends no
// DenialEvent, and the program gets a policy_denied body that expects the
// agent to propose. The same logs name those requests, so the owner sees
// them under the endpoint and can allow them ("add-allow").

// ObservedRequest is one method and path seen on an inspected endpoint:
// let through by audit (Observed) or denied (Denied). A denied one has
// OpenShell's reason; Kind "binary" is a program the rule does not name,
// refused before any request (Method and Path empty).
type ObservedRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Binary string `json:"binary,omitempty"`
	Count  int    `json:"count"`
	Last   int64  `json:"last"` // Unix ms
	Reason string `json:"reason,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

// maxObserved bounds the requests shown per endpoint.
const maxObserved = 50

func hostMatches(pattern, host string) bool {
	return strings.EqualFold(pattern, host) || policy.CompileHostGlob(pattern).Match(host)
}

// endpointFor is the index of the rule's endpoint for host and port that a
// request on path goes to: one whose path matches, else one without a
// path (the first; -1 when none). An empty path: the first for the host and port.
func endpointFor(r PolicyRuleView, host string, port uint32, path string, matches func(pattern, host string) bool) int {
	fallback := -1
	for i, e := range r.Endpoints {
		if !matches(e.Host, host) || !slices.Contains(e.Ports, port) {
			continue
		}
		if path == "" {
			return i
		}
		if e.Path != "" && pathGlobMatch(e.Path, path) {
			return i
		}
		if e.Path == "" && fallback < 0 {
			fallback = i
		}
	}
	return fallback
}

// allowedNow says whether a rule lets the denied request through now: an
// inspected endpoint for the host and port (of this rule or another one,
// as OpenShell evaluates every rule that matches) for its program (when
// the log named it).
func allowedNow(p *CurrentPolicy, host string, port uint32, d ObservedRequest) bool {
	for _, r := range p.Rules {
		if d.Binary != "" && len(r.Binaries) > 0 && !slices.ContainsFunc(r.Binaries, func(b string) bool { return binaryGlobMatch(b, d.Binary) }) {
			continue
		}
		for _, e := range r.Endpoints {
			if e.Inspect != "" && hostMatches(e.Host, host) && slices.Contains(e.Ports, port) && endpointAllows(e, d.Method, d.Path) {
				return true
			}
		}
	}
	return false
}

// accessMethods are the methods an access preset allows on every path
// (openshell-policy-schema AccessPreset::methods, rest).
var accessMethods = map[string][]string{"read-only": readMethods, "read-write": {"GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH"}, "full": {"*"}}

// endpointAllows says whether the endpoint lets method and path through
// now: an allow rule or its access preset matches, and no deny rule does
// (sandbox-policy.rego allow_request, deny_request; query matchers aside).
func endpointAllows(e EndpointView, method, path string) bool {
	match := func(r ProposalRule) bool {
		return (r.Method == "*" || r.Method == "" || strings.EqualFold(r.Method, method)) && pathGlobMatch(r.Path, path)
	}
	if slices.ContainsFunc(e.Deny, match) {
		return false
	}
	for _, m := range accessMethods[e.Access] {
		if match(ProposalRule{Method: m, Path: "**"}) {
			return true
		}
	}
	return slices.ContainsFunc(e.Rules, match)
}

// pathGlobMatch is Rego's glob.match(pattern, ["/"], path): "*" and "?"
// stay within a segment, "**" crosses them.
func pathGlobMatch(pattern, path string) bool {
	if pattern == "**" || pattern == "/**" {
		return true
	}
	return globRegexp(pattern).MatchString(path)
}

// binaryGlobMatch is how OpenShell compares a rule's program with the
// one connecting: as it is, or as a glob when it has "*".
func binaryGlobMatch(pattern, binary string) bool {
	if !strings.Contains(pattern, "*") {
		return pattern == binary
	}
	return globRegexp(pattern).MatchString(binary)
}

func globRegexp(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch {
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i++
		case pattern[i] == '*':
			b.WriteString("[^/]*")
		case pattern[i] == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return regexp.MustCompile(`^\b$`) // matches nothing
	}
	return re
}
