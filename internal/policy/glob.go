package policy

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

var (
	ErrInvalidHost = errors.New("invalid host")
	ErrInvalidPath = errors.New("invalid request path")
)

// NormalizeHost canonicalizes a destination host (CONNECT target, SNI, or HTTP
// Host without port). It strips a single trailing FQDN dot, lowercases ASCII,
// parses canonical IPv4 / IPv6 literals, and rejects ambiguous numeric IPv4
// forms (octal 0177.0.0.1, hex 0x7f000001, shorthand 127.1 / 2130706433) so
// upstream resolvers cannot interpret a hostname as a private IP.
func NormalizeHost(raw string) (host string, isIP bool, ip netip.Addr, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, netip.Addr{}, ErrInvalidHost
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		inner := s[1 : len(s)-1]
		if strings.Contains(inner, "%") {
			return "", false, netip.Addr{}, fmt.Errorf("%w: IPv6 zone IDs are not allowed", ErrInvalidHost)
		}
		addr, perr := netip.ParseAddr(inner)
		if perr != nil || !addr.Is6() {
			return "", false, netip.Addr{}, fmt.Errorf("%w: %q", ErrInvalidHost, raw)
		}
		return addr.String(), true, addr, nil
	}
	if strings.Contains(s, ":") {
		if strings.Contains(s, "%") {
			return "", false, netip.Addr{}, fmt.Errorf("%w: IPv6 zone IDs are not allowed", ErrInvalidHost)
		}
		addr, perr := netip.ParseAddr(s)
		if perr != nil {
			return "", false, netip.Addr{}, fmt.Errorf("%w: unexpected port or malformed IPv6 %q", ErrInvalidHost, raw)
		}
		return addr.String(), true, addr, nil
	}

	s = strings.TrimSuffix(s, ".")
	if s == "" || len(s) > 253 {
		return "", false, netip.Addr{}, ErrInvalidHost
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' {
			b.WriteByte(c)
			continue
		}
		return "", false, netip.Addr{}, fmt.Errorf("%w: invalid character in %q", ErrInvalidHost, raw)
	}
	host = b.String()

	if addr, perr := netip.ParseAddr(host); perr == nil && addr.Is4() {
		return addr.String(), true, addr, nil
	}

	labels := strings.Split(host, ".")
	allNumericOrHex := true
	for _, lbl := range labels {
		if lbl == "" || len(lbl) > 63 || lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return "", false, netip.Addr{}, fmt.Errorf("%w: invalid label in %q", ErrInvalidHost, raw)
		}
		if !isNumericOrHexLabel(lbl) {
			allNumericOrHex = false
		}
	}
	// RFC 1123 TLD cannot be all-numeric unless it was a canonical 4-octet decimal IPv4 parsed above.
	// Rejecting all-numeric/hex and numeric-TLD hosts blocks 127.1, 2130706433, 0177.0.0.1, and 0x7f.0.0.1.
	last := labels[len(labels)-1]
	if allNumericOrHex || isAllDigits(last) || isHexLiteral(last) {
		return "", false, netip.Addr{}, fmt.Errorf("%w: ambiguous numeric host %q", ErrInvalidHost, raw)
	}
	return host, false, netip.Addr{}, nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isHexLiteral(s string) bool {
	if len(s) < 3 || s[0] != '0' || (s[1] != 'x' && s[1] != 'X') {
		return false
	}
	for i := 2; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func isNumericOrHexLabel(s string) bool {
	return isAllDigits(s) || isHexLiteral(s)
}

// CanonicalizePath turns an HTTP request path (without query) into the path the
// policy evaluates and the path to forward (wire), as OpenShell's
// l7/path.rs does: unreserved bytes are decoded, dot segments resolved,
// repeated slashes collapsed and ;params dropped. Reserved bytes the client
// encoded are decoded for the policy only. An encoded slash stays "%2F" in both;
// the caller decides whether the endpoint takes it (hasEncodedSlash).
// The caller must forward wire, never the raw path.
func CanonicalizePath(raw string) (policy, wire string, err error) {
	const maxPathLen = 4 << 10
	if raw == "" || raw[0] != '/' || len(raw) > maxPathLen {
		return "", "", ErrInvalidPath
	}
	type unit struct {
		b       byte
		encoded bool // a reserved byte the client percent-encoded
	}
	var segs [][]unit
	cur := []unit{}
	for i := 1; i < len(raw); i++ {
		c := raw[i]
		u := unit{b: c}
		switch {
		case c == '/':
			segs, cur = append(segs, cur), []unit{}
			continue
		case c == '%':
			if i+2 >= len(raw) || !isHexDigit(raw[i+1]) || !isHexDigit(raw[i+2]) {
				return "", "", fmt.Errorf("%w: bad percent-encoding", ErrInvalidPath)
			}
			u.b = hexVal(raw[i+1])<<4 | hexVal(raw[i+2])
			if u.b == ';' { // some servers read it as the start of parameters, others as a name's
				return "", "", fmt.Errorf("%w: an encoded semicolon", ErrInvalidPath)
			}
			u.encoded = strings.IndexByte("/!$&'()*+,=:@", u.b) >= 0
			i += 2
		case c >= 0x80 || c == '#' || c == '?':
			return "", "", ErrInvalidPath
		}
		if u.b < 0x20 || u.b == 0x7f || u.b == '\\' {
			return "", "", ErrInvalidPath
		}
		cur = append(cur, u)
	}
	segs = append(segs, cur)

	var out [][]unit
	for i, seg := range segs {
		last := i == len(segs)-1
		// ;params go before the dot segments, so that "..;" is seen as "..".
		if k := slices.Index(seg, unit{b: ';'}); k >= 0 {
			seg = seg[:k]
		}
		dots := len(seg) <= 2 && len(seg) > 0
		for _, u := range seg {
			dots = dots && u.b == '.'
		}
		switch {
		case dots && len(seg) == 2:
			if len(out) == 0 {
				return "", "", fmt.Errorf("%w: .. above the root", ErrInvalidPath)
			}
			out = out[:len(out)-1]
			seg = nil
		case dots:
			seg = nil
		}
		if len(seg) > 0 || last {
			out = append(out, seg)
		}
	}

	const hexDigits = "0123456789ABCDEF"
	var pb, wb strings.Builder
	for _, seg := range out {
		pb.WriteByte('/')
		wb.WriteByte('/')
		for _, u := range seg {
			esc := string([]byte{'%', hexDigits[u.b>>4], hexDigits[u.b&15]})
			literal := isUnreservedOrSubDelim(u.b)
			if literal && (!u.encoded || u.b != '/') {
				pb.WriteByte(u.b)
			} else {
				pb.WriteString(esc)
			}
			if literal && !u.encoded {
				wb.WriteByte(u.b)
			} else {
				wb.WriteString(esc)
			}
		}
	}
	policy, wire = pb.String(), wb.String()
	// A dot segment hidden behind an encoded slash.
	if hasEncodedSlash(policy) {
		for _, part := range strings.Split(strings.ReplaceAll(policy, "%2F", "/"), "/") {
			if part == "." || part == ".." {
				return "", "", fmt.Errorf("%w: dot segment behind an encoded slash", ErrInvalidPath)
			}
		}
	}
	return policy, wire, nil
}

func hasEncodedSlash(policyPath string) bool { return strings.Contains(policyPath, "%2F") }

func isUnreservedOrSubDelim(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~!$&'()*+,=:@", c) >= 0
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func hexVal(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

type runeRange struct {
	lo, hi rune
}

type globToken struct {
	kind       byte // 'l' literal, '?' any, '[' class, '*' star, 'S' "**/", 'T' a trailing "/**" that may be absent
	lit        rune
	ranges     []runeRange
	negated    bool
	crossDelim bool
}

// HostMatcher matches lowercase hostnames against a policy host pattern
// (* within a single DNS label, ** across labels).
type HostMatcher struct {
	raw    string
	exact  string
	isWild bool
	tokens []globToken
}

func CompileHostGlob(pattern string) HostMatcher {
	if ip, isIP, _, _ := NormalizeHost(pattern); isIP {
		return HostMatcher{raw: ip, exact: ip}
	}
	p := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(pattern)), ".")
	if p == "" || !strings.Contains(p, "*") {
		return HostMatcher{raw: p, exact: p}
	}
	rs := []rune(p)
	var toks []globToken
	for i := 0; i < len(rs); {
		if rs[i] != '*' {
			toks = append(toks, globToken{kind: 'l', lit: rs[i]})
			i++
			continue
		}
		start := i
		for i < len(rs) && rs[i] == '*' {
			i++
		}
		toks = append(toks, globToken{kind: '*', crossDelim: i-start >= 2})
	}
	return HostMatcher{raw: p, isWild: true, tokens: toks}
}

func (m HostMatcher) Match(host string) bool {
	if m.raw == "" {
		return false
	}
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	if !m.isWild {
		return h == m.exact
	}
	return matchTokens(m.tokens, []rune(h), '.')
}

// PathMatcher is a compiled glob, matched in O(M*N) without backtracking.
type PathMatcher struct {
	matchAll bool
	tokens   []globToken
	delim    rune
}

// CompileEndpointPath compiles an endpoint's path selector. As in OpenShell
// (endpoint_path.rs), *, ? and ** all cross "/", and "/prefix/**" also takes
// "/prefix" itself.
func CompileEndpointPath(pattern string) (PathMatcher, error) {
	if pattern == "" {
		return PathMatcher{matchAll: true}, nil
	}
	pattern, err := canonicalPattern(pattern)
	if err != nil {
		return PathMatcher{}, err
	}
	return compileGlob(pattern, '/', true)
}

// compileRulePath is CompileRuleGlob for a request's path.
func compileRulePath(pattern string) (PathMatcher, error) {
	if _, err := CompileRuleGlob(pattern, '/'); err != nil {
		return PathMatcher{}, err
	}
	pattern, err := canonicalPattern(pattern)
	if err != nil {
		return PathMatcher{}, err
	}
	return CompileRuleGlob(pattern, '/')
}

// canonicalPattern encodes a path pattern as CanonicalizePath does the paths it
// is matched with. What could not match any is an error: a deny would miss.
func canonicalPattern(p string) (string, error) {
	var out strings.Builder
	class := false
	for i := 0; i < len(p); i++ {
		c, encoded := p[i], false
		if c == '%' {
			if i+2 >= len(p) || !isHexDigit(p[i+1]) || !isHexDigit(p[i+2]) {
				return "", fmt.Errorf("path %q: bad percent-encoding", p)
			}
			c, encoded = hexVal(p[i+1])<<4|hexVal(p[i+2]), true
			i += 2
		}
		plain := isUnreservedOrSubDelim(c)
		switch {
		case c == ';', encoded && c == '*':
			return "", fmt.Errorf("path %q: %q is not supported", p, c)
		case !encoded && (c == '[' || c == ']'):
			class = c == '['
			out.WriteByte(c)
		case class && (encoded || !plain && c != '^'):
			return "", fmt.Errorf("path %q: only plain characters are supported in []", p)
		case plain, class, !encoded && (c == '/' || c == '?'):
			out.WriteByte(c)
		default:
			fmt.Fprintf(&out, "%%%02X", c)
		}
	}
	return out.String(), nil
}

// CompileRuleGlob compiles the glob of an allow or deny rule. As in OpenShell
// (Rego's glob.match), * and ? stay between delimiters ("/" in paths, "." in
// query values, params and GraphQL names) and only a whole ** component crosses
// them; "/prefix/**" does not take "/prefix".
func CompileRuleGlob(pattern string, delim rune) (PathMatcher, error) {
	// Rego's globs give these a meaning; taken literally, a deny would miss.
	if strings.ContainsAny(pattern, `{}\`) {
		return PathMatcher{}, fmt.Errorf("invalid glob %q: {}, and \\ are not supported", pattern)
	}
	return compileGlob(pattern, delim, false)
}

func compileGlob(pattern string, delim rune, endpoint bool) (PathMatcher, error) {
	if pattern == "**" || delim == '/' && pattern == "/**" {
		return PathMatcher{matchAll: true}, nil
	}
	rs := []rune(pattern)
	var toks []globToken
	for i := 0; i < len(rs); {
		switch rs[i] {
		case '?':
			toks = append(toks, globToken{kind: '?', crossDelim: endpoint})
			i++
		case '*':
			start := i
			for i < len(rs) && rs[i] == '*' {
				i++
			}
			component := i-start == 2 && (start == 0 || rs[start-1] == delim) && (i == len(rs) || rs[i] == delim)
			if !component {
				if endpoint && i-start > 1 {
					return PathMatcher{}, fmt.Errorf("invalid path glob %q: ** must be a full path segment", pattern)
				}
				toks = append(toks, globToken{kind: '*', crossDelim: endpoint})
				continue
			}
			switch {
			case endpoint && i == len(rs) && start > 0:
				toks[len(toks)-1] = globToken{kind: 'T'}
			case delim == '/' && i < len(rs):
				// "**/x" takes both "x" and "a/b/x".
				i++
				toks = append(toks, globToken{kind: 'S'})
			default:
				toks = append(toks, globToken{kind: '*', crossDelim: true})
			}
		case '[':
			neg := i+1 < len(rs) && (rs[i+1] == '!' || !endpoint && rs[i+1] == '^')
			content := i + 1
			if neg {
				content++
			}
			end := -1
			for k := content; k < len(rs); k++ {
				if rs[k] == ']' {
					end = k
					break
				}
			}
			if end < 0 || end == content {
				return PathMatcher{}, fmt.Errorf("invalid character class in glob %q", pattern)
			}
			toks = append(toks, globToken{
				kind:    '[',
				ranges:  parseClassRanges(rs[content:end]),
				negated: neg,
			})
			i = end + 1
		default:
			toks = append(toks, globToken{kind: 'l', lit: rs[i]})
			i++
		}
	}
	return PathMatcher{tokens: toks, delim: delim}, nil
}

func parseClassRanges(cs []rune) []runeRange {
	var out []runeRange
	for i := 0; i < len(cs); {
		if i+2 < len(cs) && cs[i+1] == '-' {
			lo, hi := cs[i], cs[i+2]
			if lo > hi {
				lo, hi = hi, lo
			}
			out = append(out, runeRange{lo: lo, hi: hi})
			i += 3
		} else {
			out = append(out, runeRange{lo: cs[i], hi: cs[i]})
			i++
		}
	}
	return out
}

func (m PathMatcher) Match(v string) bool {
	return m.matchAll || matchTokens(m.tokens, []rune(v), m.delim)
}

func matchAny(ms []PathMatcher, v string) bool {
	return slices.ContainsFunc(ms, func(m PathMatcher) bool { return m.Match(v) })
}

// matchTokens runs an O(len(tokens) * len(input)) iterative DP automaton with
// zero recursion or backtracking explosion.
func matchTokens(tokens []globToken, in []rune, delim rune) bool {
	m := len(tokens)
	dp := make([]bool, m+1)
	next := make([]bool, m+1)
	// Track whether token j ('S' = "**/") has consumed >= 1 rune; if it consumes
	// runes, it may transition to j+1 ONLY immediately after consuming '/'.
	starActive := make([]bool, m)
	dp[0] = true
	for j := 0; j < m; j++ {
		if dp[j] && (tokens[j].kind == '*' || tokens[j].kind == 'S' || tokens[j].kind == 'T') {
			dp[j+1] = true
		}
	}

	for _, r := range in {
		clear(next)
		nextStar := make([]bool, m)
		for j := 0; j < m; j++ {
			tk := tokens[j]
			switch tk.kind {
			case 'l':
				if dp[j] && r == tk.lit {
					next[j+1] = true
				}
			case '?':
				if dp[j] && (tk.crossDelim || r != delim) {
					next[j+1] = true
				}
			case '[':
				if dp[j] && matchClass(tk, r) {
					next[j+1] = true
				}
			case '*':
				if dp[j] && (tk.crossDelim || r != delim) {
					next[j] = true
				}
			case 'S':
				if dp[j] || starActive[j] {
					nextStar[j] = true
					if r == '/' {
						next[j+1] = true
					}
				}
			case 'T':
				if starActive[j] || (dp[j] && r == '/') {
					nextStar[j] = true
					next[j+1] = true
				}
			}
		}
		for j := 0; j < m; j++ {
			if next[j] && (tokens[j].kind == '*' || tokens[j].kind == 'S' || tokens[j].kind == 'T') {
				next[j+1] = true
			}
		}
		dp, next = next, dp
		starActive = nextStar
	}
	return dp[m]
}

func matchClass(tk globToken, r rune) bool {
	inRange := false
	for _, rg := range tk.ranges {
		if r >= rg.lo && r <= rg.hi {
			inRange = true
			break
		}
	}
	if tk.negated {
		return !inRange
	}
	return inRange
}
