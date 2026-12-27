package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
)

// Open network mode (ADR 0051): a per-sandbox option backed by a standard
// hostless OpenShell policy rule (iwato_open_network) allowing public TCP
// traffic on ports 80 and 443 (tls: skip, no credential_binding) while the
// patched openshell-supervisor blocks direct IP literals, domains blocked by
// Cloudflare 1.1.1.2, and domains registered less than 30 days ago (RDAP).
// Host-naming rules (attached providers, presets, explicit approvals) shadow
// it cleanly with zero endpoint ambiguity.

const openNetworkRuleName = "iwato_open_network"

// openNetworkAllowedIPs covers all globally routable public IPv4 addresses
// (excluding 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8,
// 169.254.0.0/16, 172.16.0.0/12, 192.0.0.0/24, 192.0.2.0/24, 192.88.99.0/24,
// 192.168.0.0/16, 198.18.0.0/15, 198.51.100.0/24, 203.0.113.0/24,
// 224.0.0.0/4, 240.0.0.0/4) plus globally routable IPv6 (2000::/3 excluding
// 2001::/23, 2001:db8::/32, 2002::/16, and 3fff::/20).
var openNetworkAllowedIPs = []string{
	"1.0.0.0/8",
	"2.0.0.0/7",
	"4.0.0.0/6",
	"8.0.0.0/7",
	"11.0.0.0/8",
	"12.0.0.0/6",
	"16.0.0.0/4",
	"32.0.0.0/3",
	"64.0.0.0/3",
	"96.0.0.0/6",
	"100.0.0.0/10",
	"100.128.0.0/9",
	"101.0.0.0/8",
	"102.0.0.0/7",
	"104.0.0.0/5",
	"112.0.0.0/5",
	"120.0.0.0/6",
	"124.0.0.0/7",
	"126.0.0.0/8",
	"128.0.0.0/3",
	"160.0.0.0/5",
	"168.0.0.0/8",
	"169.0.0.0/9",
	"169.128.0.0/10",
	"169.192.0.0/11",
	"169.224.0.0/12",
	"169.240.0.0/13",
	"169.248.0.0/14",
	"169.252.0.0/15",
	"169.255.0.0/16",
	"170.0.0.0/7",
	"172.0.0.0/12",
	"172.32.0.0/11",
	"172.64.0.0/10",
	"172.128.0.0/9",
	"173.0.0.0/8",
	"174.0.0.0/7",
	"176.0.0.0/4",
	"192.0.1.0/24",
	"192.0.3.0/24",
	"192.0.4.0/22",
	"192.0.8.0/21",
	"192.0.16.0/20",
	"192.0.32.0/19",
	"192.0.64.0/18",
	"192.0.128.0/17",
	"192.1.0.0/16",
	"192.2.0.0/15",
	"192.4.0.0/14",
	"192.8.0.0/13",
	"192.16.0.0/12",
	"192.32.0.0/11",
	"192.64.0.0/12",
	"192.80.0.0/13",
	"192.88.0.0/18",
	"192.88.64.0/19",
	"192.88.96.0/23",
	"192.88.98.0/24",
	"192.88.100.0/22",
	"192.88.104.0/21",
	"192.88.112.0/20",
	"192.88.128.0/17",
	"192.89.0.0/16",
	"192.90.0.0/15",
	"192.92.0.0/14",
	"192.96.0.0/11",
	"192.128.0.0/11",
	"192.160.0.0/13",
	"192.169.0.0/16",
	"192.170.0.0/15",
	"192.172.0.0/14",
	"192.176.0.0/12",
	"192.192.0.0/10",
	"193.0.0.0/8",
	"194.0.0.0/7",
	"196.0.0.0/7",
	"198.0.0.0/12",
	"198.16.0.0/15",
	"198.20.0.0/14",
	"198.24.0.0/13",
	"198.32.0.0/12",
	"198.48.0.0/15",
	"198.50.0.0/16",
	"198.51.0.0/18",
	"198.51.64.0/19",
	"198.51.96.0/22",
	"198.51.101.0/24",
	"198.51.102.0/23",
	"198.51.104.0/21",
	"198.51.112.0/20",
	"198.51.128.0/17",
	"198.52.0.0/14",
	"198.56.0.0/13",
	"198.64.0.0/10",
	"198.128.0.0/9",
	"199.0.0.0/8",
	"200.0.0.0/7",
	"202.0.0.0/8",
	"203.0.0.0/18",
	"203.0.64.0/19",
	"203.0.96.0/20",
	"203.0.112.0/24",
	"203.0.114.0/23",
	"203.0.116.0/22",
	"203.0.120.0/21",
	"203.0.128.0/17",
	"203.1.0.0/16",
	"203.2.0.0/15",
	"203.4.0.0/14",
	"203.8.0.0/13",
	"203.16.0.0/12",
	"203.32.0.0/11",
	"203.64.0.0/10",
	"203.128.0.0/9",
	"204.0.0.0/6",
	"208.0.0.0/4",
	"2000::/16",
	"2001:200::/23",
	"2001:400::/22",
	"2001:800::/22",
	"2001:c00::/24",
	"2001:d00::/25",
	"2001:d80::/27",
	"2001:da0::/28",
	"2001:db0::/29",
	"2001:db9::/32",
	"2001:dba::/31",
	"2001:dbc::/30",
	"2001:dc0::/26",
	"2001:e00::/23",
	"2001:1000::/20",
	"2001:2000::/19",
	"2001:4000::/18",
	"2001:8000::/17",
	"2003::/16",
	"2004::/14",
	"2008::/13",
	"2010::/12",
	"2020::/11",
	"2040::/10",
	"2080::/9",
	"2100::/8",
	"2200::/7",
	"2400::/6",
	"2800::/5",
	"3000::/5",
	"3800::/6",
	"3c00::/7",
	"3e00::/8",
	"3f00::/9",
	"3f80::/10",
	"3fc0::/11",
	"3fe0::/12",
	"3ff0::/13",
	"3ff8::/14",
	"3ffc::/15",
	"3ffe::/16",
	"3fff:1000::/20",
	"3fff:2000::/19",
	"3fff:4000::/18",
	"3fff:8000::/17",
}

