# 0045. An MCP server's other paths take REST rules

- Status: Proposed
- Date: 2026-12-22

## Context

- A host can serve more than MCP: okihai, a job board, serves `/mcp` and, by signed URLs that need no token, files under `/files/**`. With only the provider's MCP endpoint on the host, OpenShell inspects every request there as MCP and answers `400 invalid_mcp_request` to a plain `GET`
- A REST proposal for the host is refused before the owner sees it ("would carry more than one L7 inspection contract", ADR 0039). Only `merge_policy` (`crates/openshell-policy/src/merge.rs`; proposals and `openshell policy update`) checks this, the same in v0.1.13 and `main` (v0.1.14-pre.6). A whole policy, which is what Iwato applies (ADR 0022), is not checked for it
- The supervisor does take several protocols on one host and port: it picks the endpoint with the most specific path, and an allow counts only for the protocol picked (`sandbox-policy.rego`, `_selected_l7_request_protocol`). A REST rule, even one for the whole host, does not let a refused tool through on `/mcp`
- `merge_policy` accepts a contract that the host and port of a conflicting policy already have. With one REST endpoint beside the MCP one, REST proposals for the host merge
- Alternatives:
  - A relay outside the sandbox under another host name: a new component on the credentials' side, and the server's signed URLs name the original host
  - The whole host as REST: no rule per tool
  - Fields in the provider's dialog for paths and methods, as for ADR 0039's methods: the owner would type what an agent can propose
  - Only tell the owner to add the first REST rule by hand: it works, but every server and sandbox needs it, and until then the agent gets a 400 that names no rule
  - Wait for OpenShell to compare contracts by path: no issue or pull request found

## Decision

- An MCP provider's initial rules get a second rule, `provider_NAME_blocked`: a REST endpoint on the path `/.iwato-blocked/NAME` of the server's host that denies every request. It allows nothing; it is there so that REST proposals for the host reach the owner
- It carries the provider's credential binding, so that detaching the provider removes it. Saving the provider's tools adds it to sandboxes attached before
- A rule approved for a path beside an MCP endpoint takes neither its rules nor its credential by default, also when the server's URL has no path and its endpoint covers the whole host

## Consequences

- Agents propose the methods and paths they need on an MCP server's host as on any other, and the owner approves them. Tools and methods beyond the core still cannot be proposed (ADR 0038, 0039)
- A path nobody allowed gets OpenShell's `403 policy_denied`, not `400 invalid_mcp_request`
- REST endpoints have no body limit, so large files pass; the MCP body limit stays on the MCP path
- The policy tab shows one more rule per MCP provider. Removing it only brings back the refusal of proposals
- A REST rule on a path more specific than the MCP endpoint's (`/mcp/x`) takes that path's requests from MCP inspection. The owner sees the path when approving
- When the server's URL has no path, a REST rule needs a path on the endpoint itself (a proposal's methods and paths become that; one added by hand in the policy tab does not, and is refused): write it in YAML
- With several rules on the host, a denied request can show on none of them in the policy tab (`docs/TODO.md`)
- It relies on `merge_policy` accepting contracts already there; the e2e checks it on each OpenShell bump. Drop the rule once OpenShell compares contracts by path
