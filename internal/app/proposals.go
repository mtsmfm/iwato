package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"iwato/internal/policy"
	"slices"
	"strings"
	"time"
	"unicode"
)

// requestID maps a proposal's ID to the 32 hex digits the
// UI and the notifier use for pending requests.
func requestID(chunkID string) string {
	h := sha256.Sum256([]byte(chunkID))
	return hex.EncodeToString(h[:16])
}

// chunkSummary is a proposal in one line: what may reach what, and why.
func chunkSummary(c policy.Chunk) string {
	var dests []string
	if r := c.ProposedRule; r != nil {
		for _, e := range r.Endpoints {
			ports := []string{}
			if e.Port != 0 {
				ports = append(ports, fmt.Sprint(e.Port))
			}
			for _, p := range e.Ports {
				if p != e.Port {
					ports = append(ports, fmt.Sprint(p))
				}
			}
			dest := e.Host
			if dest == "" {
				dest = "すべてのホスト"
			}
			if len(ports) > 0 {
				dest += ":" + strings.Join(ports, ",")
			}
			switch e.Access {
			case policy.AccessReadOnly:
				dest += " (読み取りだけ)"
			case policy.AccessReadWrite:
				dest += " (読み書き)"
			case policy.AccessFull:
				dest += " (すべて)"
			}
			for _, rule := range e.Rules {
				if a := rule.Allow; a != nil {
					dest += " " + strings.TrimSpace(a.Method+" "+a.Path)
				}
			}
			if len(e.AllowedIPs) > 0 {
				dest += " · " + allowedIPsLabel(e.Host, e.AllowedIPs)
			}
			dests = append(dests, dest)
		}
	}
	s := strings.Join(dests, ", ")
	if s == "" {
		s = c.RuleName
	}
	if c.Rationale != "" {
		s += ": " + c.Rationale
	}
	return s
}

// allowedIPsLabel says what an endpoint's allowed_ips let through. netd
// refuses internal addresses (private, CGNAT 100.64.0.0/10, ULA fc00::/7) by
// default; with allowed_ips the host's resolved addresses must be in the list
// instead, internal ones included. A host-less endpoint matches any host on
// its ports, so then every name that resolves into the list is reachable.
// web/app.js says the same (allowedIPsLabel).
func allowedIPsLabel(host string, ips []string) string {
	list := strings.Join(ips, ", ")
	if host == "" {
		return "ホストを問わず、解決先 IP が " + list + " なら許可 (内部アドレスも)"
	}
	return "解決先 IP を " + list + " に限定 (内部アドレスも許可)"
}

// shownScope is the scope checked against the rule it narrows, which the
// page must be able to show whole (proposalUnshown).
func shownScope(proposed policy.Rule, scope *ProposalScope) (*ProposalScope, error) {
	scope, err := scope.against(proposed)
	if err != nil {
		return nil, err
	}
	rule := proposed
	if scope != nil {
		// The rule is approved for every program, not the proposal's.
		rule = scope.apply(rule)
		rule.Binaries = nil
	}
	if parts := proposalUnshown(rule); len(parts) > 0 {
		return nil, errProposalUnshown(parts)
	}
	return scope, nil
}

func approvalMessage(changes ...PolicyChange) string {
	if len(changes) == 1 {
		c := changes[0]
		return fmt.Sprintf("Approve proposal %s as rule %s\n\n%s", c.chunk, c.Rule, c.Summary)
	}
	lines := make([]string, len(changes))
	for i, c := range changes {
		lines[i] = fmt.Sprintf("Proposal %s as rule %s: %s", c.chunk, c.Rule, c.Summary)
	}
	return fmt.Sprintf("Approve %d proposals\n\n%s", len(changes), strings.Join(lines, "\n"))
}

// maxApprovals is the most one batch approves: as many as the page lists.
const maxApprovals = 50

// ProposalApproval is one proposal of a batch, as DecideProposal takes it.
type ProposalApproval struct {
	ID     string         `json:"id"`
	Digest string         `json:"digest"`
	Scope  *ProposalScope `json:"scope,omitempty"`
}

