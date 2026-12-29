package policy

import (
	"errors"
	"fmt"
	"net/netip"
)

var ErrBlockedIP = errors.New("destination IP is not permitted")

var (
	prefixIPv4Zero          = netip.MustParsePrefix("0.0.0.0/8")
	prefixIPv4Loopback      = netip.MustParsePrefix("127.0.0.0/8")
	prefixIPv4RFC1918A      = netip.MustParsePrefix("10.0.0.0/8")
	prefixIPv4RFC1918B      = netip.MustParsePrefix("172.16.0.0/12")
	prefixIPv4RFC1918C      = netip.MustParsePrefix("192.168.0.0/16")
	prefixIPv4CGNAT         = netip.MustParsePrefix("100.64.0.0/10")  // includes Tailscale 100.64/10 & Alibaba metadata 100.100.100.200
	prefixIPv4LinkLocal     = netip.MustParsePrefix("169.254.0.0/16") // includes cloud metadata 169.254.169.254
	prefixIPv4IETF          = netip.MustParsePrefix("192.0.0.0/24")
	prefixIPv4TestNet1      = netip.MustParsePrefix("192.0.2.0/24")
	prefixIPv46to4Relay     = netip.MustParsePrefix("192.88.99.0/24")
	prefixIPv4Benchmark     = netip.MustParsePrefix("198.18.0.0/15")
	prefixIPv4TestNet2      = netip.MustParsePrefix("198.51.100.0/24")
	prefixIPv4TestNet3      = netip.MustParsePrefix("203.0.113.0/24")
	prefixIPv4Multicast     = netip.MustParsePrefix("224.0.0.0/4")
	prefixIPv4Reserved      = netip.MustParsePrefix("240.0.0.0/4")
	prefixIPv6NAT64WellKnwn = netip.MustParsePrefix("64:ff9b::/96")
	prefixIPv6Discard       = netip.MustParsePrefix("100::/64")
	prefixIPv6Teredo        = netip.MustParsePrefix("2001::/32")
	prefixIPv6IETF          = netip.MustParsePrefix("2001::/23")
	prefixIPv6Doc           = netip.MustParsePrefix("2001:db8::/32")
	prefixIPv66to4          = netip.MustParsePrefix("2002::/16")
	prefixIPv6Doc3FFF       = netip.MustParsePrefix("3fff::/20")
	prefixIPv6ULA           = netip.MustParsePrefix("fc00::/7") // includes Tailscale fd7a:115c:a1e0::/48 & AWS fd00:ec2::254
	prefixIPv6LinkLocal     = netip.MustParsePrefix("fe80::/10")
	prefixIPv6Multicast     = netip.MustParsePrefix("ff00::/8")
	prefixIPv6GlobalUnicast = netip.MustParsePrefix("2000::/3")
)

// IsPublicEgressIP reports whether addr is a globally routable public unicast
// address safe for unprivileged egress. IPv4-mapped IPv6 (::ffff:a.b.c.d),
// NAT64 (64:ff9b::/96), 6to4 (2002::/16), and Teredo
// (2001::/32) addresses are unwrapped or rejected so private/loopback/metadata
// IPv4 targets cannot be smuggled inside IPv6 literals or AAAA records.
func IsPublicEgressIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return isPublicIPv4(addr)
	}
	if addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return false
	}
	if prefixIPv6NAT64WellKnwn.Contains(addr) {
		raw := addr.As16()
		embedded := netip.AddrFrom4([4]byte{raw[12], raw[13], raw[14], raw[15]})
		return isPublicIPv4(embedded)
	}
	if prefixIPv66to4.Contains(addr) {
		raw := addr.As16()
		embedded := netip.AddrFrom4([4]byte{raw[2], raw[3], raw[4], raw[5]})
		return isPublicIPv4(embedded)
	}
	if prefixIPv6Teredo.Contains(addr) ||
		prefixIPv6IETF.Contains(addr) ||
		prefixIPv6Discard.Contains(addr) ||
		prefixIPv6Doc.Contains(addr) ||
		prefixIPv6Doc3FFF.Contains(addr) ||
		prefixIPv6ULA.Contains(addr) ||
		prefixIPv6LinkLocal.Contains(addr) ||
		prefixIPv6Multicast.Contains(addr) {
		return false
	}
	return prefixIPv6GlobalUnicast.Contains(addr)
}

