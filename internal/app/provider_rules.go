package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"iwato/internal/policy"
	"iwato/presets"
)

// A provider's credential reaches only the policy's endpoints bound to it
// (credential_binding: ADR 0022): Iwato's profiles have no endpoints.
// Attaching a provider of one of them adds its initial rule
// (presets/providers/PROFILE.yaml, a preset with the parameter provider)
// with every endpoint bound to the provider; detaching removes every
// endpoint bound to it. Approvals and the policy screen bind more.
//
// OpenShell refuses a binding to a provider that is not attached, and a
// detach while the policy binds the provider: the attach goes first and
// the rules after it, the rules go first and the detach after them.

var providerRuleFiles = presets.ProviderFiles

// providerRulePresets are the initial rules, by profile.
func providerRulePresets() map[string]networkPreset {
	providerRules.once.Do(func() {
		list, errs := readPresetDir(providerRuleFiles, "providers", "provider")
		if len(errs) > 0 {
			panic(fmt.Sprintf("presets/providers: %+v", errs))
		}
		providerRules.m = map[string]networkPreset{}
		for _, p := range list {
			if _, ok := builtinProfile(p.ID); !ok {
				panic("presets/providers/" + p.ID + ".yaml: no such profile")
			}
			providerRules.m[p.ID] = p
		}
	})
	return providerRules.m
}

var providerRules struct {
	once sync.Once
	m    map[string]networkPreset
}

// providerInitialRules are the rules attaching provider name of profile
// adds, every endpoint bound to it: the destinations of a profile of the owner's,
// for every program, and none for a profile Iwato has none for.
func providerInitialRules(profile, name string) (map[string]policy.Rule, error) {
	if prof, _ := profileByID(profile); prof.Custom {
		p, err := policy.ParseProfileYAML(prof.yaml)
		if err != nil || len(p.Endpoints) == 0 {
			return nil, err
		}
		for i := range p.Endpoints {
			p.Endpoints[i].CredentialBinding = &policy.CredentialBinding{Provider: name}
		}
		key := strings.TrimPrefix(providerRuleName(name), "_")
		return map[string]policy.Rule{key: {Name: key, Endpoints: p.Endpoints, Binaries: []policy.Binary{{Path: everyProgram}}}}, nil
	}
	p, ok := providerRulePresets()[profile]
	if !ok {
		var mcp *networkPreset
		if mcp, ok = mcpRule(profile); !ok {
			return nil, nil
		}
		p = *mcp
	}
	rules, err := p.expand(map[string]string{"provider": name})
	if err != nil {
		return nil, err
	}
	for k, r := range rules {
		for i := range r.Endpoints {
			r.Endpoints[i].CredentialBinding = &policy.CredentialBinding{Provider: name}
		}
		rules[k] = r
	}
	return rules, nil
}

// withProviderInitialRules adds the initial rules of the providers to
// rules (under a free name when a rule has the name already).
func withProviderInitialRules(rules map[string]policy.Rule, list []ProviderInfo, names []string) (map[string]policy.Rule, error) {
	out := cloneRules(rules)
	if out == nil {
		out = map[string]policy.Rule{}
	}
	for _, name := range names {
		i := slices.IndexFunc(list, func(p ProviderInfo) bool { return p.Name == name })
		if i < 0 {
			continue
		}
		add, err := providerInitialRules(list[i].Profile, name)
		if err != nil {
			return nil, err
		}
		for _, k := range slices.Sorted(maps.Keys(add)) {
			r := add[k]
			r.Name = freeRuleName(out, k)
			out[r.Name] = r
		}
	}
	return out, nil
}