// ProposalSkip is a proposal a batch left waiting, and why (an error code).
type ProposalSkip struct {
	ID          string               `json:"id"`
	Code        string               `json:"code"`
	Params      map[string]any       `json:"params,omitempty"`
	Error       string               `json:"error"`
	Ambiguities []AmbiguityView      `json:"ambiguities,omitempty"`
	Conflicts   []CredentialConflict `json:"conflicts,omitempty"`
	cause       error
}

func proposalSkip(id string, err error) ProposalSkip {
	var a *errAmbiguity
	if errors.As(err, &a) {
		return ProposalSkip{ID: id, Code: a.code, Params: a.params, Error: a.msg, Ambiguities: a.views, Conflicts: a.conflicts}
	}
	var c *codedError
	if errors.As(err, &c) && c.msg == err.Error() {
		return ProposalSkip{ID: id, Code: c.code, Params: c.params, Error: c.msg}
	}
	detail := safeCLIError(err)
	return ProposalSkip{ID: id, Code: "approve_many_refused", Params: map[string]any{"detail": detail}, Error: "承認できませんでした: " + detail}
}

// ApprovalBatch is what approving several proposals did: one change per
// approved proposal, all of one revision, and the ones left waiting.
type ApprovalBatch struct {
	Changes []PolicyChange
	Skipped []ProposalSkip
}

// approvalCheck is the server's check of a proposed rule against rules, the
// policy with the batch's approvals so far.
type approvalCheck func(rules map[string]policy.Rule, proposed policy.Rule, scope *ProposalScope) error

// planApproval is approvalPlan with composed, the rules with the providers'
// rules, and the providers there are and the sandbox's.
func planApproval(rules, composed map[string]policy.Rule, chunk *policy.Chunk, scope *ProposalScope, providers func() ([]ProviderInfo, []string, error)) (policy.Rule, error) {
	proposed := *chunk.ProposedRule
	if scope != nil {
		proposed = scope.apply(proposed)
	}
	name := chunk.RuleName
	if name == "" && len(proposed.Endpoints) > 0 && len(endpointPorts(proposed.Endpoints[0])) > 0 {
		name = generatedRuleName(proposed.Endpoints[0].Host, endpointPorts(proposed.Endpoints[0])[0])
	}
	if name == "" {
		name = "approved"
	}
	var attach *bool
	if scope != nil {
		attach = scope.Attach
	}
	plan := inheritShadowed(approvedRule(freeRuleName(rules, name), proposed), composed, attach)
	if err := bindingRequired(plan, composed); err != nil {
		return policy.Rule{}, err
	}
	if scope != nil && scope.Offer {
		// The credentials offered for the hosts they are meant for.
		list, attached, err := providers()
		if err != nil {
			return policy.Rule{}, err
		}
		plan = bindOffers(plan, list, attached)
	}
	return plan, nil
}

// ApprovalPreview is the rule an approval would add, as policy.yaml has it,
// and the credentials its endpoints would carry by default (Attach) or
// could carry (Offer), whatever the scope's attach and offer say.
type ApprovalPreview struct {
	YAML   string           `json:"yaml"`
	Attach []ApprovalAttach `json:"attach"`
	Offer  []ApprovalAttach `json:"offer"`
}

// ProposalScope narrows a proposal before it is approved: netd then
// inspects the HTTP requests (protocol rest, enforced) and lets only the
// listed methods and paths through.
//
// Uninspected are the indexes of the proposed endpoints approved as
// proposed (uninspected, L4, or inspected as another protocol); the others
// are narrowed, and left out without rules of their own.
type ProposalScope struct {
	Rules       []ProposalRule `json:"rules"`
	Uninspected []int          `json:"uninspected,omitempty"`
	// Attach: whether the approved endpoints carry the credential of the
	// endpoints they shadow (nil: that default, PendingProposal.Attach).
	Attach *bool `json:"attach,omitempty"`
	// Offer binds the credentials offered (PendingProposal.Offer), off
	// unless the owner turns it on (ADR 0022).
	Offer bool `json:"offer,omitempty"`
}

