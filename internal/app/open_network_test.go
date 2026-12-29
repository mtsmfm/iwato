package app

import (
	"encoding/json"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"iwato/internal/policy"
)

func TestOpenNetworkAllowedIPsPublicOnly(t *testing.T) {
	prefixes := make([]netip.Prefix, 0, len(openNetworkAllowedIPs))
	for _, s := range openNetworkAllowedIPs {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			t.Fatalf("invalid CIDR %q: %v", s, err)
		}
		if p != p.Masked() {
			t.Fatalf("non-canonical CIDR %q (masked: %s)", s, p.Masked())
		}
		for _, prev := range prefixes {
			if prev.Overlaps(p) {
				t.Fatalf("overlapping CIDRs %s and %s", prev, p)
			}
		}
		prefixes = append(prefixes, p)
	}

	// Complete IANA special-use IPv4 and IPv6 blocks that must have zero overlap.
	excludedCIDRs := []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
		"169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "::ffff:0:0/96", "fc00::/7", "fe80::/10", "ff00::/8",
		"2001::/23", "2001::/32", "2001:2::/48", "2001:10::/28", "2001:20::/28",
		"2001:db8::/32", "2002::/16", "3fff::/20",
	}
	for _, ex := range excludedCIDRs {
		exP := netip.MustParsePrefix(ex)
		for _, p := range prefixes {
			if p.Overlaps(exP) {
				t.Errorf("openNetworkAllowedIPs entry %s overlaps excluded range %s", p, exP)
			}
		}
	}

	covered := func(ipStr string) bool {
		addr := netip.MustParseAddr(ipStr)
		return slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(addr) })
	}

	if hit := gatewayHit("", openNetworkAllowedIPs); hit != "" {
		t.Errorf("openNetworkAllowedIPs must not hit any host gateway, got %q", hit)
	}

	// Representative globally routable public IPs, including addresses right next to excluded blocks.
	allowed := []string{
		"1.1.1.1", "8.8.8.8", "9.255.255.254", "11.0.0.1",
		"93.184.216.34", "100.63.255.254", "100.128.0.1",
		"126.255.255.254", "128.0.0.1", "140.82.121.4",
		"169.253.255.254", "169.255.0.1",
		"172.15.255.254", "172.32.0.1",
		"192.167.255.254", "192.169.0.1",
		"198.17.255.254", "198.20.0.1",
		"203.0.112.1", "203.0.114.1", "223.255.255.254",
		"2001:4860:4860::8888", "2606:4700:4700::1111", "2a00:1450:4009::200e",
	}
	for _, ip := range allowed {
		if !covered(ip) {
			t.Errorf("public IP %s should be in openNetworkAllowedIPs", ip)
		}
	}
}

// The modes' rules go with every preset and provider, and stay what they are
// through the YAML editor, which takes no other content under their names.
func TestNetworkModeRules(t *testing.T) {
	for mode, name := range networkRules {
		rule := networkModeRule(name)
		rules := presetRules(allBuiltinPresets())
		var scopes []credScope
		for _, p := range providerProfiles {
			initial, err := providerInitialRules(p.ID, "p")
			if err != nil {
				t.Fatalf("%s: %v", p.ID, err)
			}
			maps.Copy(rules, initial)
			scopes = append(scopes, boundScopes(initial, []ProviderInfo{{Name: "p", Profile: p.ID}})...)
		}
		rules = withNetworkMode(rules, mode)
		if a := findEndpointAmbiguities(rules); len(a) > 0 {
			t.Errorf("%s: %v", name, a)
		}
		if cs := credentialConflicts(rules, scopes); len(cs) > 0 {
			t.Errorf("%s: %v", name, cs)
		}
		doc, err := policyRulesYAML(map[string]policy.Rule{name: rule})
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parsePolicyYAML([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		if err := checkPolicyYAMLRule(name, parsed[name]); err != nil || networkMode(parsed) != mode {
			t.Errorf("%s: %v, %q\n%s", name, err, networkMode(parsed), doc)
		}
		changed := cloneRule(rule)
		changed.Endpoints[0].AllowedIPs = []string{"10.0.0.0/8"}
		if checkPolicyYAMLRule(name, changed) == nil {
			t.Error(name, "is taken with another content")
		}
		if _, err := parsePresetYAML([]byte("id: x\nlabel: X\nnetwork_policies:\n  "+name+":\n    endpoints: [{host: a.example, port: 443}]\n    binaries: [\"/**\"]\n"), "x"); err == nil || !strings.Contains(err.Error(), "予約") {
			t.Error(name, "is taken from a preset", err)
		}
		if checkPolicyYAMLRule("other", rule) == nil || freeRuleName(nil, name) == name {
			t.Error(name, "is not reserved")
		}
	}
}

func TestLegacyOpenNetwork(t *testing.T) {
	c := testConfig()
	c.Sandboxes = []Sandbox{{Name: "a", LegacyOpenNetwork: true}, {Name: "b"}}
	b, _ := json.Marshal(c)
	path := filepath.Join(t.TempDir(), "iwato.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := readConfig(path)
	if err != nil || c.Sandboxes[0].Network != networkOpen || c.Sandboxes[0].LegacyOpenNetwork || c.Sandboxes[1].Network != networkStrict {
		t.Error(err, c.Sandboxes)
	}
}