func isOpenNetworkRule(name string) bool { return name == openNetworkRuleName }

func openNetworkRule() v1.NetworkPolicyRule {
	return v1.NetworkPolicyRule{
		Name: openNetworkRuleName,
		Endpoints: []v1.PolicyNetworkEndpoint{{
			Port:       80,
			Ports:      []uint32{80, 443},
			TLS:        v1.NetworkTLSModeSkip,
			AllowedIPs: slices.Clone(openNetworkAllowedIPs),
		}},
		Binaries: policyBinaries("/**"),
	}
}

// isCanonicalOpenNetworkRule verifies that name and rule match Iwato's
// canonical open-network rule shape (exact public allowed_ips, ports 80/443,
// tls: skip, no credential binding, all binaries).
func isCanonicalOpenNetworkRule(name string, r v1.NetworkPolicyRule) bool {
	if !isOpenNetworkRule(name) || len(r.Endpoints) != 1 || len(r.Binaries) != 1 || r.Binaries[0].Path != "/**" {
		return false
	}
	e := r.Endpoints[0]
	if e.Host != "" || e.Path != "" || strings.TrimSpace(e.Protocol) != "" || e.TLS != v1.NetworkTLSModeSkip ||
		e.CredentialBinding != nil || e.AllowUninspectedCredentials || len(e.Rules) != 0 || len(e.DenyRules) != 0 {
		return false
	}
	if !slices.Equal(effectivePorts(e), []uint32{80, 443}) {
		return false
	}
	return slices.Equal(e.AllowedIPs, openNetworkAllowedIPs)
}

func hasOpenNetworkRule(rules map[string]v1.NetworkPolicyRule) bool {
	r, ok := rules[openNetworkRuleName]
	return ok && isCanonicalOpenNetworkRule(openNetworkRuleName, r)
}

func hasOpenNetworkPolicy(p *CurrentPolicy) bool {
	if p == nil {
		return false
	}
	return slices.ContainsFunc(p.Rules, func(r PolicyRuleView) bool { return r.Source == "open-network" })
}

// initialNetworkPolicies are the network rules a newly created sandbox starts
// with: its chosen presets plus iwato_open_network when OpenNetwork is on.
func initialNetworkPolicies(w Sandbox) map[string]v1.NetworkPolicyRule {
	rules := presetRules(w.Presets)
	if w.OpenNetwork {
		if rules == nil {
			rules = map[string]v1.NetworkPolicyRule{}
		}
		rules[openNetworkRuleName] = openNetworkRule()
	}
	return rules
}

func (s *Server) setSandboxOpenNetwork(name string, enabled bool) error {
	return s.updateSandboxes(func(list []Sandbox) ([]Sandbox, error) {
		for i := range list {
			if list[i].Name == name {
				list[i].OpenNetwork = enabled
				if !enabled && list[i].Carry != nil && len(list[i].Carry.Rules) > 0 {
					var carried map[string]v1.NetworkPolicyRule
					if json.Unmarshal(list[i].Carry.Rules, &carried) == nil {
						if _, ok := carried[openNetworkRuleName]; ok {
							delete(carried, openNetworkRuleName)
							if raw, err := json.Marshal(carried); err == nil {
								list[i].Carry.Rules = raw
							}
						}
					}
				}
				return list, nil
			}
		}
		return nil, errors.New("unknown sandbox")
	})
}

type supervisorOutdatedRuntime interface {
	SupervisorOutdated(context.Context, Sandbox) bool
}

