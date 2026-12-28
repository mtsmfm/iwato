//go:build linux

package sandboxinit

import (
	"encoding/binary"
	"net"
	"net/netip"

	"github.com/google/nftables"
	"github.com/google/nftables/binaryutil"
	"github.com/google/nftables/expr"
	"github.com/jsimonetti/rtnetlink"
	"golang.org/x/sys/unix"
)

// redirect sends every TCP connection to a name's address or an outside one to
// the relay, and refuses the rest. The names' addresses are loopback ones:
// otherwise a server of the sandbox's own on that port would answer for the
// outside host.
func redirect() error {
	to := func(op expr.CmpOp, p netip.Prefix) []expr.Any {
		addr, mask := p.Masked().Addr().As4(), net.CIDRMask(p.Bits(), 32)
		return []expr.Any{
			&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseNetworkHeader, Offset: 16, Len: 4}, // the destination
			&expr.Bitwise{SourceRegister: 1, DestRegister: 1, Len: 4, Mask: mask, Xor: make([]byte, 4)},
			&expr.Cmp{Op: op, Register: 1, Data: addr[:]},
		}
	}
	tcp := func(op expr.CmpOp) []expr.Any {
		return []expr.Any{&expr.Meta{Key: expr.MetaKeyL4PROTO, Register: 1}, &expr.Cmp{Op: op, Register: 1, Data: []byte{unix.IPPROTO_TCP}}}
	}
	relay := relayAddr.As4()
	toRelay := []expr.Any{
		&expr.Immediate{Register: 1, Data: relay[:]},
		&expr.Immediate{Register: 2, Data: binaryutil.BigEndian.PutUint16(relayPort)},
		&expr.NAT{Type: expr.NATTypeDestNAT, Family: unix.NFPROTO_IPV4, RegAddrMin: 1, RegProtoMin: 2},
	}
	port80 := []expr.Any{
		&expr.Payload{DestRegister: 1, Base: expr.PayloadBaseTransportHeader, Offset: 2, Len: 2},
		&expr.Cmp{Op: expr.CmpOpEq, Register: 1, Data: binaryutil.BigEndian.PutUint16(80)},
	}

	c, err := nftables.New()
	if err != nil {
		return err
	}
	table := c.AddTable(&nftables.Table{Family: nftables.TableFamilyIPv4, Name: "iwato"})
	nat := c.AddChain(&nftables.Chain{Name: "relay", Table: table, Type: nftables.ChainTypeNAT, Hooknum: nftables.ChainHookOutput, Priority: nftables.ChainPriorityNATDest})
	rest := c.AddChain(&nftables.Chain{Name: "rest", Table: table, Type: nftables.ChainTypeFilter, Hooknum: nftables.ChainHookOutput, Priority: nftables.ChainPriorityFilter})
	add := func(chain *nftables.Chain, parts ...[]expr.Any) {
		var all []expr.Any
		for _, p := range parts {
			all = append(all, p...)
		}
		c.AddRule(&nftables.Rule{Table: table, Chain: chain, Exprs: all})
	}
	own := netip.MustParsePrefix("127.0.0.0/8")
	add(nat, to(expr.CmpOpEq, pool), tcp(expr.CmpOpEq), toRelay)
	add(nat, to(expr.CmpOpNeq, own), tcp(expr.CmpOpEq), toRelay)
	add(nat, to(expr.CmpOpEq, netip.PrefixFrom(policyLocal, 32)), tcp(expr.CmpOpEq), port80, toRelay)
	add(rest, to(expr.CmpOpEq, pool), tcp(expr.CmpOpNeq), []expr.Any{&expr.Reject{Type: unix.NFT_REJECT_ICMP_UNREACH, Code: 3}})
	add(rest, to(expr.CmpOpNeq, own), tcp(expr.CmpOpNeq), []expr.Any{&expr.Reject{Type: unix.NFT_REJECT_ICMP_UNREACH, Code: 3}})
	return c.Flush()
}

// addRoute gives outside addresses a route, without which connecting to them
// fails before redirect's rules see it.
func addRoute() error {
	lo, err := net.InterfaceByName("lo")
	if err != nil {
		return err
	}
	c, err := rtnetlink.Dial(nil)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Route.Replace(&rtnetlink.RouteMessage{
		Family: unix.AF_INET, Table: unix.RT_TABLE_MAIN, Protocol: unix.RTPROT_BOOT, Scope: unix.RT_SCOPE_LINK, Type: unix.RTN_UNICAST,
		Attributes: rtnetlink.RouteAttributes{OutIface: uint32(lo.Index), Src: loopback.AsSlice()},
	})
}

// originalDest is where a redirected connection was going.
func originalDest(c *net.TCPConn) (netip.AddrPort, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return netip.AddrPort{}, err
	}
	var to netip.AddrPort
	var gerr error
	err = raw.Control(func(fd uintptr) {
		// A sockaddr_in, which fits the only getter of this size.
		var m *unix.IPv6Mreq
		if m, gerr = unix.GetsockoptIPv6Mreq(int(fd), unix.SOL_IP, unix.SO_ORIGINAL_DST); gerr == nil {
			b := m.Multiaddr
			to = netip.AddrPortFrom(netip.AddrFrom4([4]byte(b[4:8])), binary.BigEndian.Uint16(b[2:4]))
		}
	})
	if err == nil {
		err = gerr
	}
	return to, err
}

// addAddress gives the loopback interface a second address: glibc takes a
// machine with 127.0.0.1 alone for one without IPv4, and then answers no
// IPv4-only lookup (curl -4).
func addAddress() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	r, err := unix.NewIfreq("lo:iwato")
	if err != nil {
		return err
	}
	a := policyLocal.As4()
	if err := r.SetInet4Addr(a[:]); err != nil {
		return err
	}
	return unix.IoctlIfreq(fd, unix.SIOCSIFADDR, r)
}
