# 0051. Open network mode with host guard

- Status: Proposed
- Date: 2026-12-27

## Context

By default Iwato runs every sandbox under OpenShell's default-deny network policy (ADR 0008, ADR 0022): every destination outside the sandbox's presets and providers waits for an explicit Policy Advisor approval. That gives strong control, but for general research, browsing, or installing ad-hoc packages and tools across many domains, approving each host one by one adds friction.

At the same time, relaxing egress must preserve two core boundaries:

1. **Credentials stay explicitly bound.** Tokens held by OpenShell providers (ADR 0006) must never be sent to arbitrary hosts, and attached providers' L7 restrictions (`access`, `rules`, `deny_rules`) must remain enforced on their bound endpoints.
2. **Known malicious and newly registered domains are blocked.** Even when general egress is open, connections to domains blocked by Cloudflare's malware-filtering resolver (`1.1.1.2`) or registered less than 30 days ago (RDAP) must be denied, and private/internal/CGNAT/loopback/metadata IP ranges must remain unreachable.

OpenShell v0.1.14 already supports hostless endpoints constrained by `allowed_ips` (`host: ""`, `ports: [80, 443]`, `tls: skip`, `binaries: ["/**"]`), and its policy engine (`sandbox-policy.rego`, `openshell-policy/src/ambiguity.rs`) gives any host-naming endpoint precedence over a hostless `allowed_ips` endpoint:

- A host-naming endpoint (a provider rule `_provider_*`, a preset rule, or an explicitly approved rule) shadows the hostless endpoint's connection config, keeps its own TLS termination, L7 enforcement, and `credential_binding`, and does not conflict with a hostless `tls: skip` rule in endpoint ambiguity validation.
- Because the hostless rule has no `protocol` (L4 only), it contributes zero L7 allows to any L7-inspected endpoint.
- Because the hostless rule has no `credential_binding` and uses `tls: skip`, no real provider token is ever substituted on hosts matched only by it.

However, upstream OpenShell v0.1.14 leaves two gaps for this use case:

- `PolicyDnsService` (`policy_dns/mod.rs`) skips endpoints with an empty host, so workloads resolving arbitrary domains via `127.0.0.53:53` fail unless they use the explicit HTTP proxy directly.
- Upstream performs no malware-filter (`1.1.1.2`) or domain-age (RDAP) check and allows direct IP literals under a hostless `allowed_ips` rule.

Alternatives considered:

- **Wildcard host rule (`host: "**"`)**: OpenShell's validator and Policy Advisor treat broad wildcard hosts differently from hostless `allowed_ips` endpoints and would create ambiguity conflicts with inspected host-naming rules.
- **Separate sidecar host-check service**: Running a separate HTTP server in the gateway image or on the Iwato host would require cross-container networking and auth across WSLc, Docker, and `e2e.sh` (which runs `openshell-gateway` without a container). `openshell-supervisor` already has direct outbound internet access and `reqwest` + `rustls` + `serde_json` in its dependency graph.

## Decision

Add a per-sandbox **open network mode** (`Sandbox.OpenNetwork` in `iwato.json`, toggleable at creation and live in the Policy tab) backed by a standard OpenShell network policy rule named `iwato_open_network`:

- **Standard reserved policy rule (`iwato_open_network`)**:
  - Hostless endpoint (`host: ""`), `ports: [80, 443]`, `tls: skip`, `binaries: ["/**"]`, no `credential_binding`. The rule name `iwato_open_network` is reserved in Iwato (rejected in hand edits, proposal approvals, and modified YAML; validated structurally against its canonical shape).
  - `allowed_ips` contains only globally routable public IPv4 CIDRs (excluding RFC 1918, CGNAT/Tailscale `100.64.0.0/10`, loopback, link-local/cloud metadata, unspecified, documentation, benchmarking, multicast, and reserved ranges) plus globally routable IPv6 CIDRs (`2000::/3` excluding `2001::/23`, `2001:db8::/32`, `2002::/16`, and `3fff::/20`). Because it is a standard OpenShell rule, the unpatched OpenShell gateway stores, validates, and serves it without modification.