// withoutProvider removes the endpoints bound to provider, and the rules
// left without endpoints. changed is false when there were none.
func withoutProvider(rules map[string]policy.Rule, provider string) (out map[string]policy.Rule, changed bool) {
	out = cloneRules(rules)
	for k, r := range out {
		kept := slices.DeleteFunc(slices.Clone(r.Endpoints), func(e policy.Endpoint) bool {
			return e.CredentialBinding != nil && e.CredentialBinding.Provider == provider
		})
		if len(kept) == len(r.Endpoints) {
			continue
		}
		changed = true
		if len(kept) == 0 {
			delete(out, k)
			continue
		}
		r.Endpoints = kept
		out[k] = r
	}
	return out, changed
}

// boundProviders are the providers the rules bind.
func boundProviders(rules map[string]policy.Rule) []string {
	var out []string
	for _, r := range rules {
		for _, e := range r.Endpoints {
			if e.CredentialBinding != nil && !slices.Contains(out, e.CredentialBinding.Provider) {
				out = append(out, e.CredentialBinding.Provider)
			}
		}
	}
	slices.Sort(out)
	return out
}

// credentialHost: the endpoint is on one of the hosts the profile's
// credential is meant for, which may be patterns ("*" within one label, as
// OpenShell's host patterns).
func credentialHost(prof providerProfile, e policy.Endpoint) bool {
	host := strings.ToLower(e.Host)
	for _, port := range effectivePorts(e) {
		for _, hp := range prof.CredentialHosts {
			h, p, ok := strings.Cut(hp, ":")
			if ok && p == fmt.Sprint(port) && (h == host || labelGlob(h, host)) {
				return true
			}
		}
	}
	return false
}

// labelGlob matches host against pattern label by label, "*" standing for
// any part of one label.
func labelGlob(pattern, host string) bool {
	pl, hl := strings.Split(pattern, "."), strings.Split(host, ".")
	if len(pl) != len(hl) || !strings.Contains(pattern, "*") {
		return false
	}
	for i := range pl {
		re := "^" + strings.ReplaceAll(regexp.QuoteMeta(pl[i]), `\*`, "[^.]*") + "$"
		if ok, err := regexp.MatchString(re, hl[i]); err != nil || !ok {
			return false
		}
	}
	return true
}

// bindable: OpenShell binds a credential only to an endpoint it inspects
// (L7, TLS terminated).
func bindable(e policy.Endpoint) bool {
	p := strings.ToLower(strings.TrimSpace(e.Protocol))
	return p != "" && !isExplicitTCP(p) && e.TLS != policy.TLSModeSkip && !e.AllowUninspectedCredentials
}

// offerProvider is the attached provider that can be bound on an
// endpoint: of one of Iwato's profiles whose credential is meant for the
// endpoint's host (the first by name when several are). ok is false when
// none is.
func offerProvider(e policy.Endpoint, list []ProviderInfo, attached []string) (string, bool) {
	if !bindable(e) {
		return "", false
	}
	for _, name := range slices.Sorted(slices.Values(attached)) {
		i := slices.IndexFunc(list, func(p ProviderInfo) bool { return p.Name == name })
		if i < 0 {
			continue
		}
		if prof, ok := builtinProfile(list[i].Profile); ok && credentialHost(prof, e) {
			return name, true
		}
	}
	return "", false
}

// credentialOffers are the endpoints of an approval's rule that carry no
// credential by default but could carry an attached provider's: their
// host is one the provider's credential is meant for (ADR 0022: offered,
// off by default).
func credentialOffers(plan policy.Rule, list []ProviderInfo, attached []string) []ApprovalAttach {
	var out []ApprovalAttach
	for _, e := range plan.Endpoints {
		if e.CredentialBinding != nil {
			continue
		}
		if p, ok := offerProvider(e, list, attached); ok {
			out = append(out, ApprovalAttach{Host: e.Host, Ports: endpointPorts(e), Path: e.Path, Provider: p})
		}
	}
	return out
}