// narrows: the scope changes the proposed endpoints (credentials do not).
func (s *ProposalScope) narrows() bool {
	return s != nil && (len(s.Rules) > 0 || len(s.Uninspected) > 0)
}

// ProposalRule allows one method ("*" for any) on paths matching a glob
// ("*" within a segment, "**" across segments). In a scope, Host limits it
// to the proposal's endpoints on that host; empty is the host-less ones, or
// every endpoint of a proposal with a single host.
type ProposalRule struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Host   string `json:"host,omitempty"`
}

var scopeMethods = map[string]bool{"*": true, "GET": true, "HEAD": true, "OPTIONS": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}

// readMethods are the read-only preset.
var readMethods = []string{"GET", "HEAD", "OPTIONS"}

// Validate checks the uninspected indexes and the rules (validateRules).
func (s ProposalScope) Validate() error {
	if len(s.Uninspected) > proposalLimits.Endpoints || slices.ContainsFunc(s.Uninspected, func(i int) bool { return i < 0 }) {
		return errCode("scope_uninspected_invalid", nil, "検査せずに通す宛先の指定が正しくありません")
	}
	return validateRules(s.Rules)
}

// validateRules accepts up to 16 rules with a known method and an absolute
// path (or "**") without spaces or control characters. The 16 is
// Iwato's own limit.
func validateRules(rules []ProposalRule) error {
	if len(rules) > 16 {
		return errCode("scope_rules_too_many", nil, "メソッドとパスは 16 個までです")
	}
	for _, r := range rules {
		if !scopeMethods[r.Method] {
			return errCode("scope_method_invalid", map[string]any{"method": fmt.Sprintf("%q", r.Method)}, fmt.Sprintf("メソッド %q は使えません", r.Method))
		}
		if r.Host != "" && !hostPattern.MatchString(r.Host) {
			return errCode("policy_host_invalid", map[string]any{"host": fmt.Sprintf("%q", r.Host)}, fmt.Sprintf("ホスト %q は使えません", r.Host))
		}
		if !strings.HasPrefix(r.Path, "/") && r.Path != "**" || len(r.Path) > 512 || strings.IndexFunc(r.Path, func(c rune) bool { return c <= ' ' || c == 0x7f }) >= 0 {
			return errCode("scope_path_invalid", map[string]any{"path": fmt.Sprintf("%q", r.Path)}, fmt.Sprintf("パス %q は / で始まり、空白を含まないようにしてください", r.Path))
		}
	}
	return nil
}

// against checks a scope against the rule it narrows. A scope without
// narrowing, attach or offer is nil: approved as proposed.
func (s *ProposalScope) against(rule policy.Rule) (*ProposalScope, error) {
	if s == nil {
		return nil, nil
	}
	if slices.ContainsFunc(s.Uninspected, func(i int) bool { return i >= len(rule.Endpoints) }) {
		return nil, errCode("scope_uninspected_invalid", nil, "検査せずに通す宛先の指定が正しくありません")
	}
	if !s.narrows() && s.Attach == nil && !s.Offer {
		return nil, nil
	}
	if len(s.apply(rule).Endpoints) == 0 {
		return nil, errCode("scope_no_endpoint", nil, "承認する宛先がありません")
	}
	return s, nil
}

