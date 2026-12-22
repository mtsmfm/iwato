# 0043. This PC's browser counts as this PC's through the tailnet too

- Status: Accepted
- Date: 2026-12-22

## Context

ADR 0041 marks a subscription as this PC's only when it is made at `http://127.0.0.1`, taken for the address the tray opens. But `openPage` (`launch.go`) opens the page's tailnet node when this PC reaches it, and with `tailnetOnly` (ADR 0028) `127.0.0.1` redirects there. On such a PC no subscription is marked, and the phones get every push while the PC is used.

## Decision

This supersedes which browsers ADR 0041 counts as this PC's; the rest of it stays.

- A subscription is this PC's when its request comes directly over loopback, or reaches the page's tailnet node from an address of one of this PC's network interfaces (the Tailscale app's)

## Consequences

- At the PC, phones stay quiet at either address
- The PC's subscription saved before this counts once its page is opened again
- A browser on this PC with notifications on at both addresses shows each push twice: turn them off at one
- Through `tailscale serve` (`-public-origin`) the PC's browser still does not count: the request comes from the proxy
- Using another PC than the one Iwato runs on still counts as away, as in ADR 0041