// bindOffers binds the offered endpoints of plan (credentialOffers).
func bindOffers(plan policy.Rule, list []ProviderInfo, attached []string) policy.Rule {
	plan = cloneRule(plan)
	for i, e := range plan.Endpoints {
		if e.CredentialBinding != nil {
			continue
		}
		if p, ok := offerProvider(e, list, attached); ok {
			plan.Endpoints[i].CredentialBinding = &policy.CredentialBinding{Provider: p}
		}
	}
	return plan
}

// PolicyBinding attaches a provider's credential to an endpoint of the
// policy, or removes it (Provider empty): POST .../policy/binding.
type PolicyBinding struct {
	Rule     string   `json:"rule"`
	Host     string   `json:"host"`
	Ports    []uint32 `json:"ports"`
	Path     string   `json:"path"`
	Provider string   `json:"provider"`
}

// setBinding changes the binding of the endpoint b names.
func setBinding(rules map[string]policy.Rule, b PolicyBinding) (map[string]policy.Rule, error) {
	r, ok := rules[b.Rule]
	if !ok {
		return nil, errCode("policy_rule_not_found", nil, "この規則はポリシーにありません")
	}
	for i, e := range r.Endpoints {
		if !strings.EqualFold(e.Host, b.Host) || !slices.Equal(slices.Sorted(slices.Values(effectivePorts(e))), slices.Sorted(slices.Values(b.Ports))) || e.Path != b.Path {
			continue
		}
		if b.Provider == "" {
			r.Endpoints[i].CredentialBinding = nil
		} else {
			if !bindable(e) {
				return nil, errCode("policy_endpoint_not_inspected", nil, "この宛先は要求を検査していません")
			}
			r.Endpoints[i].CredentialBinding = &policy.CredentialBinding{Provider: b.Provider}
		}
		rules[b.Rule] = r
		return rules, nil
	}
	return nil, errCode("policy_endpoint_not_found", nil, "この宛先は規則にありません")
}

// providerPolicyRuntime changes a sandbox's policy for its providers.
// OpenShell and Fake implement it.
type providerPolicyRuntime interface {
	// AddProviderRules commits and applies the rules (a provider's
	// initial rules) under free names, unless an endpoint of the policy is
	// bound to the provider already (nothing then).
	AddProviderRules(ctx context.Context, w Sandbox, provider string, rules map[string]policy.Rule) (PolicyChange, error)
	// RemoveProvider commits and applies the policy without the endpoints
	// bound to the provider (nothing when there are none).
	RemoveProvider(ctx context.Context, w Sandbox, provider string) (PolicyChange, error)
	// SetBinding commits and applies one endpoint's binding.
	SetBinding(ctx context.Context, w Sandbox, b PolicyBinding) (PolicyChange, error)
	// SetProviderEndpoints commits and applies the rules and MCP options
	// of want to the matching endpoints bound to the provider and adds
	// the rules it lacks (withProviderEndpoints), nothing when no
	// MCP one matches.
	SetProviderEndpoints(ctx context.Context, w Sandbox, provider string, want map[string]policy.Rule) (PolicyChange, error)
}

// listProvidersFor lists the providers (the fake's in the fake).
func (o *OpenShell) listProvidersFor(ctx context.Context) ([]ProviderInfo, map[string][]string, error) {
	if o.providerList != nil {
		return o.providerList(ctx)
	}
	return o.ListProviders(ctx)
}

// errNoChange: the change leaves the policy as it is.
var errNoChange = errors.New("no change")

func (o *OpenShell) AddProviderRules(ctx context.Context, w Sandbox, provider string, rules map[string]policy.Rule) (PolicyChange, error) {
	change, err := o.providerChange(ctx, w, "provider", "Attach provider "+provider, func(cur map[string]policy.Rule) (map[string]policy.Rule, error) {
		if _, bound := withoutProvider(cur, provider); bound {
			return nil, errNoChange
		}
		for _, k := range slices.Sorted(maps.Keys(rules)) {
			r := cloneRule(rules[k])
			r.Name = freeRuleName(cur, k)
			cur[r.Name] = r
		}
		return cur, nil
	})
	if errors.Is(err, errNoChange) {
		return PolicyChange{}, nil
	}
	return change, err
}