func isPublicIPv4(a netip.Addr) bool {
	return !prefixIPv4Zero.Contains(a) &&
		!prefixIPv4Loopback.Contains(a) &&
		!prefixIPv4RFC1918A.Contains(a) &&
		!prefixIPv4RFC1918B.Contains(a) &&
		!prefixIPv4RFC1918C.Contains(a) &&
		!prefixIPv4CGNAT.Contains(a) &&
		!prefixIPv4LinkLocal.Contains(a) &&
		!prefixIPv4IETF.Contains(a) &&
		!prefixIPv4TestNet1.Contains(a) &&
		!prefixIPv46to4Relay.Contains(a) &&
		!prefixIPv4Benchmark.Contains(a) &&
		!prefixIPv4TestNet2.Contains(a) &&
		!prefixIPv4TestNet3.Contains(a) &&
		!prefixIPv4Multicast.Contains(a) &&
		!prefixIPv4Reserved.Contains(a)
}

// ParseAllowedPrefixes parses a list of CIDR strings or bare IP literals into
// canonical netip.Prefix entries.
func ParseAllowedPrefixes(cidrs []string) ([]netip.Prefix, error) {
	if len(cidrs) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, raw := range cidrs {
		if p, err := netip.ParsePrefix(raw); err == nil {
			if p.Addr().Is4In6() {
				u := p.Addr().Unmap()
				bits := p.Bits() - 96
				if bits < 0 {
					bits = 0
				}
				p = netip.PrefixFrom(u, bits)
			}
			out = append(out, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid allowed_ips entry %q: %w", raw, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

// publicIPs stands for every public address in a list of allowed ones.
var publicIPs = netip.Prefix{}

// CheckDestinationIP enforces Stage 6 (post-DNS IP guard):
//   - Any IP:port matching forbiddenEndpoints (e.g., Iwato's own admin/ingress
//     port on loopback, tailnet, or LAN) is unconditionally rejected.
//   - If explicitAllowed is non-empty (from an owner-authored endpoint that is
//     neither AdvisorProposed nor OpenNetwork), the IP must fall within one of
//     those explicit prefixes.
//   - Otherwise, the IP must be a globally routable public unicast IP.
func CheckDestinationIP(ip netip.Addr, port uint16, explicitAllowed []netip.Prefix, forbiddenEndpoints []netip.AddrPort) error {
	if !ip.IsValid() {
		return fmt.Errorf("%w: invalid IP", ErrBlockedIP)
	}
	canon := ip.Unmap()
	if isForbiddenAddr(canon, port, forbiddenEndpoints) {
		return fmt.Errorf("%w: %s:%d reaches a protected Iwato port", ErrBlockedIP, canon, port)
	}
	if len(explicitAllowed) > 0 {
		for _, p := range explicitAllowed {
			if p.Contains(canon) || p == publicIPs && IsPublicEgressIP(canon) {
				return nil
			}
		}
		return fmt.Errorf("%w: %s is outside endpoint allowed_ips", ErrBlockedIP, canon)
	}
	if !IsPublicEgressIP(canon) {
		return fmt.Errorf("%w: non-public destination %s requires an explicit allowed_ips grant", ErrBlockedIP, canon)
	}
	return nil
}

func isForbiddenAddr(ip netip.Addr, port uint16, forbidden []netip.AddrPort) bool {
	ip = ip.Unmap()
	// Linux connects 0.0.0.0 and :: to the local host.
	local := func(a netip.Addr) bool { return a.IsLoopback() || a.IsUnspecified() }
	for _, fb := range forbidden {
		if a := fb.Addr().Unmap(); fb.Port() == port && (a == ip || local(a) && local(ip)) {
			return true
		}
	}
	return false
}
