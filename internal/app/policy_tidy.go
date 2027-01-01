package app

import (
	"context"
	"log"
	"slices"
	"strings"

	"iwato/internal/hostcheck"
	"iwato/internal/netd"
	"iwato/internal/policy"
)

// Tidying up: the page lists the rules the owner added, by hand or by approving,
// to take several out at once (the edit "remove-many").

const (
	tidyCovered = "covered" // the standard network mode lets through what it is for
	tidyOther   = "other"
)

// markTidy sets PolicyRuleView.Tidy, after namePresetRules. A rule is covered when
// it only reads public hosts, and no rule that stays names them: a host that any
// rule names follows its rules only. One added in a mode that already let public
// hosts be read is there because that was refused (credentials, the day's limit, the
// host guard).
func markTidy(p *CurrentPolicy) {
	if p == nil {
		return
	}
	for i, r := range p.Rules {
		own := r.Source != "network-mode" && len(r.Presets) == 0 && !slices.ContainsFunc(r.Endpoints, func(e EndpointView) bool {
			return e.Credential != "" && strings.HasPrefix(r.Name, providerRuleName(e.Credential))
		})
		switch {
		case own && len(r.Endpoints) > 0 && (p.before == nil || sameRule(p.before[r.Name], p.stored[r.Name])) && !slices.ContainsFunc(p.stored[r.Name].Endpoints, func(e policy.Endpoint) bool { return !modeReads(e) }):
			p.Rules[i].Tidy = tidyCovered
		case own:
			p.Rules[i].Tidy = tidyOther
		}
	}
	for changed := true; changed; {
		changed = false
		for i, r := range p.Rules {
			if r.Tidy == tidyCovered && slices.ContainsFunc(p.Rules, func(o PolicyRuleView) bool {
				return o.Tidy != tidyCovered && o.Source != "network-mode" && slices.ContainsFunc(o.Endpoints, func(a EndpointView) bool {
					return slices.ContainsFunc(r.Endpoints, func(b EndpointView) bool { return hostPatternsOverlap(a.Host, b.Host) })
				})
			}) {
				p.Rules[i].Tidy, changed = tidyOther, true
			}
		}
	}
}

// modeReads says whether the standard mode lets through what e does. It sends no
// Authorization, which registries (/v2/) want for public images too.
func modeReads(e policy.Endpoint) bool {
	if _, public := hostcheck.RegisteredDomain(strings.ToLower(e.Host)); !public || strings.Contains(e.Host, "*") {
		return false
	}
	if e.Protocol != "rest" || e.CredentialBinding != nil || len(e.AllowedIPs) > 0 || len(e.DenyRules) > 0 ||
		slices.ContainsFunc(endpointPorts(e), func(p uint32) bool { return p != 80 && p != 443 }) {
		return false
	}
	registry := func(path string) bool { return strings.HasPrefix(path, "/v2/") || path == "/token" }
	if registry(e.Path) {
		return false
	}
	if len(e.Rules) == 0 {
		return e.Access == policy.AccessReadOnly
	}
	return e.Access == policy.AccessUnspecified && !slices.ContainsFunc(e.Rules, func(r policy.L7Rule) bool {
		return r.Allow == nil || !slices.Contains([]string{"GET", "HEAD"}, r.Allow.Method) || registry(r.Allow.Path)
	})
}

// forgetApproved drops the approved proposals of rules taken out, which would
// otherwise be listed as missing theirs.
func (n *Native) forgetApproved(ctx context.Context, w Sandbox, rules []string) {
	chunks, _, err := n.asked(ctx, w)
	var ds []netd.Decision
	for _, c := range chunks {
		if c.Status == "approved" && slices.Contains(rules, c.RuleName) {
			ds = append(ds, netd.Decision{ID: c.ID, Forget: true})
		}
	}
	if err == nil {
		err = n.decide(ctx, w, ds...)
	}
	if err != nil {
		log.Printf("sandbox %s: forgetting the proposals of removed rules: %v", w.Name, safeText(english(err)))
	}
}
