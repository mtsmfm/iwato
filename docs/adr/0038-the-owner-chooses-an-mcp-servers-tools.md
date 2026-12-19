# 0038. The owner chooses an MCP server's tools in the providers view

- Status: Accepted
- Date: 2026-12-19

## Context

- ADR 0036 allows the tools a server marks `readOnlyHint: true` and leaves every other tool to a proposal
- A proposal cannot name an MCP tool. OpenShell's `policy.local` (`crates/openshell-supervisor-network/src/policy_local.rs`, v0.1.10 to v0.1.13 and `main`) keeps only `method`, `path` and `command` of an allow, drops `params` (the tool's name), and sets no `mcp` options. An agent asking for `create_job` on the owner's job board was refused four times
- The policy tab adds methods and paths for REST. A second rule on the MCP endpoint, inspected another way, would be refused, and the provider's own rule is read-only there
- Alternatives:
  - Allow a tool from a denied `tools/call` in the policy tab, per sandbox: a second rule on the same endpoint next to the provider's, and the denial has to name the tool
  - Wait for OpenShell to keep the tool in proposals: its issue (#4679, which also found that approving such a proposal allows every tool) was closed as stale, and a fix commit (`e5a3648`) was never merged

## Decision

- The providers view's dialog lists all of a server's tools with checkboxes, the read ones checked at first. The rule names each tool anyway, so a read tool is left out as easily as another is added. The owner's choice is kept in the server's record (`iwato.json`) as the read tools denied (`deniedTools`) and the others allowed (`allowedTools`): records made before keep their read tools allowed. The provider's rule allows the checked tools
- Saving gives the sandboxes OpenShell has the provider attached to the new rule at once: the endpoints bound to the provider on the server's host, ports and path take the rule's tools and MCP options. No restart is needed
- Only tools the server listed can be chosen. A reconnect keeps the choice for the ones it still lists
- This supersedes ADR 0036's "every other tool takes a proposal"

## Consequences

- The board's `create_job`, a Jira write and the like are allowed per provider, for every sandbox it is attached to, not per sandbox
- Agents cannot ask for a tool through a proposal: the sandbox's agent notes tell them to ask the owner
- Tools a server adds later still need a reconnect to be listed, and a reconnect still leaves attached sandboxes' rules as they were until the owner saves the tools again or detaches and attaches
