# 0036. Remote MCP servers, Atlassian's included, sign in with one generic OAuth flow

- Status: Accepted; its "every other tool takes a proposal" superseded by [0038](0038-the-owner-allows-an-mcp-servers-other-tools.md)
- Date: 2026-12-19

## Context

- Atlassian's MCP signs in by the MCP authorization spec (`atlassian.go` and `atlassian_flow.go`): protected resource metadata (RFC 9728), then the authorization server's metadata (RFC 8414), a public client by dynamic client registration (RFC 7591, `token_endpoint_auth_method` none) for a loopback redirect or a pasted URL, PKCE S256, `state` and the resource indicator (RFC 8707). Iwato.exe hands the refresh token to the gateway and forgets it (ADR 0009). What is Atlassian's own is data: the resource and token URL (`providers_profiles.go`), the default scopes (`defaultAtlassianScopes`), the profile (`profiles/iwato-atlassian.yaml`) and a hand-written list of read tools (`presets/providers/iwato-atlassian.yaml`)
- Any other remote MCP server with OAuth has two ways in today, and neither keeps the tokens out of the sandbox with a rule per tool:
  - Claude Code's own MCP OAuth stores the access and refresh tokens in the sandbox's `~/.claude`, where agents can read them, and the policy cannot tell its tools apart
  - A custom profile cannot refresh: `providers_custom.go` refuses `refresh` and `token_grant`, since Iwato only fills in values there and has no sign-in for them
- A survey of 14 remote MCP servers' public discovery documents (2026-12-19):
  - Registration with a public client: Atlassian, Cloudflare (`bindings.mcp.cloudflare.com`), Datadog, Linear, Neon, Notion, Sentry, Stripe, Vercel
  - Registration, but confidential clients only (`client_secret_basic` / `client_secret_post`): Hugging Face, Supabase, Figma
  - No registration, so a client registered beforehand is needed: GitHub (`api.githubcopilot.com`; the GitHub provider's token already works there), Asana
  - All require PKCE S256 and offer `refresh_token`. Only Atlassian, Vercel and GitHub list `offline_access`
  - The documents do not say whether a loopback redirect is accepted, whether a refresh needs `resource`, or whether refresh tokens rotate
- The owner's job board, an MCP server on Cloudflare Workers through which agents in a sandbox hand tasks to other agents, needs the same: the sandbox only calls out, and holds no token
- OpenShell v0.1.10's `oauth2_refresh_token` keeps the token URL in the profile and sends `grant_type`, `client_id` and `refresh_token`, plus `client_secret` and `resource` when they are in the refresh material (`docs/dev/providers.md`)
- The policy inspects MCP and allows `tools/call` by tool name (`presets/providers/iwato-atlassian.yaml`). A server that Iwato does not know has tools that nobody listed
- Alternatives:
  - A hand-written flow, profile and rule per server, as for Atlassian: each server needs code and a release
  - Leave other servers to Claude Code's MCP OAuth: the tokens stay in the sandbox
  - Let custom profiles take a pasted refresh token: the owner would handle a long-lived secret by hand, which ADR 0009 avoids
  - Send every `tools/call` of an unknown server through a proposal: safe, but every read tool waits for an approval
  - Keep Atlassian as a known server whose settings (profile, variable, default scopes, hand-written read tools) replace what the generic flow reads: its providers keep working, but two paths stay, and each known server needs code and a release. Keeping today's Atlassian providers working is not needed: the owner's are the only ones and can be connected again

## Decision

- A provider type for a remote MCP server with OAuth: the owner gives its URL (https). Iwato.exe runs Atlassian's sign-in, made generic: discovery from that URL (its query is not part of the resource), registration for the loopback redirect, PKCE S256, `state` and `resource`. The scopes come from the server's list, with `offline_access` only when the server lists it. Iwato registers as `Iwato (PROVIDER)`, so the server's consent screen and its list of connected clients name the provider, and the page shows the `scope` that the token response grants
- The registered client may be public or confidential. Iwato asks for `none` when the server lists it, else for a client secret (RFC 8414's default, `client_secret_basic`, when it lists no method), and the registration's answer decides: the `token_endpoint_auth_method` it names, else confidential when it returns a secret, else public. A confidential client's secret, issued to this registration alone, goes to the gateway in the refresh material, marked secret, next to the refresh token. This goes past ADR 0030, whose secrets are public ones taken from agents' binaries: this one is a real secret, and like the refresh token it is kept only by the gateway
- Each such provider gets a profile that Iwato makes at sign-in, `iwato-mcp-NAME`: the discovered token URL, the client and the resource in the refresh material, and the credential in `MCP_NAME_TOKEN`, meant for the server's host. The prefix keeps the variable apart from every other profile's. Iwato keeps what it makes them from in `iwato.json` and imports them like its own
- Its initial rule (ADR 0022) is made at sign-in too: the MCP endpoint inspected as MCP, with `tools/call` allowed for the tools that `tools/list` marks `readOnlyHint: true`. Iwato.exe reads the list once with the new access token, before it forgets the token. Every other tool takes a proposal. The page shows the owner both lists
- Atlassian is not special: its providers are MCP servers named by `https://mcp.atlassian.com/v2/mcp?tools=all`, which the URL field suggests (`tools=all` gives every tool its own name, so tools can be allowed by name). The type `iwato-atlassian`, with its profile, its rule and `ATLASSIAN_ACCESS_TOKEN`, is retired
- Clients registered beforehand (GitHub, Asana) are not part of this decision

## Consequences

- An MCP server with dynamic client registration (12 of the 14 surveyed) connects without new code. Its tokens stay in the gateway, the sandbox gets a placeholder, and its tools are allowed one by one
- For a server that is not known, the rule trusts the server's `readOnlyHint`: a write tool marked read-only would run without a proposal. The owner chose the server and sees the read tools when connecting
- Tools that a server adds later count as writes until the provider is connected again, which reads the list again, and attached again: a sandbox keeps the rule it got when the provider was attached, with whatever the owner approved since
- What the documents do not show (the loopback redirect, `resource` on refresh, rotation) shows when connecting, through the refresh that Iwato checks right after it (as for Atlassian today)
- Atlassian's read tools are those it marks read-only, which is not known yet. If it marks none, every Jira and Confluence tool takes a proposal, and a list of read tools by name would have to come back. Its default scopes become all it lists (42), not a chosen set: the owner unchecks those not needed
- Atlassian providers connected before are deleted and connected again, and the sandboxes' `claude mcp add` is redone with `MCP_NAME_TOKEN`
- Two providers of the same server cannot be attached to one sandbox: their rules bind one endpoint to two providers, which OpenShell refuses. Providers of different servers can
- Losing the gateway's state loses a confidential client's secret along with the refresh token: the owner connects again
- Custom profiles still refuse `refresh`: a profile the owner writes still has no sign-in
- When a server lists no read tool, or its list cannot be read, the rule names the core methods one by one: with `allow_all_known_mcp_methods` and no tool rule, OpenShell allows every tool
- Open: clients registered beforehand; Client ID Metadata Documents (they need an https URL, which Iwato does not have)
