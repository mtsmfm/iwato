# 0054. Reading without approval as the standard network mode

- Status: Accepted
- Date: 2026-12-29

## Context

A new sandbox may reach only what its presets allow ([ADR 0008](0008-default-deny-network-with-policy-advisor.md)): every other host waits for the owner. In a sandbox used every day, 42 of the 75 rules were not from presets, and 29 of those 42 only read. Approving those costs attention that the other 13 need. The open network mode ([ADR 0051](0051-open-network-mode-with-host-guard.md)) removes the question for everything, sending included.

What the approvals protect most is the owner's code and tokens leaving. Reading a public page sends little: a URL and some headers.

## Decision

A sandbox has one of three network modes, for public hosts that no rule names, on ports 80 and 443:

| Mode | Without a rule |
|---|---|
| Strict (`""`) | nothing |
| **Standard** (`read`) | `GET` and `HEAD`, within a limit |
| Open (`open`) | anything (ADR 0051) |

The create form starts at Standard. Existing sandboxes keep the mode they have, and the Policy tab switches it. A host that any rule names follows its rules only, in every mode.

In the standard mode netd inspects the connection and lets a request through when all of this holds:

- `GET` or `HEAD`, no body (not even an empty one with `POST`), no WebSocket upgrade, no `Authorization`
- The host is a public domain that ADR 0051's guard passes: not flagged by 1.1.1.2, not registered under 30 days ago, no IP address, no internal name or address
- The sandbox stays within what it may send. Only `Accept`, `Accept-Encoding`, `Accept-Language`, `Cache-Control`, `If-Modified-Since`, `If-None-Match`, `If-Range`, `Origin`, `Range` and `User-Agent` are sent; other headers (cookies, `Referer`, the program's own) are left out. Tokens are never put in

**The limit** is 256 KiB in 24 hours for the whole sandbox, not per host, or many hosts would add up. It counts the host's name, path, query and those headers. A value sent before costs 4 bytes instead of its length, so repeating a request is nearly free, while choosing among earlier values to say something is not. It is counted before any lookup, as the name itself reaches its owner's DNS server. Above it a request is refused as one without a rule is, and shown to the owner.

The number comes from Iwato's own development: the URLs an agent wrote in its commands came to at most 4 KB a day, and every Go module of the repository makes 31 KB of URLs, while its Go sources alone are 620 KB compressed with `xz`.

The mode is a rule with a reserved name in the policy (`iwato_read_network`), like the open network's, so the history, the YAML editor and netd's state need nothing new.

### Not done

- **Judging a request by how random it looks**: encodings avoid it, and hashes in ordinary URLs trip it. The limit needs no guess
- **Allowing `POST` with an empty body**: it changes things on the server

## Consequences

- Reading documentation, sources and packages of new hosts asks nothing
- It does not stop a malicious program from sending little: a token it can read, or a few files, fit into 256 KiB of URLs. It stops bulk, and the providers' tokens, of which a sandbox has only handles. Owners who need more choose Strict
- Page content of any public site reaches the agent, so instructions planted there do too. What they can make it send is what the mode limits
- Some `GET` requests change things (an unsubscribe link)
- Approving a rule for a host ends free reading of it: a rule for one `POST` has to include the reads that are needed. The agents' guide says so
- Connections are inspected: a program that does not trust the sandbox's CA, or speaks something other than HTTP on 443, still needs a rule. The owner sees most of these among the blocked traffic
- The count is in netd's memory: an update of Iwato starts it again
