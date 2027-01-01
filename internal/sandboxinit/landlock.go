//go:build linux

package sandboxinit

import (
	"fmt"
	"net/netip"
	"slices"
	"unsafe"

	"golang.org/x/sys/unix"
)

const ruleNetPort = 2 // LANDLOCK_RULE_NET_PORT

// dockerDNS is where Docker's name server answers on a network of its user's,
// beside the port it listens on: the engine redirects it.
var dockerDNS = netip.MustParseAddr("127.0.0.11")

// neighbours are the ports of the addresses on the loopback.
func neighbours(addrs []string) (ports []uint16) {
	for _, s := range addrs {
		a, err := netip.ParseAddrPort(s)
		if err == nil && a.Addr().IsLoopback() && !slices.Contains(ports, a.Port()) {
			ports = append(ports, a.Port())
		}
	}
	return ports
}

// avoidPorts has this thread, and what it execs, connect to none of the ports
// over TCP. Landlock knows no addresses, and only what is allowed can be named.
// It needs Linux 6.7. The first versions do not see MSG_FASTOPEN, which
// guardSockets refuses.
func avoidPorts(ports []uint16) error {
	if len(ports) == 0 {
		return nil
	}
	handled := [2]uint64{0, unix.LANDLOCK_ACCESS_NET_CONNECT_TCP} // landlock_ruleset_attr: files, network
	set, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&handled)), unsafe.Sizeof(handled), 0)
	if e != 0 {
		return fmt.Errorf("something else listens in the container, and Landlock cannot keep programs from it: %w", e)
	}
	defer unix.Close(int(set))
	for p := range 1 << 16 {
		if slices.Contains(ports, uint16(p)) {
			continue
		}
		rule := [2]uint64{unix.LANDLOCK_ACCESS_NET_CONNECT_TCP, uint64(p)} // landlock_net_port_attr
		if _, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, set, ruleNetPort, uintptr(unsafe.Pointer(&rule)), 0, 0, 0); e != 0 {
			return fmt.Errorf("landlock: %w", e)
		}
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, set, 0, 0); e != 0 {
		return fmt.Errorf("landlock: %w", e)
	}
	return nil
}
