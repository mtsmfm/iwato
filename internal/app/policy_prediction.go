package app

import (
	"context"
	"errors"
	"fmt"
	"iwato/internal/policy"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// Iwato refuses a change that would leave rules disagreeing on the same
// destination (endpoint_ambiguity.go): it applies the change to the
// sandbox's rules (simulateMerge) and looks for the pairs of endpoints it
// made ambiguous. The page explains them in its language from the pairs
// (web/refusals.js); the Japanese text is the fallback.

// profileRule is the rule of a provider of profile m.
func profileRule(m *policy.Profile, key string) policy.Rule {
	return cloneRule(policy.Rule{Name: key, Binaries: m.Binaries, Endpoints: m.Endpoints})
}

func cloneRule(r policy.Rule) policy.Rule {
	r.Binaries = slices.Clone(r.Binaries)
	r.Endpoints = slices.Clone(r.Endpoints)
	for i := range r.Endpoints {
		e := &r.Endpoints[i]
		e.Ports, e.Rules, e.DenyRules, e.AllowedIPs = slices.Clone(e.Ports), slices.Clone(e.Rules), slices.Clone(e.DenyRules), slices.Clone(e.AllowedIPs)
	}
	return r
}

// simulateMerge applies merge operations to rules. An AddRule into an
// existing rule (or, unless its endpoints came from a proposal, into the
// first rule by name for the same programs with the same host, path and a
// shared port) keeps the existing endpoint's protocol, enforcement and tls,
// and joins the rest.
func simulateMerge(base map[string]policy.Rule, ops []policy.MergeOperation) (map[string]policy.Rule, error) {
	rules := map[string]policy.Rule{}
	for k, r := range base {
		rules[k] = cloneRule(r)
	}
	for _, op := range ops {
		switch {
		case op.AddRule != nil:
			name, in := op.AddRule.RuleName, cloneRule(op.AddRule.Rule)
			if in.Name == "" {
				in.Name = name
			}
			target, exists := name, false
			if _, ok := rules[name]; ok {
				exists = true
			} else if !slices.ContainsFunc(in.Endpoints, func(e policy.Endpoint) bool { return e.AdvisorProposed }) {
				for _, k := range slices.Sorted(maps.Keys(rules)) {
					if rulesShareEndpoint(rules[k], in) && sameBinaries(rules[k], in) {
						target, exists = k, true
						break
					}
				}
			}
			if !exists {
				rules[name] = in
				continue
			}
			rules[target] = mergeRule(rules[target], in)
		case op.RemoveRule != nil:
			delete(rules, op.RemoveRule.RuleName)
		case op.RemoveBinary != nil:
			x := op.RemoveBinary
			r, ok := rules[x.RuleName]
			if !ok {
				continue
			}
			if len(r.Binaries) == 0 {
				return nil, fmt.Errorf("cannot remove binary '%s' from rule '%s': the rule allows any binary", x.BinaryPath, x.RuleName)
			}
			before := len(r.Binaries)
			r.Binaries = slices.DeleteFunc(r.Binaries, func(b policy.Binary) bool { return b.Path == x.BinaryPath })
			if before != len(r.Binaries) && len(r.Binaries) == 0 {
				delete(rules, x.RuleName)
				continue
			}
			rules[x.RuleName] = r
		case op.RemoveEndpoint != nil:
			x := op.RemoveEndpoint
			r, ok := rules[x.RuleName]
			if !ok {
				continue
			}
			var kept []policy.Endpoint
			for _, e := range r.Endpoints {
				if strings.EqualFold(e.Host, x.Host) && slices.Contains(effectivePorts(e), x.Port) {
					ports := slices.DeleteFunc(effectivePorts(e), func(p uint32) bool { return p == x.Port })
					if len(ports) == 0 {
						continue
					}
					e.Port, e.Ports = ports[0], ports
				}
				kept = append(kept, e)
			}
			if len(kept) == 0 {
				delete(rules, x.RuleName)
				continue
			}
			r.Endpoints = kept
			rules[x.RuleName] = r
		case op.AddAllowRules != nil:
			t := op.AddAllowRules.Target
			r, ok := rules[t.RuleName]
			i := slices.IndexFunc(r.Endpoints, func(e policy.Endpoint) bool {
				return strings.EqualFold(e.Host, t.Host) && slices.Equal(effectivePorts(e), slices.Sorted(slices.Values(t.Ports)))
			})
			if !ok || i < 0 {
				return nil, fmt.Errorf("L7 target not found: rule '%s' %s:%s", t.RuleName, t.Host, joinPorts(t.Ports))
			}
			// An access preset turns into its rules first
			// (merge.rs expand_existing_access).
			e := &r.Endpoints[i]
			if name := accessNames[e.Access]; name != "" {
				for _, m := range accessMethods[name] {
					e.Rules = appendUniqueAllow(e.Rules, policy.L7Rule{Allow: &policy.L7Allow{Method: m, Path: "**"}})
				}
				e.Access = policy.AccessUnspecified
			}
			for _, x := range op.AddAllowRules.Rules {
				e.Rules = appendUniqueAllow(e.Rules, x)
			}
			rules[t.RuleName] = r
		}
	}
	return rules, nil
}

// appendUniqueAllow adds an allow rule unless the same method and path is
// there (merge.rs append_unique_l7_rules).
func appendUniqueAllow(rules []policy.L7Rule, x policy.L7Rule) []policy.L7Rule {
	if x.Allow != nil && slices.ContainsFunc(rules, func(r policy.L7Rule) bool {
		return r.Allow != nil && r.Allow.Method == x.Allow.Method && r.Allow.Path == x.Allow.Path
	}) {
		return rules
	}
	return append(rules, x)
}

func endpointsOverlapForMerge(a, b policy.Endpoint) bool {
	return strings.EqualFold(a.Host, b.Host) && a.Path == b.Path && len(overlappingPorts(a, b)) > 0
}

func rulesShareEndpoint(existing, in policy.Rule) bool {
	for _, x := range in.Endpoints {
		for _, e := range existing.Endpoints {
			if endpointsOverlapForMerge(e, x) {
				return true
			}
		}
	}
	return false
}

func mergeRule(r, in policy.Rule) policy.Rule {
	for _, x := range in.Endpoints {
		i := slices.IndexFunc(r.Endpoints, func(e policy.Endpoint) bool { return endpointsOverlapForMerge(e, x) })
		if i < 0 {
			r.Endpoints = append(r.Endpoints, x)
			continue
		}
		r.Endpoints[i] = mergeEndpoint(r.Endpoints[i], x)
	}
	switch {
	case len(r.Binaries) == 0:
	case len(in.Binaries) == 0:
		r.Binaries = nil
	default:
		for _, b := range in.Binaries {
			if !slices.Contains(r.Binaries, b) {
				r.Binaries = append(r.Binaries, b)
			}
		}
	}
	return r
}

// mergeEndpoint is merge_endpoint: the existing endpoint's settings stay,
// unset ones are taken; ports, rules and allowed_ips join; flags or.
func mergeEndpoint(e, x policy.Endpoint) policy.Endpoint {
	if e.Host == "" {
		e.Host = x.Host
	}
	if e.Path == "" {
		e.Path = x.Path
	}
	ports := effectivePorts(e)
	for _, p := range effectivePorts(x) {
		if !slices.Contains(ports, p) {
			ports = append(ports, p)
		}
	}
	slices.Sort(ports)
	if len(ports) > 0 {
		e.Port, e.Ports = ports[0], ports
	}
	if e.Protocol == "" {
		e.Protocol = x.Protocol
	}
	if e.Enforcement == policy.EnforcementUnspecified {
		e.Enforcement = x.Enforcement
	}
	if e.TLS == policy.TLSModeUnspecified {
		e.TLS = x.TLS
	}
	if len(x.Rules) > 0 {
		e.Rules = append(e.Rules, x.Rules...)
	} else if x.Access != policy.AccessUnspecified && len(e.Rules) == 0 && e.Access == policy.AccessUnspecified {
		e.Access = x.Access
	}
	e.DenyRules = append(e.DenyRules, x.DenyRules...)
	for _, ip := range x.AllowedIPs {
		if !slices.Contains(e.AllowedIPs, ip) {
			e.AllowedIPs = append(e.AllowedIPs, ip)
		}
	}
	e.AllowEncodedSlash = e.AllowEncodedSlash || x.AllowEncodedSlash
	e.WebsocketCredentialRewrite = e.WebsocketCredentialRewrite || x.WebsocketCredentialRewrite
	e.RequestBodyCredentialRewrite = e.RequestBodyCredentialRewrite || x.RequestBodyCredentialRewrite
	e.AllowUninspectedCredentials = e.AllowUninspectedCredentials || x.AllowUninspectedCredentials
	e.AdvisorProposed = e.AdvisorProposed && x.AdvisorProposed
	return e
}

// newAmbiguities are after's ambiguities that before does not have.
func newAmbiguities(before, after map[string]policy.Rule) []EndpointAmbiguity {
	x, _ := indexAmbiguities(context.Background(), before)
	out, _ := x.newIn(context.Background(), after)
	return out
}

// predictAmbiguities are the ambiguities that ops would bring into rules.
func predictAmbiguities(rules map[string]policy.Rule, ops []policy.MergeOperation) ([]EndpointAmbiguity, error) {
	merged, err := simulateMerge(rules, ops)
	if err != nil {
		return nil, err
	}
	return newAmbiguities(rules, merged), nil
}

// approvalPlanOps add the rule an approval writes (approvedRule,
// inheritShadowed) under a free name.
func approvalPlanOps(rules map[string]policy.Rule, name string, rule policy.Rule, attach *bool) []policy.MergeOperation {
	plan := inheritShadowed(approvedRule(freeRuleName(rules, name), rule), rules, attach)
	return []policy.MergeOperation{{AddRule: &policy.AddRule{RuleName: plan.Name, Rule: plan}}}
}

// AmbiguityView is an ambiguity for the owner: the endpoint already in the
// policy (Rule, maybe a provider's) and the one the change brings (With),
// what they disagree on (Diffs; Details is the Japanese text of each) and
// a precise text (Raw).
type AmbiguityView struct {
	Rule          string          `json:"rule"`
	Endpoint      string          `json:"endpoint"`
	Provider      *RuleProvider   `json:"provider,omitempty"`
	With          string          `json:"with"`
	WithEndpoint  string          `json:"withEndpoint"`
	WithProvider  *RuleProvider   `json:"withProvider,omitempty"`
	Ports         []uint32        `json:"ports"`
	Fields        []string        `json:"fields"`
	Diffs         []AmbiguityDiff `json:"diffs"`
	Details       []string        `json:"details"`
	Raw           string          `json:"raw"`
	Host          string          `json:"host"`
	EndpointPorts []uint32        `json:"endpointPorts"`
	Binaries      []string        `json:"binaries"`
	// Access and Allows are what the existing endpoint lets through.
	Access string         `json:"access,omitempty"`
	Allows []ProposalRule `json:"allows,omitempty"`
	// want says what the changed endpoint has to match.
	want []string
}

// AmbiguityDiff is one setting two endpoints disagree on: Field as
// the policy names it, and the values of the Rule side and the With side
// as tokens (fieldValue) the page puts in words.
type AmbiguityDiff struct {
	Field     string `json:"field"`
	Value     string `json:"value"`
	WithValue string `json:"withValue"`
}

// detail is the diff in Japanese.
func (d AmbiguityDiff) detail(rule, with string) string {
	return fieldLabel(d.Field) + ": " + rule + " は " + valueLabel(d.Field, d.Value) + "、" + with + " は " + valueLabel(d.Field, d.WithValue)
}

// ambiguityViews turn ambiguities into views: changed names the rules the
// change touched (the With side), providers the providers' rules.
func ambiguityViews(list []EndpointAmbiguity, changed []string, rules map[string]policy.Rule, providers map[string]RuleProvider) []AmbiguityView {
	out := []AmbiguityView{}
	for _, a := range list {
		rule, ep, sel := a.LeftRule, a.left, a.LeftSelector
		with, wep, wsel := a.RightRule, a.right, a.RightSelector
		if slices.Contains(changed, rule) && !slices.Contains(changed, with) {
			rule, ep, sel, with, wep, wsel = with, wep, wsel, rule, ep, sel
		}
		v := AmbiguityView{Rule: rule, Endpoint: sel, With: with, WithEndpoint: wsel, Ports: a.Ports, Fields: a.Fields(), Raw: a.String(),
			Host: ep.Host, EndpointPorts: effectivePorts(ep), Binaries: []string{}, Diffs: []AmbiguityDiff{}, Details: []string{}}
		if p, ok := providers[rule]; ok {
			v.Provider = &p
		}
		if p, ok := providers[with]; ok {
			v.WithProvider = &p
		}
		for _, b := range rules[rule].Binaries {
			v.Binaries = append(v.Binaries, b.Path)
		}
		v.Access = accessNames[ep.Access]
		v.Allows = proposalRules(policy.Chunk{ProposedRule: &policy.Rule{Endpoints: []policy.Endpoint{ep}}})
		for _, f := range v.Fields {
			d := AmbiguityDiff{Field: f, Value: fieldValue(f, ep), WithValue: fieldValue(f, wep)}
			v.Diffs = append(v.Diffs, d)
			v.Details = append(v.Details, d.detail(rule, with))
			v.want = append(v.want, fieldLabel(f)+"を "+valueLabel(f, d.Value))
		}
		out = append(out, v)
	}
	return out
}

func fieldLabel(f string) string {
	switch f {
	case "protocol":
		return "検査の種類 (protocol)"
	case "tls":
		return "TLS の扱い"
	case "allowed_ips":
		return "解決先 IP の限定 (allowed_ips)"
	case "transparent_tcp_eligible":
		return "protocol: tcp の指定"
	case "credential_binding.provider":
		return "値を付けるプロバイダー"
	}
	return f
}

// fieldValue is an endpoint's value of a conflicting field as a token:
// tls skip or default, protocol its name,
// allowed_ips the addresses, transparent_tcp_eligible tcp, and
// credential_binding.provider the provider; "" is none (or, for other
// fields, a value not shown).
func fieldValue(f string, e policy.Endpoint) string {
	switch f {
	case "protocol":
		return normalizedRequestProtocol(e.Protocol)
	case "tls":
		if e.TLS == policy.TLSModeSkip {
			return "skip"
		}
		return "default"
	case "allowed_ips":
		return strings.Join(normalizedStrings(e.AllowedIPs), ", ")
	case "transparent_tcp_eligible":
		if isExplicitTCP(e.Protocol) {
			return "tcp"
		}
		return ""
	case "credential_binding.provider":
		return bindingProvider(e)
	}
	return ""
}

// valueLabel is a fieldValue token in Japanese.
func valueLabel(f, v string) string {
	switch {
	case f == "tls" && v == "skip":
		return "tls: skip (中を見ない)"
	case f == "tls" && v == "default":
		return "既定 (中を見る)"
	case v != "":
		return v
	case f == "protocol":
		return "検査なし"
	case f == "allowed_ips" || f == "transparent_tcp_eligible":
		return "指定なし"
	case f == "credential_binding.provider":
		return "なし"
	}
	return "別の値"
}

// ruleOwner names a rule for the owner: a provider's with the provider.
func ruleOwner(rule string, p *RuleProvider) string {
	if p != nil {
		label := p.Name
		if p.Label != "" {
			label += " (" + p.Label + ")"
		}
		return "プロバイダー " + label + " の規則 " + rule
	}
	return "規則 " + rule
}

// ambiguityMessage explains ambiguities: lead says what is refused, fix
// what to do.
func ambiguityMessage(lead string, vs []AmbiguityView, fix string) string {
	var parts []string
	for _, v := range vs {
		parts = append(parts, v.Endpoint+" で "+ruleOwner(v.Rule, v.Provider)+" と "+ruleOwner(v.With, v.WithProvider)+" の設定が食い違います ("+strings.Join(v.Details, "、")+")")
	}
	msg := lead + ": " + strings.Join(parts, "。") + "。同じ宛先 (ホスト・ポート・パス) に当たる規則どうしは、検査のしかたをそろえる必要があります。"
	if fix != "" {
		msg += fix
	}
	return msg
}

// policyRules are the sandbox's rules. ok is false without a policy runtime.
func (s *Server) policyRules(ctx context.Context, sb Sandbox) (rules map[string]policy.Rule, ok bool, err error) {
	rt, ok := s.rt.(policyRulesRuntime)
	if !ok {
		return nil, false, nil
	}
	rules, err = rt.PolicyRules(ctx, sb)
	return rules, true, err
}

func providerLabel(p ProviderInfo) RuleProvider {
	rp := RuleProvider{Name: p.Name, Profile: p.Profile}
	if prof, ok := profileByID(p.Profile); ok {
		rp.Label = prof.Label
	}
	return rp
}

// errAmbiguity is a refused change, for a 409: the
// ambiguities and the credential conflicts it would bring, with a code and
// params the page explains them by (web/refusals.js) and the Japanese text.
type errAmbiguity struct {
	code      string
	params    map[string]any
	msg       string
	views     []AmbiguityView
	conflicts []CredentialConflict
}

func (e *errAmbiguity) Error() string { return e.msg }

// errRefused makes an errAmbiguity. Its codes are error codes
// (TestErrorCodesHaveStrings): ambiguous_* name what is refused.
func errRefused(code string, params map[string]any, msg string, views []AmbiguityView, conflicts []CredentialConflict) *errAmbiguity {
	return &errAmbiguity{code: code, params: params, msg: msg, views: views, conflicts: conflicts}
}

// raw is the ambiguities in English, for the console.
func (e *errAmbiguity) raw() string {
	var out []string
	for _, v := range e.views {
		out = append(out, v.Raw)
	}
	return strings.Join(out, "; ")
}

// checkOps refuses merge operations that make endpoints
// ambiguous: with what conflicts, and what to do. code (ambiguous_*) and
// params say what is refused; lead says it in Japanese.
func (s *Server) checkOps(ctx context.Context, sb Sandbox, ops []policy.MergeOperation, code string, params map[string]any, lead string) error {
	rules, ok, err := s.policyRules(ctx, sb)
	if !ok {
		return nil
	}
	if err != nil {
		return errCode("policy_unverifiable", map[string]any{"detail": safeCLIError(err)}, "ポリシーを確かめられません: "+safeCLIError(err))
	}
	list, err := predictAmbiguities(rules, ops)
	if err != nil || len(list) == 0 {
		return nil // the runtime reports a merge error
	}
	changed := []string{opsRule(ops)}
	merged, _ := simulateMerge(rules, ops)
	views := ambiguityViews(list, changed, merged, nil)
	return &errAmbiguity{code: code, params: params, msg: ambiguityMessage(lead, views, editFix(views)), views: views}
}

// editFix says how to get past an ambiguity a hand edit would bring.
func editFix(vs []AmbiguityView) string {
	v := vs[0]
	if v.Provider != nil {
		return "プロバイダーの規則は変えられないので、" + strings.Join(v.want, "、") + " にそろえてください。プロバイダーのプログラムには、プロバイダーの規則が既に許可しています。"
	}
	return strings.Join(v.want, "、") + " にそろえるか、規則 " + v.Rule + " の宛先を外してから変えてください。"
}

// failCheck answers a change Iwato refused: 409, with the ambiguities
// and conflicts when that is why.
func failCheck(w http.ResponseWriter, e error) {
	var a *errAmbiguity
	if errors.As(e, &a) {
		body := map[string]any{"error": a.msg, "code": a.code}
		if len(a.params) > 0 {
			body["params"] = a.params
		}
		if a.views != nil {
			body["ambiguities"] = a.views
		}
		if a.conflicts != nil {
			body["conflicts"] = a.conflicts
		}
		jsonResponse(w, 409, body)
		return
	}
	failErr(w, 409, e)
}

// failPolicy answers a change the runtime refused.
func failPolicy(w http.ResponseWriter, e error) {
	var a *errAmbiguity
	if c := (*codedError)(nil); errors.As(e, &a) || errors.As(e, &c) && c.msg == e.Error() {
		failCheck(w, e)
		return
	}
	fail(w, 409, safeCLIError(e))
}

// checkApproval refuses an approval (the proposed rule, narrowed by scope)
// that makes endpoints ambiguous, against over when given (the
// sandbox's policy otherwise).
func (s *Server) checkApproval(ctx context.Context, sb Sandbox, name string, rule policy.Rule, scope *ProposalScope, over map[string]policy.Rule) error {
	rules, ok, err := s.policyRules(ctx, sb)
	if !ok {
		return nil
	}
	if err != nil {
		return errCode("policy_unverifiable", map[string]any{"detail": safeCLIError(err)}, "ポリシーを確かめられません: "+safeCLIError(err))
	}
	if over != nil {
		rules = over
	}
	r := rule
	var attach *bool
	if scope != nil {
		r, attach = scope.apply(cloneRule(rule)), scope.Attach
	}
	if err := bindingRequired(inheritShadowed(approvedRule(freeRuleName(rules, name), r), rules, attach), rules); err != nil {
		return err
	}
	list, err := predictAmbiguities(rules, approvalPlanOps(rules, name, r, attach))
	if err != nil || len(list) == 0 {
		return nil
	}
	views := ambiguityViews(list, []string{name}, nil, nil)
	fix := "食い違う規則の宛先を外す (プロバイダーの規則ならプロバイダーを外す) か、許可する内容を変えるか、この提案を却下してください。"
	return errRefused("ambiguous_approve", nil, ambiguityMessage("この承認はできません", views, fix), views, nil)
}

// checkEdit refuses a hand edit that makes endpoints ambiguous.
func (s *Server) checkEdit(ctx context.Context, sb Sandbox, edit PolicyEdit) error {
	switch edit.Op {
	case "add", "remove-allow", "add-allow", "any-program":
	default:
		return nil // removing never makes endpoints ambiguous
	}
	rules, ok, err := s.policyRules(ctx, sb)
	if !ok || err != nil {
		return nil
	}
	ops, err := edit.operations(rules)
	if err != nil {
		return nil // the runtime says why
	}
	return s.checkOps(ctx, sb, ops, "ambiguous_edit", nil, "この変更はできません")
}

// attachAmbiguities are the endpoints of the sandbox's policy that the
// provider's rules would make ambiguous: the rule of a profile with
// endpoints and the initial rules Iwato
// adds (provider_rules.go). None when it is attached already.
func (s *Server) attachAmbiguities(ctx context.Context, sb Sandbox, p ProviderInfo) ([]AmbiguityView, error) {
	rules, ok, err := s.policyRules(ctx, sb)
	if !ok || err != nil {
		return nil, err
	}
	if prt, ok := s.rt.(providerRuntime); ok {
		_, attached, err := s.providerState(ctx, prt)
		if err != nil {
			return nil, err
		}
		if slices.Contains(attached[sb.Name], p.Name) {
			return nil, nil
		}
	}
	providers := map[string]RuleProvider{}
	candidate := maps.Clone(rules)
	if candidate == nil {
		candidate = map[string]policy.Rule{}
	}
	var keys []string
	initial, err := providerInitialRules(p.Profile, p.Name)
	if err != nil {
		return nil, err
	}
	for _, k := range slices.Sorted(maps.Keys(initial)) {
		r := initial[k]
		r.Name = freeRuleName(candidate, k)
		candidate[r.Name] = r
		keys = append(keys, r.Name)
	}
	for _, k := range keys {
		providers[k] = providerLabel(p)
	}
	list := newAmbiguities(rules, candidate)
	if len(list) == 0 {
		return nil, nil
	}
	return ambiguityViews(list, keys, candidate, providers), nil
}

// providersAmbiguities are the ambiguities among providers chosen
// together (a new sandbox's).
func (s *Server) providersAmbiguities(ctx context.Context, list []ProviderInfo) []AmbiguityView {
	rules := map[string]policy.Rule{}
	providers := map[string]RuleProvider{}
	for _, p := range list {
		initial, _ := providerInitialRules(p.Profile, p.Name)
		for k, r := range initial {
			rules[k], providers[k] = r, providerLabel(p)
		}
	}
	if a := findEndpointAmbiguities(rules); len(a) > 0 {
		return ambiguityViews(a, nil, rules, providers)
	}
	return nil
}

// attachRefusal explains why a provider cannot be attached yet.
func attachRefusal(provider string, cs []CredentialConflict, vs []AmbiguityView) *errAmbiguity {
	var parts []string
	if len(cs) > 0 {
		parts = append(parts, conflictMessage(cs, true))
	}
	if len(vs) > 0 {
		parts = append(parts, ambiguityMessage(provider+" は付けられません", vs, "付ける前に、この宛先を規則から外してください。"))
	}
	if cs == nil {
		cs = []CredentialConflict{}
	}
	if vs == nil {
		vs = []AmbiguityView{}
	}
	return errRefused("provider_attach_refused", map[string]any{"provider": provider}, strings.Join(parts, " "), vs, cs)
}

// sameBinaries: the two rules are for the same programs (any, or the same
// set).
func sameBinaries(a, b policy.Rule) bool {
	set := func(r policy.Rule) []string {
		var out []string
		for _, x := range r.Binaries {
			if !slices.Contains(out, x.Path) {
				out = append(out, x.Path)
			}
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(set(a), set(b))
}
