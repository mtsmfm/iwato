/* SPDX-License-Identifier: MIT
 *
 * Copyright (C) 2017-2023 WireGuard LLC. All Rights Reserved.
 */

package device

import (
	"time"

	"github.com/tailscale/wireguard-go/conn"
)

// rehandshake starts a handshake with the peer that sent transport data
// under a session this side no longer has (expired, or its keys zeroed). A
// peer whose clock stopped while it was suspended (Go's monotonic clock on a
// sleeping phone) keeps sending under keys this side has dropped, and on its
// own retries only after KeepaliveTimeout+RekeyTimeout.
//
// The sender is the index's peer or, for an index no longer known, the peer
// the packet's endpoint names: Tailscale's endpoints return the peer's public
// key in hex from DstToString. The packet is not authenticated, so this at
// most sends an initiation to that peer's own endpoint, once a second per
// device (and once per RekeyTimeout per peer, in SendHandshakeInitiation).
func (device *Device) rehandshake(peer *Peer, ep conn.Endpoint) {
	var pk NoisePublicKey
	if peer == nil && (ep == nil || pk.FromHex(ep.DstToString()) != nil) {
		return
	}
	now := time.Now().UnixNano()
	last := device.rehandshakeAt.Load()
	if now-last < int64(time.Second) || !device.rehandshakeAt.CompareAndSwap(last, now) {
		return
	}
	go func() {
		if peer == nil {
			if peer = device.LookupPeer(pk); peer == nil {
				return
			}
		}
		device.log.Verbosef("%v - Received data under a session this side dropped; sending handshake initiation", peer)
		peer.SendHandshakeInitiation(false)
	}()
}