// apply narrows the requests of every endpoint but the uninspected ones;
// everything else, allowed_ips included, stays as proposed.
func (s ProposalScope) apply(rule policy.Rule) policy.Rule {
	if !s.narrows() {
		return rule
	}
	hosts := map[string]bool{}
	for _, e := range rule.Endpoints {
		hosts[strings.ToLower(e.Host)] = true
	}
	endpoints := make([]policy.Endpoint, 0, len(rule.Endpoints))
	for i, e := range rule.Endpoints {
		if slices.Contains(s.Uninspected, i) {
			endpoints = append(endpoints, e)
			continue
		}
		// Another inspected protocol has no methods and paths to narrow to:
		// as proposed (Uninspected) or left out, never turned into REST.
		if len(s.Rules) == 0 || e.Protocol != "rest" && slices.Contains(inspectedProtocols, e.Protocol) {
			continue
		}
		e.Protocol, e.Enforcement = "rest", policy.EnforcementEnforce
		// Inspected: not tls: skip (a provider's credentials cannot go
		// there).
		if e.TLS == policy.TLSModeSkip {
			e.TLS = policy.TLSModeUnspecified
		}
		e.Access, e.Rules = policy.AccessUnspecified, nil
		for _, r := range s.Rules {
			if strings.EqualFold(r.Host, e.Host) || r.Host == "" && len(hosts) == 1 {
				e.Rules = append(e.Rules, policy.L7Rule{Allow: &policy.L7Allow{Method: r.Method, Path: r.Path}})
			}
		}
		// None of its rules kept: the endpoint is left out.
		if len(e.Rules) == 0 {
			continue
		}
		endpoints = append(endpoints, e)
	}
	rule.Endpoints = endpoints
	return rule
}

// ProposalView is a sandbox's network policy as the policy tab shows it:
// the proposals waiting for the owner, the policy (each rule with where it
// came from), the approved proposals whose rule is gone, and the rejected
// ones.
type ProposalView struct {
	Available  bool               `json:"available"`
	NotCreated bool               `json:"notCreated,omitempty"`
	Pending    []PendingProposal  `json:"pending"`
	Rejected   []RejectedProposal `json:"rejected"`
	Unlinked   []UnlinkedProposal `json:"unlinked"`
	Error      string             `json:"error,omitempty"`
	// Policy is the sandbox's effective network policy.
	Policy *CurrentPolicy `json:"policy,omitempty"`
	// OpenNetwork is whether open network mode (iwato_open_network, ADR 0051)
	// is enabled for this sandbox.
	OpenNetwork bool `json:"openNetwork"`
	// Changes are what approvals and edits just changed (the server keeps
	// them).
	Changes []PolicyChange `json:"changes"`
	// Limits are the most the approve dialog shows of a proposal
	// (proposal_guard.go); HostGateways the names and addresses that reach
	// the host's loopback, and ListenPort Iwato's port (the server fills
	// it): the page warns of rules to them.
	Limits       ProposalLimits `json:"limits"`
	HostGateways []string       `json:"hostGateways"`
	ListenPort   uint32         `json:"listenPort,omitempty"`
	// Blocked are the connections and requests the native runtime refused that
	// go to no endpoint of the policy (those that do are the endpoint's Denied).
	Blocked []BlockedRequest `json:"blocked,omitempty"`
	// Dropped are the parts of the policy the native runtime does not apply.
	Dropped []DroppedPart `json:"dropped,omitempty"`
}

