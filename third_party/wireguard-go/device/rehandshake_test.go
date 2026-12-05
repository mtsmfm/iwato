/* SPDX-License-Identifier: MIT
 *
 * Copyright (C) 2017-2023 WireGuard LLC. All Rights Reserved.
 */

package device

import (
	"encoding/hex"
	"net/netip"
	"testing"
	"time"

	"github.com/tailscale/wireguard-go/tun/tuntest"
)

// A dropped session: pair[0] no longer has the keys pair[1] still sends
// under (pair[1] slept through RejectAfterTime without counting it). A new
// session must come within a few seconds, not after pair[1]'s retry at 15 s.
func TestRehandshakeExpiredKeypair(t *testing.T) {
	pair := establishedPair(t)
	peer := onlyPeer(t, pair[0].dev)
	peer.keypairs.Lock()
	for _, kp := range []*Keypair{peer.keypairs.previous, peer.keypairs.current, peer.keypairs.next.Load()} {
		if kp != nil {
			kp.created = kp.created.Add(-RejectAfterTime)
		}
	}
	peer.keypairs.Unlock()
	pingWithin(t, pair, 3*time.Second)
}

// With the keys zeroed the index is unknown: the peer is the one the
// endpoint names (Tailscale's endpoints give the public key in hex).
func TestRehandshakeUnknownIndex(t *testing.T) {
	pair := establishedPair(t)
	peer := onlyPeer(t, pair[0].dev)
	peer.ZeroAndFlushAll()
	pair[0].dev.rehandshake(nil, keyEndpoint(hex.EncodeToString(peer.handshake.remoteStatic[:])))
	pingWithin(t, pair, 3*time.Second)
}

// establishedPair has a session whose handshake was long ago (minutes, on a
// phone that slept): SendHandshakeInitiation refuses within RekeyTimeout of
// the last handshake message sent.
func establishedPair(t *testing.T) testPair {
	pair := genTestPair(t, false)
	pair.Send(t, Ping, nil)
	pair.Send(t, Pong, nil)
	for _, p := range pair {
		peer := onlyPeer(t, p.dev)
		peer.handshake.mutex.Lock()
		peer.handshake.lastSentHandshake = time.Time{}
		peer.handshake.mutex.Unlock()
	}
	return pair
}

func onlyPeer(t *testing.T, d *Device) *Peer {
	d.peers.RLock()
	defer d.peers.RUnlock()
	for _, p := range d.peers.keyMap {
		return p
	}
	t.Fatal("no peer")
	return nil
}

// pingWithin sends pings from pair[1] to pair[0] until one arrives.
func pingWithin(t *testing.T, pair testPair, d time.Duration) {
	t.Helper()
	deadline := time.After(d)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		pair[1].tun.Outbound <- tuntest.Ping(pair[0].ip, pair[1].ip)
		select {
		case <-pair[0].tun.Inbound:
			return
		case <-deadline:
			t.Fatalf("no new session within %v", d)
		case <-tick.C:
		}
	}
}

type keyEndpoint string

func (keyEndpoint) ClearSrc()             {}
func (keyEndpoint) SrcToString() string   { return "" }
func (e keyEndpoint) DstToString() string { return string(e) }
func (keyEndpoint) DstToBytes() []byte    { return nil }
func (keyEndpoint) DstIP() netip.Addr     { return netip.Addr{} }
func (keyEndpoint) SrcIP() netip.Addr     { return netip.Addr{} }