func (o *OpenShell) RemoveProvider(ctx context.Context, w Sandbox, provider string) (PolicyChange, error) {
	change, err := o.providerChange(ctx, w, "provider", "Detach provider "+provider, func(cur map[string]policy.Rule) (map[string]policy.Rule, error) {
		out, changed := withoutProvider(cur, provider)
		if !changed {
			return nil, errNoChange
		}
		return out, nil
	})
	if errors.Is(err, errNoChange) {
		return PolicyChange{}, nil
	}
	return change, err
}

func (o *OpenShell) SetProviderEndpoints(ctx context.Context, w Sandbox, provider string, want map[string]policy.Rule) (PolicyChange, error) {
	change, err := o.providerChange(ctx, w, "provider", "Change the tools provider "+provider+" allows", func(cur map[string]policy.Rule) (map[string]policy.Rule, error) {
		out, changed := withProviderEndpoints(cur, provider, want)
		if !changed {
			return nil, errNoChange
		}
		return out, nil
	})
	if errors.Is(err, errNoChange) {
		return PolicyChange{}, nil
	}
	return change, err
}

// withProviderEndpoints gives each MCP endpoint bound to provider the
// rules and MCP options of the endpoint in want on the same host, ports
// and path, and adds want's other rules whose endpoint is missing (bound
// or not). changed is false when no MCP endpoint matches (the owner
// removed it: it is not put back).
func withProviderEndpoints(rules map[string]policy.Rule, provider string, want map[string]policy.Rule) (out map[string]policy.Rule, changed bool) {
	out = cloneRules(rules)
	missing := cloneRules(want)
	for k, r := range out {
		for i, e := range r.Endpoints {
			for name, w := range want {
				j := slices.IndexFunc(w.Endpoints, func(x policy.Endpoint) bool {
					return strings.EqualFold(x.Host, e.Host) && x.Path == e.Path && slices.Equal(effectivePorts(x), effectivePorts(e))
				})
				if j < 0 {
					continue
				}
				delete(missing, name)
				if w.Endpoints[j].Mcp != nil && e.CredentialBinding != nil && e.CredentialBinding.Provider == provider {
					r.Endpoints[i].Rules, r.Endpoints[i].Mcp = slices.Clone(w.Endpoints[j].Rules), w.Endpoints[j].Mcp
					changed = true
				}
			}
		}
		out[k] = r
	}
	if !changed {
		return out, false
	}
	for _, k := range slices.Sorted(maps.Keys(missing)) {
		r := missing[k]
		r.Name = freeRuleName(out, k)
		out[r.Name] = r
	}
	return out, true
}

func (o *OpenShell) SetBinding(ctx context.Context, w Sandbox, b PolicyBinding) (PolicyChange, error) {
	return o.providerChange(ctx, w, "binding", bindingMessage(b), func(cur map[string]policy.Rule) (map[string]policy.Rule, error) {
		return setBinding(cur, b)
	})
}

// providerChange commits and applies change, checked with the providers'
// rules first as an approval is.
func (o *OpenShell) providerChange(ctx context.Context, w Sandbox, kind, message string, change func(map[string]policy.Rule) (map[string]policy.Rule, error)) (PolicyChange, error) {
	note := noteOf(ctx, message)
	note.Kind = kind
	version, err := o.changePolicy(ctx, w, note, func(cur map[string]policy.Rule) (map[string]policy.Rule, error) {
		next, err := change(cloneRules(cur))
		if err != nil {
			return nil, err
		}
		if err := o.checkWithProviders(ctx, w, cur, next); err != nil {
			return nil, err
		}
		return next, nil
	})
	if err != nil {
		return PolicyChange{}, err
	}
	return o.withVersion(ctx, w, PolicyChange{Kind: kind, Version: version, At: time.Now().Unix()}), nil
}
