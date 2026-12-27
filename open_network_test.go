package main

import (
	"net/netip"
	"slices"
	"testing"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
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

func TestOpenNetworkFitsPresetsAndProviders(t *testing.T) {
	rules := presetRules(allBuiltinPresets())
	rules[openNetworkRuleName] = openNetworkRule()
	var scopes []credScope
	for _, p := range providerProfiles {
		initial, err := providerInitialRules(p.ID, "p")
		if err != nil {
			t.Fatalf("%s: %v", p.ID, err)
		}
		for k, r := range initial {
			rules[k] = r
		}
		scopes = append(scopes, boundScopes(initial, []ProviderInfo{{Name: "p", Profile: p.ID}})...)
	}
	if a := findEndpointAmbiguities(rules); len(a) > 0 {
		t.Fatalf("openNetworkRule conflicts with presets/providers: %v", a)
	}
	if cs := credentialConflicts(rules, scopes); len(cs) > 0 {
		t.Fatalf("openNetworkRule triggered credentialConflicts: %v", cs)
	}
}

func TestOpenNetworkCanonicalAndReservedName(t *testing.T) {
	canon := openNetworkRule()
	if !isCanonicalOpenNetworkRule(openNetworkRuleName, canon) {
		t.Fatal("openNetworkRule() must satisfy isCanonicalOpenNetworkRule")
	}
	if isCanonicalOpenNetworkRule("other", canon) {
		t.Fatal("non-reserved rule name must not be canonical")
	}
	modified := cloneRule(canon)
	modified.Endpoints[0].AllowedIPs = []string{"10.0.0.0/8"}
	if isCanonicalOpenNetworkRule(openNetworkRuleName, modified) {
		t.Fatal("modified allowed_ips must not be canonical")
	}
	if err := checkPolicyYAMLRule(openNetworkRuleName, modified); err == nil {
		t.Fatal("checkPolicyYAMLRule must reject modified iwato_open_network")
	}
	arbitraryHostless := v1.NetworkPolicyRule{
		Name:      "custom_hostless",
		Endpoints: []v1.PolicyNetworkEndpoint{{Port: 443, Ports: []uint32{443}, AllowedIPs: []string{"10.0.0.0/8"}}},
		Binaries:  policyBinaries("/**"),
	}
	if err := checkPolicyYAMLRule("custom_hostless", arbitraryHostless); err == nil {
		t.Fatal("checkPolicyYAMLRule must reject arbitrary hostless rules")
	}
	if got := freeRuleName(map[string]v1.NetworkPolicyRule{}, openNetworkRuleName); got == openNetworkRuleName {
		t.Fatalf("freeRuleName must never assign reserved name %s", openNetworkRuleName)
	}
}

func TestOpenNetworkPolicyYAMLRoundTrip(t *testing.T) {
	in := map[string]v1.NetworkPolicyRule{openNetworkRuleName: openNetworkRule()}
	doc, err := policyRulesYAML(in)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parsePolicyYAML([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	r, ok := parsed[openNetworkRuleName]
	if !ok {
		t.Fatalf("parsed YAML missing %s: %v", openNetworkRuleName, parsed)
	}
	if err := checkPolicyYAMLRule(openNetworkRuleName, r); err != nil {
		t.Fatalf("checkPolicyYAMLRule rejected openNetworkRule: %v", err)
	}
}

func TestInitialNetworkPoliciesOpenNetwork(t *testing.T) {
	off := initialNetworkPolicies(Sandbox{Name: "a"})
	if hasOpenNetworkRule(off) {
		t.Fatalf("expected no %s when OpenNetwork is false", openNetworkRuleName)
	}
	on := initialNetworkPolicies(Sandbox{Name: "b", OpenNetwork: true})
	if !hasOpenNetworkRule(on) {
		t.Fatalf("expected %s when OpenNetwork is true", openNetworkRuleName)
	}
}
