# 0039. The owner allows an MCP server's methods beyond the core by name

- Status: Accepted; its "proposals for any MCP server Iwato connected stay impossible" superseded by [0045](0045-an-mcp-servers-other-paths-take-rest-rules.md) for REST paths
- Date: 2026-12-19

## Context

- A server can take methods beyond MCP's core: the owner's job board takes `events/list`, `events/poll` and `events/stream`. They are not tools, so `tools/list` does not list them and ADR 0038's dialog cannot offer them
- OpenShell (v0.1.10) allows such a method (an extension method) only by an allow rule naming it exactly: neither `allow_all_known_mcp_methods` nor a glob allows one (`data/sandbox-policy.rego`, `l7_mcp_extension_requires_an_exact_method_literal`). An agent calling `events/list` was denied ("MCP extension method has no matching exact allow rule")
- A proposal cannot add one. OpenShell keeps one MCP inspection contract per host and port, across rules and paths (`merge.rs`: the versions, `strict_tool_names`, `allow_all_known_mcp_methods` and the body limit). `policy.local` sets no `mcp` options, so a proposal's contract (versions `2025-11-25`, `allow_all_known_mcp_methods` false) never matches the provider's rule, and the proposal is refused when submitted ("would carry more than one L7 inspection contract"). Attaching the provider's token on approval comes too late
- OpenShell's open PR #4736 keeps `mcp.versions` in proposals but refuses `allow_all_known_mcp_methods`, so even then a proposal cannot match a provider's rule that has it
- Alternatives:
  - Always write the provider's rule without `allow_all_known_mcp_methods` (the core methods listed, as with no tool allowed), so that once #4736 is merged a proposal with the same versions matches: it waits on OpenShell, and the agent has to know the versions
  - Read the methods from the server: MCP has no list of a server's extension methods

## Decision

- The providers view's dialog (ADR 0038) also takes methods beyond the core by name, one per line. They are kept in the server's record (`iwato.json`, `allowedMethods`), and the provider's rule allows each with `allow: {method: NAME}`, next to the tools. Saving applies at once to the attached sandboxes, and a reconnect keeps them
- A name is exact: letters, digits and `. _ - /`, no glob. `tools/call` is refused: without a tool's name it would allow every tool

## Consequences

- An agent cannot ask for such a method either: the sandbox's agent notes tell it to ask the owner, who adds it in the dialog
- A core method written there is allowed by name too, which the rule already does (with `allow_all_known_mcp_methods`) or can do without harm (without it)
- Proposals for any MCP server Iwato connected stay impossible until OpenShell keeps a proposal's MCP contract compatible with the provider's