// PendingProposal is a proposal as the policy tab
// shows it; the rejected and unlinked lists show theirs the same way.
type PendingProposal struct {
	ID        string `json:"id"`
	Summary   string `json:"summary"`
	State     string `json:"state"`
	CreatedAt int64  `json:"createdAt"`
	Intent    string `json:"intent,omitempty"`
	// Rule is the rule the proposal joins (or makes) when approved.
	Rule string `json:"rule,omitempty"`
	// Rules are the methods and paths the proposal allows when it inspects
	// requests.
	Rules []ProposalRule `json:"rules,omitempty"`
	// AllowedIPs are the endpoints that carry allowed_ips.
	AllowedIPs []AllowedIPs `json:"allowedIps,omitempty"`
	// Binaries are the programs the rule names, the one that asked first.
	Binaries []string `json:"binaries,omitempty"`
	// Endpoints are where the rule goes (the approve dialog's summary, and
	// whether it looks like HTTP).
	Endpoints []ProposalEndpoint `json:"endpoints,omitempty"`
	// Digest is what a decision sends back (proposalDigest): the server
	// refuses it when the proposal changed since.
	Digest string `json:"digest"`
	// Unshown are the parts of the proposed rule the page cannot show
	// (proposalUnshown): it cannot be approved as proposed.
	Unshown []string `json:"unshown,omitempty"`
	// Attach are the approved rule's endpoints that carry a credential by
	// default, approved as proposed (inheritShadowed).
	Attach []ApprovalAttach `json:"attach,omitempty"`
	// Offer are its endpoints without one that could carry an attached
	// provider's (credentialOffers): scope.offer binds them.
	Offer []ApprovalAttach `json:"offer,omitempty"`
	plan  *policy.Rule
	rule  *policy.Rule
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// pendingProposal is the chunk as the policy tab shows it.
func pendingProposal(id string, c policy.Chunk) PendingProposal {
	p := PendingProposal{ID: id, Summary: chunkSummary(c), State: "pending-approval", CreatedAt: c.CreatedAt.Unix(), Intent: c.Rationale,
		Rule:  c.RuleName,
		Rules: proposalRules(c), AllowedIPs: proposalAllowedIPs(c), Binaries: proposalBinaries(c), Endpoints: proposalEndpoints(c), Digest: proposalDigest(c)}
	if c.ProposedRule != nil {
		p.Unshown = proposalUnshown(*c.ProposedRule)
	}
	p.rule = c.ProposedRule
	return p
}

type RejectedProposal struct {
	PendingProposal
	DecidedAt int64 `json:"decidedAt"`
}

type rejectNoteKey struct{}

// withRejectNote gives a rejection made with ctx the owner's reason, on
// one line.
func withRejectNote(ctx context.Context, reason string) context.Context {
	reason = strings.Join(strings.FieldsFunc(reason, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }), " ")
	if reason == "" {
		return ctx
	}
	return context.WithValue(ctx, rejectNoteKey{}, reason)
}

// tooManyReason tells the agent how to propose again a rule over the
// approve dialog's counts (empty when it is not).
func tooManyReason(unshown []string) string {
	var over []string
	for _, p := range unshown {
		if strings.Contains(p, " > ") {
			over = append(over, p)
		}
	}
	if len(over) == 0 {
		return ""
	}
	return fmt.Sprintf("too many items for Iwato to show (%s); propose again with fewer, e.g. combine paths with * or **, or split it into several proposals", strings.Join(over, ", "))
}

func rejectedProposal(c policy.Chunk) RejectedProposal {
	r := RejectedProposal{PendingProposal: pendingProposal(requestID(c.ID), c), DecidedAt: unixOrZero(c.DecidedAt)}
	r.State = "rejected"
	return r
}

// UnlinkedProposal is an approved proposal whose rule is gone (taken out by
// hand). The same request is not proposed again.
type UnlinkedProposal struct {
	PendingProposal
	DecidedAt int64 `json:"decidedAt"`
}

// ProposalEndpoint is a proposed endpoint: host, ports and the protocol
// it is inspected as ("rest", or empty for none), with what widens it
// beyond its rules, so the page can tell what approving as proposed
// allows: the access preset ("read-only", "read-write", "full", or
// "unknown") and, when inspected, the enforcement ("enforce" or "audit";
// an audited one is approved enforced).
//
// The rest is the endpoint's other settings, for the dialog to show all of
// the rule: tls ("skip": not inspected), the path it is scoped to, its
// allow and deny rules (Path empty: none given), allowed_ips, the provider
// whose credential it binds, and the settings that widen it.
type ProposalEndpoint struct {
	Host                         string         `json:"host"`
	Ports                        []uint32       `json:"ports"`
	Protocol                     string         `json:"protocol,omitempty"`
	Access                       string         `json:"access,omitempty"`
	Enforcement                  string         `json:"enforcement,omitempty"`
	TLS                          string         `json:"tls,omitempty"`
	Path                         string         `json:"path,omitempty"`
	Rules                        []ProposalRule `json:"rules,omitempty"`
	Deny                         []ProposalRule `json:"deny,omitempty"`
	AllowedIPs                   []string       `json:"allowedIps,omitempty"`
	Credential                   string         `json:"credential,omitempty"`
	AllowEncodedSlash            bool           `json:"allowEncodedSlash,omitempty"`
	WebsocketCredentialRewrite   bool           `json:"websocketCredentialRewrite,omitempty"`
	RequestBodyCredentialRewrite bool           `json:"requestBodyCredentialRewrite,omitempty"`
	AllowUninspectedCredentials  bool           `json:"allowUninspectedCredentials,omitempty"`
}

