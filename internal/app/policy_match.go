package app

import (
	"regexp"
	"slices"
	"strings"

	"iwato/internal/policy"
)

// DeniedRequest is one method and path an inspected endpoint refused, which the
// owner can allow ("add-allow" in PolicyEdit).
type DeniedRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Count  int    `json:"count"`
	Last   int64  `json:"last"` // Unix ms
	Reason string `json:"reason,omitempty"`
}

// maxDenied bounds the requests shown per endpoint.
const maxDenied = 50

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

// allowedNow says whether a rule lets the denied request through now.
func allowedNow(p *CurrentPolicy, host string, port uint32, d DeniedRequest) bool {
	for _, r := range p.Rules {
		for _, e := range r.Endpoints {
			if e.Inspect != "" && hostMatches(e.Host, host) && slices.Contains(e.Ports, port) && endpointAllows(e, d.Method, d.Path) {
				return true
			}
		}
	}
	return false
}

// accessMethods are the methods an access preset allows on every path
// (rest).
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