- **Patched `openshell-supervisor` host guard (`internal/openshell/gateway/openshell.patch`)**:
  - Activated only for connections and DNS queries authorized by `iwato_open_network` when no host-naming endpoint matches. Existing upstream behavior for all other rules and explicit host-naming approvals is unchanged; explicitly approving a domain in Iwato overrides the host guard for that domain.
  - Rejects direct IP literals (including non-canonical octal/hex/shortened IPv4 forms), invalid DNS hostnames, `localhost`, cloud metadata hostnames, host-gateway aliases, and names without a valid ICANN registrable domain.
  - Extracts the ICANN registrable domain (using `/usr/share/publicsuffix/public_suffix_list.dat` installed via Ubuntu's `publicsuffix` package and copied along with `/etc/ssl/certs/ca-certificates.crt` into the `supervisor` image stage, with a built-in multi-label ccTLD fallback).
  - Checks the registrable domain in parallel (with bounded concurrency, bounded response sizes, safe redirect policies, and a bounded TTL cache: 6 hours for verdicts, 60 seconds for transient errors, 4-second timeout per lookup, preserving cached `Block` verdicts during eviction) against:
    1. Cloudflare malware-filtering DoH (`https://security.cloudflare-dns.com/dns-query`, `A` record returning `0.0.0.0` blocks). Once the apex passes, subdomains (`host != domain`) are also checked against `1.1.1.2` DoH so malicious tenants on shared hosting platforms (`*.pages.dev`, `*.github.io`, etc.) are caught.
    2. IANA RDAP bootstrap (`https://data.iana.org/rdap/dns.json`, cached 24 hours; cold-start failures retry without poisoning lookups as `Unsupported`) and the registry's RDAP domain endpoint (`eventAction == "registration"` less than 30 days old blocks).
  - Domains whose TLD has no RDAP server or omits registration dates (such as `.jp` or `.de`) and transient lookup failures fail open so legitimate domains remain usable while `1.1.1.2` still screens them.
  - Runs in both `PolicyDnsService` (before trusted DNS resolution, staging an observation on block, and composing uncovered ports when an explicit rule exists on another port) and explicit proxy / transparent egress (`CONNECT`, plain HTTP forward, `preauthorize_transparent_open`, and Linux `handle_transparent_tcp_connection`) using one shared cache, emitting a denial reason that names the guard verdict.
  - Enforces `!is_internal_ip` and supervisor-only DNS resolution (`AddressBinding::NameAuthorized`, ignoring sandbox `/etc/hosts`) alongside `allowed_ips`.
  - Lookup endpoints and the minimum domain age can be overridden via environment variables (`IWATO_HOST_CHECK_DOH_URL`, `IWATO_HOST_CHECK_RDAP_BOOTSTRAP_URL`, `IWATO_HOST_CHECK_MIN_AGE_DAYS`) for deterministic e2e testing.

## Consequences

- Sandboxes can opt into open port 80/443 egress without losing OpenShell's credential isolation, L7 provider enforcement, or SSRF/private-network protection.
- Toggling open network mode in the Policy tab takes effect immediately on running and stopped sandboxes via a normal policy revision (visible in policy history and YAML, and carried over on recreate).
- Existing WSLc sandboxes keep the supervisor image they were created with until recreated (`Recreate to update` in the UI); until recreated, an old supervisor will not resolve arbitrary domains through Policy DNS for `iwato_open_network` and will not run the host guard on proxy connections.
- `openshell.patch` gains the host guard module and small hooks in `policy_dns/mod.rs`, `proxy.rs`, and `proxy/destination.rs`, and must be rebased on OpenShell upgrades alongside the existing HTTP/2 and WebSocket patches.
- Non-HTTP(S) ports (outside 80 and 443) and direct IP literals still require explicit rules. Known limits are documented for users: IPv6 global-unicast LAN hosts cannot be distinguished by CIDR alone, transient `1.1.1.2`/RDAP outages fail open for 60 seconds, and because `iwato_open_network` uses `tls: skip`, it is a practical safety guardrail rather than a hard containment boundary against adversarial CDN domain fronting.