var tlsNames = map[policy.TLSMode]string{policy.TLSModeSkip: "skip", policy.TLSModeTerminate: "terminate", policy.TLSModePassthrough: "passthrough"}

// methodOrAny is a rule's method as the page shows it ("*" when none).
func methodOrAny(m string) string {
	if m == "" {
		return "*"
	}
	return m
}

func proposalBinaries(c policy.Chunk) []string {
	var out []string
	if c.ProposedRule != nil {
		for _, b := range c.ProposedRule.Binaries {
			if b.Path != "" && !slices.Contains(out, b.Path) {
				out = append(out, b.Path)
			}
		}
	}
	return out
}

func proposalEndpoints(c policy.Chunk) []ProposalEndpoint {
	if c.ProposedRule == nil {
		return nil
	}
	var out []ProposalEndpoint
	for _, e := range c.ProposedRule.Endpoints {
		pe := ProposalEndpoint{Host: e.Host, Ports: endpointPorts(e), Protocol: e.Protocol, TLS: tlsNames[e.TLS], Path: e.Path, AllowedIPs: slices.Clone(e.AllowedIPs),
			AllowEncodedSlash: e.AllowEncodedSlash, WebsocketCredentialRewrite: e.WebsocketCredentialRewrite,
			RequestBodyCredentialRewrite: e.RequestBodyCredentialRewrite, AllowUninspectedCredentials: e.AllowUninspectedCredentials}
		if e.CredentialBinding != nil {
			pe.Credential = e.CredentialBinding.Provider
		}
		for _, r := range e.Rules {
			if r.Allow != nil {
				pe.Rules = append(pe.Rules, ProposalRule{Method: methodOrAny(r.Allow.Method), Path: r.Allow.Path})
			}
		}
		for _, d := range e.DenyRules {
			pe.Deny = append(pe.Deny, ProposalRule{Method: methodOrAny(d.Method), Path: d.Path})
		}
		if e.Access != policy.AccessUnspecified {
			if pe.Access = accessNames[e.Access]; pe.Access == "" {
				pe.Access = "unknown"
			}
		}
		if e.Protocol != "" {
			pe.Enforcement = "audit"
			if e.Enforcement == policy.EnforcementEnforce {
				pe.Enforcement = "enforce"
			}
		}
		out = append(out, pe)
	}
	return out
}

// AllowedIPs is one endpoint's allowed_ips (allowedIPsLabel); Host is empty
// for a host-less endpoint.
type AllowedIPs struct {
	Host string   `json:"host"`
	IPs  []string `json:"ips"`
}

// proposalAllowedIPs are a proposal's endpoints with allowed_ips.
func proposalAllowedIPs(c policy.Chunk) []AllowedIPs {
	var out []AllowedIPs
	if c.ProposedRule == nil {
		return nil
	}
	for _, e := range c.ProposedRule.Endpoints {
		if len(e.AllowedIPs) > 0 {
			out = append(out, AllowedIPs{Host: e.Host, IPs: slices.Clone(e.AllowedIPs)})
		}
	}
	return out
}

// proposalRules are a proposal's allowed methods and paths.
func proposalRules(c policy.Chunk) []ProposalRule {
	var rules []ProposalRule
	if c.ProposedRule == nil {
		return nil
	}
	for _, e := range c.ProposedRule.Endpoints {
		for _, r := range e.Rules {
			if r.Allow != nil && r.Allow.Path != "" {
				method := r.Allow.Method
				if method == "" {
					method = "*"
				}
				rules = append(rules, ProposalRule{Method: method, Path: r.Allow.Path})
			}
		}
	}
	return rules
}