func (s *Server) syncSandboxOpenNetwork(ctx context.Context, sb Sandbox) {
	rt, ok := s.rt.(presetRuntime)
	if !ok {
		return
	}
	base, _, err := rt.PolicyLayers(ctx, sb)
	if err != nil {
		log.Printf("sandbox %s: read policy for open network sync: %v", sb.Name, err)
		return
	}
	if err := s.setSandboxOpenNetwork(sb.Name, hasOpenNetworkRule(base)); err != nil {
		log.Printf("sandbox %s: save open network config: %v", sb.Name, err)
	}
}

// handleOpenNetwork turns open network mode on or off for a sandbox:
// POST /api/sandboxes/NAME/policy/open-network {"enabled": true|false}.
func (s *Server) handleOpenNetwork(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	sb, ok := s.sandboxFor(w, parts, 3)
	if !ok || !s.require(w, r, true) {
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if decode(w, r, &body) != nil {
		fail(w, 400, "invalid request")
		return
	}
	rt, ok := s.rt.(presetRuntime)
	if !ok {
		fail(w, 409, "policy unavailable")
		return
	}
	ctx, cancel := timeout(s.ctx, 30*time.Second)
	defer cancel()
	ctx = refuseDrift(withGatewayReads(ctx))
	defer s.lockPolicy(sb.Name)()
	exists, err := rt.Exists(ctx, sb)
	if err != nil {
		fail(w, 409, safeCLIError(err))
		return
	}
	if !exists {
		if err := s.setSandboxOpenNetwork(sb.Name, body.Enabled); err != nil {
			failErr(w, 409, err)
			return
		}
		jsonResponse(w, 200, map[string]any{"ok": true, "enabled": body.Enabled, "onCreate": true})
		return
	}
	before, _, err := rt.PolicyLayers(ctx, sb)
	if err != nil {
		failCode(w, 409, "policy_unverifiable", map[string]any{"detail": safeCLIError(err)}, "ポリシーを確かめられません: "+safeCLIError(err))
		return
	}
	if body.Enabled {
		if srt, ok := s.rt.(supervisorOutdatedRuntime); ok && srt.SupervisorOutdated(ctx, sb) {
			failCode(w, 409, "open_network_needs_recreate", nil, "このサンドボックスは古いスーパーバイザーで動いているため、原則許可モードを有効にできません。先に「作り直す」で更新してください（ホームは残ります）")
			return
		}
		if hasOpenNetworkRule(before) {
			if err := s.setSandboxOpenNetwork(sb.Name, true); err != nil {
				failErr(w, 409, err)
				return
			}
			jsonResponse(w, 200, map[string]any{"ok": true, "enabled": true})
			return
		}
		var ops []v1.PolicyMergeOperation
		if _, exists := before[openNetworkRuleName]; exists {
			ops = append(ops, v1.PolicyMergeOperation{RemoveRule: &v1.RemoveNetworkRule{RuleName: openNetworkRuleName}})
		}
		ops = append(ops, v1.PolicyMergeOperation{AddRule: &v1.AddNetworkRule{RuleName: openNetworkRuleName, Rule: openNetworkRule()}})
		if err := s.checkOps(ctx, sb, ops, "ambiguous_open_network", nil, "原則許可モードは今のポリシーと競合するため有効にできません"); err != nil {
			failCheck(w, err)
			return
		}
		version, err := rt.ApplyPolicyChange(withPolicyNote(ctx, "open-network", "Enable open network mode"), sb, ops)
		if err != nil {
			s.failGateway(ctx, w, sb, err)
			return
		}
		s.recordPolicyChange(sb.Name, PolicyChange{Version: version, Kind: "edit", Rule: openNetworkRuleName, At: time.Now().Unix()})
		if err := s.setSandboxOpenNetwork(sb.Name, true); err != nil {
			failErr(w, 409, err)
			return
		}
		jsonResponse(w, 200, map[string]any{"ok": true, "enabled": true, "version": version})
		return
	}
	if _, exists := before[openNetworkRuleName]; !exists {
		if err := s.setSandboxOpenNetwork(sb.Name, false); err != nil {
			failErr(w, 409, err)
			return
		}
		jsonResponse(w, 200, map[string]any{"ok": true, "enabled": false})
		return
	}
	ops := []v1.PolicyMergeOperation{{RemoveRule: &v1.RemoveNetworkRule{RuleName: openNetworkRuleName}}}
	version, err := rt.ApplyPolicyChange(withPolicyNote(ctx, "open-network", "Disable open network mode"), sb, ops)
	if err != nil {
		s.failGateway(ctx, w, sb, err)
		return
	}
	s.recordPolicyChange(sb.Name, PolicyChange{Version: version, Kind: "edit", Rule: openNetworkRuleName, At: time.Now().Unix()})
	if err := s.setSandboxOpenNetwork(sb.Name, false); err != nil {
		failErr(w, 409, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"ok": true, "enabled": false, "version": version})
}
