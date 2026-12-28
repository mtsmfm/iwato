//go:build linux

package sandboxinit

import (
	"container/list"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// The sandbox has no network: every name gets an address of its own in pool,
// which only tells the relay the name a program then connects to. Whether the
// name exists, and whether it is allowed, netd says at the connection.
var (
	pool        = netip.MustParsePrefix("127.128.0.0/9")
	policyLocal = netip.MustParseAddr("127.0.0.55")
	relayAddr   = netip.MustParseAddr("127.0.0.54")
	loopback    = netip.MustParseAddr("127.0.0.1")
)

const (
	policyHost = "policy.local"
	// maxNames are remembered: the least recently used goes first.
	maxNames = 1 << 16
	nameTTL  = 60 // seconds
)

type names struct {
	mu     sync.Mutex
	max    int
	next   uint32
	byName map[string]*list.Element
	byAddr map[netip.Addr]*list.Element
	used   list.List // of name, the last used first
}

type name struct {
	host string
	addr netip.Addr
}

func newNames(limit int) *names {
	return &names{max: limit, byName: map[string]*list.Element{}, byAddr: map[netip.Addr]*list.Element{}}
}

func (n *names) addr(host string) netip.Addr {
	n.mu.Lock()
	defer n.mu.Unlock()
	if e := n.byName[host]; e != nil {
		n.used.MoveToFront(e)
		return e.Value.(name).addr
	}
	if n.used.Len() >= n.max {
		old := n.used.Remove(n.used.Back()).(name)
		delete(n.byName, old.host)
		delete(n.byAddr, old.addr)
	}
	// In turn, so that a dropped name's address is long unused.
	base := pool.Addr().As4()
	for {
		n.next = n.next%(1<<(32-pool.Bits())-2) + 1
		a := netip.AddrFrom4([4]byte(binary.BigEndian.AppendUint32(nil, binary.BigEndian.Uint32(base[:])+n.next)))
		if n.byAddr[a] == nil {
			e := n.used.PushFront(name{host, a})
			n.byName[host], n.byAddr[a] = e, e
			return a
		}
	}
}

func (n *names) host(a netip.Addr) (string, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	e := n.byAddr[a]
	if e == nil {
		return "", false
	}
	n.used.MoveToFront(e)
	return e.Value.(name).host, true
}

// hostName is a DNS name as netd gets it, "" when it cannot be a host's.
func hostName(s string) string {
	s = strings.ToLower(strings.TrimSuffix(s, "."))
	if s == "" || len(s) > 253 {
		return ""
	}
	for label := range strings.SplitSeq(s, ".") {
		if label == "" || len(label) > 63 || strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return ""
		}
	}
	return s
}

// answer answers one DNS query, nil when it is not one.
func (n *names) answer(query []byte) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil || h.Response {
		return nil
	}
	q, err := p.Question()
	r := dnsmessage.Message{Header: dnsmessage.Header{ID: h.ID, Response: true, OpCode: h.OpCode, RecursionDesired: h.RecursionDesired, RecursionAvailable: true}}
	switch {
	case err != nil:
		r.RCode = dnsmessage.RCodeFormatError
	case h.OpCode != 0 || q.Class != dnsmessage.ClassINET:
		r.RCode = dnsmessage.RCodeNotImplemented
	default:
		r.Questions = []dnsmessage.Question{q}
		host := hostName(q.Name.String())
		var a netip.Addr
		switch {
		case host == "localhost" || strings.HasSuffix(host, ".localhost"):
			a = loopback
		case host == policyHost:
			a = policyLocal
		case !strings.Contains(host, ".") || strings.HasSuffix(host, ".in-addr.arpa") || strings.HasSuffix(host, ".ip6.arpa"):
			r.RCode = dnsmessage.RCodeNameError
		case q.Type == dnsmessage.TypeA:
			a = n.addr(host)
		}
		// Other types exist but have no records: programs then use the A.
		if a.IsValid() && q.Type == dnsmessage.TypeA {
			r.Answers = []dnsmessage.Resource{{
				Header: dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: nameTTL},
				Body:   &dnsmessage.AResource{A: a.As4()},
			}}
		}
	}
	b, err := r.Pack()
	if err != nil {
		return nil
	}
	return b
}

func (n *names) serveUDP(c net.PacketConn) {
	buf := make([]byte, 4096)
	for {
		size, from, err := c.ReadFrom(buf)
		if err != nil {
			return
		}
		if b := n.answer(buf[:size]); b != nil {
			_, _ = c.WriteTo(b, from)
		}
	}
}

func (n *names) serveTCP(c net.Conn) {
	defer c.Close()
	for {
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		var head [2]byte
		if _, err := io.ReadFull(c, head[:]); err != nil {
			return
		}
		q := make([]byte, binary.BigEndian.Uint16(head[:]))
		if _, err := io.ReadFull(c, q); err != nil {
			return
		}
		b := n.answer(q)
		if b == nil {
			return
		}
		if _, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...)); err != nil {
			return
		}
	}
}
