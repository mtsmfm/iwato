package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"slices"
	"time"

	"iwato/internal/policy"
)

// A sandbox's network mode is what it may do with public hosts that no rule
// names, on ports 80 and 443: nothing, reading (ADR 0054), or anything (ADR
// 0051). A mode is a rule of the policy with a reserved name and a fixed content,
// for netd to know it by its name: hosts that are known to be bad, too new or
// addresses are refused in both, and credentials never go there.
const (
	networkStrict = ""
	networkRead   = "read"
	networkOpen   = "open"

	openNetworkRuleName = policy.OpenNetworkRuleName
	readNetworkRuleName = policy.ReadNetworkRuleName
)

var networkRules = map[string]string{networkRead: readNetworkRuleName, networkOpen: openNetworkRuleName}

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

func networkModeRule(name string) policy.Rule {
	e := policy.Endpoint{Port: 80, Ports: []uint32{80, 443}, AllowedIPs: slices.Clone(openNetworkAllowedIPs)}
	if name == openNetworkRuleName {
		e.TLS = policy.TLSModeSkip
	} else {
		e.Protocol, e.Enforcement = "rest", policy.EnforcementEnforce
		for _, m := range []string{"GET", "HEAD"} {
			e.Rules = append(e.Rules, policy.L7Rule{Allow: &policy.L7Allow{Method: m, Path: "/**"}})
		}
	}
	return policy.Rule{Name: name, Endpoints: []policy.Endpoint{e}, Binaries: policyBinaries("/**")}
}

// isCanonicalNetworkRule reports whether the rule is a network mode's, unchanged.
func isCanonicalNetworkRule(name string, r policy.Rule) bool {
	if !policy.NetworkModeRule(name) {
		return false
	}
	r.Name = name
	if len(r.Endpoints) == 1 {
		r.Endpoints = slices.Clone(r.Endpoints)
		r.Endpoints[0].Port, r.Endpoints[0].Ports = 80, effectivePorts(r.Endpoints[0])
	}
	got, err := json.Marshal(r)
	want, werr := json.Marshal(networkModeRule(name))
	return err == nil && werr == nil && bytes.Equal(got, want)
}

const networkModeKind = "network-mode" // of the commit that sets it

func networkModeSubject(mode string) string {
	return "Set the network mode: " + orDefault(mode, "strict")
}

// networkMode is the mode the rules have, by name as netd takes it.
func networkMode(rules map[string]policy.Rule) string {
	for _, mode := range []string{networkOpen, networkRead} {
		if _, ok := rules[networkRules[mode]]; ok {
			return mode
		}
	}
	return networkStrict
}

// initialNetworkPolicies are the network rules a newly created sandbox starts
// with: its chosen presets and its network mode.
func initialNetworkPolicies(w Sandbox) map[string]policy.Rule {
	return withNetworkMode(presetRules(w.Presets), w.Network)
}

// withNetworkMode adds the mode's rule.
func withNetworkMode(rules map[string]policy.Rule, mode string) map[string]policy.Rule {
	if name := networkRules[mode]; name != "" {
		if rules == nil {
			rules = map[string]policy.Rule{}
		}
		rules[name] = networkModeRule(name)
	}
	return rules
}

func (s *Server) setSandboxNetwork(name, mode string) error {
	return s.updateSandboxes(func(list []Sandbox) ([]Sandbox, error) {
		i := slices.IndexFunc(list, func(x Sandbox) bool { return x.Name == name })
		if i < 0 {
			return nil, errors.New("unknown sandbox")
		}
		list[i].Network = mode
		if c := list[i].Carry; c != nil && len(c.Rules) > 0 {
			var carried map[string]policy.Rule
			if err := json.Unmarshal(c.Rules, &carried); err != nil {
				return nil, err
			}
			maps.DeleteFunc(carried, func(rule string, _ policy.Rule) bool { return policy.NetworkModeRule(rule) })
			raw, err := json.Marshal(withNetworkMode(carried, mode))
			if err != nil {
				return nil, err
			}
			c.Rules = raw
		}
		return list, nil
	})
}

// syncSandboxNetwork saves the mode that the policy has after an edit.
func (s *Server) syncSandboxNetwork(ctx context.Context, sb Sandbox) {
	rt, ok := s.rt.(presetRuntime)
	if !ok {
		return
	}
	rules, err := rt.PolicyRules(ctx, sb)
	if err == nil {
		err = s.setSandboxNetwork(sb.Name, networkMode(rules))
	}
	if err != nil {
		log.Printf("sandbox %s: save its network mode: %v", sb.Name, err)
	}
}

// handleNetworkMode sets a sandbox's network mode:
// POST /api/sandboxes/NAME/policy/network {"mode": ""|"read"|"open"}.
func (s *Server) handleNetworkMode(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	sb, ok := s.sandboxFor(w, parts, 3)
	if !ok || !s.require(w, r, true) {
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if decode(w, r, &body) != nil || body.Mode != networkStrict && networkRules[body.Mode] == "" {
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
	defer s.lockPolicy(sb.Name)()
	before, err := rt.PolicyRules(ctx, sb)
	if err != nil {
		failCode(w, 409, "policy_unverifiable", map[string]any{"detail": safeCLIError(err)}, "ポリシーを確かめられません: "+safeCLIError(err))
		return
	}
	answer := map[string]any{"ok": true, "mode": body.Mode}
	if before == nil { // no policy yet; one outlives the sandbox's container
		answer["onCreate"] = true
	} else {
		want := networkRules[body.Mode]
		add := want != ""
		var ops []policy.MergeOperation // the removals first: a rule is added to one with the same endpoint
		for _, name := range []string{openNetworkRuleName, readNetworkRuleName} {
			if r, has := before[name]; has && name == want && isCanonicalNetworkRule(name, r) {
				add = false
			} else if has {
				ops = append(ops, policy.MergeOperation{RemoveRule: &policy.RemoveRule{RuleName: name}})
			}
		}
		if add {
			ops = append(ops, policy.MergeOperation{AddRule: &policy.AddRule{RuleName: want, Rule: networkModeRule(want)}})
		}
		if len(ops) > 0 {
			version, err := rt.ApplyPolicyChange(withPolicyNote(ctx, networkModeKind, networkModeSubject(body.Mode)), sb, ops)
			if err != nil {
				failPolicy(w, err)
				return
			}
			answer["version"] = version
			s.recordPolicyChange(sb.Name, PolicyChange{Version: version, Kind: "edit", Rule: cmp.Or(want, networkRules[networkMode(before)]), At: time.Now().Unix()})
		}
	}
	if err := s.setSandboxNetwork(sb.Name, body.Mode); err != nil {
		failErr(w, 409, err)
		return
	}
	jsonResponse(w, 200, answer)
}
