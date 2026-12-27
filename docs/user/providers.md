# Providers (credentials)

[日本語](ja/providers.md)

A provider holds a credential (a token, an API key, an OAuth grant) in OpenShell's gateway. Programs in a sandbox with the provider attached see only a placeholder in an environment variable; OpenShell's proxy replaces it with the real value when a request takes it to a destination that carries the credential. Iwato never shows the values again.

## Adding and attaching

Open **Providers** in the sidebar, choose a type, give the provider a name (it cannot be changed later; for example `github-personal`) and enter the value. Each type shows which variables it sets and where the value is sent.

Attach providers in the create form, or later with the sandbox menu's Providers. Attaching or detaching on a running sandbox takes effect after a restart: the sandbox shows "Restart pending" until then, and "Waiting to apply" while the sandbox picks the change up. A provider attached while a process runs reaches only processes started afterwards. Attaching one of Iwato's types adds its rule to the sandbox's policy (below); when a rule already there disagrees with it, attaching names the rule and offers to fix it.

Iwato's provider types:

| Type | Variables | Notes |
|---|---|---|
| Claude Code | `CLAUDE_CODE_OAUTH_TOKEN` | sign in with a Claude account (below), sent to api.anthropic.com |
| Grok Build | `XAI_OAUTH_TOKEN` | sign in with an xAI account (below) |
| Codex | `CODEX_CHATGPT_ACCESS_TOKEN`, `CODEX_CHATGPT_ACCOUNT_ID` | sign in with a ChatGPT account (below), sent to chatgpt.com/backend-api/codex and /backend-api/wham |
| OpenRouter | `OPENROUTER_API_KEY` | openrouter.ai/api |
| MCP server (OAuth) | `MCP_NAME_TOKEN` | a remote MCP server named by its URL (Atlassian's for Jira and Confluence, Linear, …), with OAuth (below); `claude` sends it to that URL |
| GitHub | `GH_TOKEN`, `GITHUB_TOKEN` | used by `gh` and git over HTTPS. Reads, clone and fetch; writes and push need approved proposals |
| Hugging Face | `HF_TOKEN`, `HUGGING_FACE_HUB_TOKEN` | downloads only; uploads need approved proposals. The file CDN (`*.hf.co` and the like) gets no value: approve its proposal as read only |
| Civitai | `CIVITAI_API_TOKEN`, `CIVITAI_TOKEN` | read and download only; generation (uses Buzz) needs approved proposals. Where downloads are redirected gets no value: approve that proposal as read only |
| Comfy Cloud | `COMFY_CLOUD_API_KEY`, `COMFY_API_KEY` | also runs workflows (uses credits) |
| fal | `FAL_KEY` | runs models (uses credits) on fal.run and its queue, starts uploads (rest.fal.ai) and reads the Platform API (api.fal.ai). Outputs and uploads are on fal's CDN (v3.fal.media and the like), which gets no value: approve those proposals without the credential, then upload again (fal-client turns to other storage when the CDN cannot be reached, and that proposal carries the key: never approve it with the credential). Realtime (WebSocket) needs an approved proposal. **Caution:** a sandbox with it can have fal post results to any URL (a queued run's `fal_webhook`) and send inputs to anyone's app on fal, so the sandbox's network policy no longer limits where data can go |
| Vast.ai | `VAST_API_KEY` | read and search offers only; creating instances needs approved proposals |
| RunPod | `RUNPOD_API_KEY` | read only (api.runpod.io, rest.runpod.io, api.runpod.ai, hapi.runpod.net); creating and starting pods and serverless runs need approved proposals |
| Modal | `MODAL_TOKEN_ID`, `MODAL_TOKEN_SECRET` | the `modal` CLI and Python client (gRPC over HTTP/2 to api.modal.com and api.modal2.com, and function calls to input-plane.*.modal.com); also runs and deploys apps (costs money). **Caution:** a sandbox with it can run code on Modal, which has open internet access, so the sandbox's network policy no longer limits where data can go, and that code can read the workspace's Modal Secrets |
| Cloudflare | `CLOUDFLARE_API_TOKEN` | read only (api.cloudflare.com/client/v4); deploys and DNS changes need approved proposals. Set `CLOUDFLARE_ACCOUNT_ID` yourself (it is not a secret) |
| Backblaze B2 | `B2_APPLICATION_KEY_ID`, `B2_APPLICATION_KEY` (also `RCLONE_B2_ACCOUNT`, `RCLONE_B2_KEY`) | B2's native API (the `b2` CLI, b2sdk, rclone's b2): the key goes only to the sign-in at api.backblazeb2.com. Reads and downloads only; uploads, deletes and bucket changes need approved proposals (uploads go to `pod-*.backblaze.com`, which gets no key). The sign-in returns a token valid 24 hours that the sandbox sees; make the key for only the buckets and capabilities you need. Not for the S3-compatible API |

Only GitHub, and Atlassian through its own type (since replaced by MCP server), were tried on real hardware so far.

To see a type's OpenShell profile, use View the profile as YAML. A tag tells where it comes from (shipped with Iwato, custom, or read from the gateway). A profile imported with OpenShell's CLI is read from the gateway and written out in OpenShell's YAML format, so the original file's comments and layout are not kept.

Providers of a profile Iwato does not ship, such as those made with OpenShell's CLI, are listed under Other with their profile id. They can be detached and deleted as usual; their values cannot be changed in Iwato.

## Where credentials go

A credential goes only to the policy's destinations that carry it ([ADR 0022](../adr/0022-iwato-owns-the-sandbox-policy.md)). Iwato's types have none of their own: attaching a provider adds its rule to the sandbox's policy, shown with **Credential: NAME**, and detaching takes out every destination that carries it. The rule allows what the type needs: GitHub reads (API GETs, GraphQL queries), clone and fetch; Claude Code, Grok Build and OpenRouter their APIs; an MCP server the tools it marks read-only; the others as in the table. The rule can be edited like any other.

Writes come from proposals. Approving one under a destination that carries a credential carries it too by default; for a host the credential is meant for, the approve dialog offers it, off by default. A provider is global, but its rules are per sandbox.

What the proxy cannot narrow, narrow in the credential itself:

- GitHub: GraphQL arguments and the branches a push writes are not matched. Use a [fine-grained token](https://docs.github.com/en/authentication/keeping-your-account-secure/managing-your-personal-access-tokens) limited to the repositories and permissions you need.
- MCP server: tools are allowed by name only, never by their arguments (which site or project): narrow the OAuth scopes. The tools allowed at first are those the server itself marks read-only (`readOnlyHint`): connect servers you trust, and check them with **Choose allowed tools**. Atlassian's URL ends with `?tools=all`, so every tool is called by its own name; without it, Atlassian reaches most tools through `execute` tools, which name the tool in their arguments and so are not read tools.

Providers made before this (each with a profile of its own) keep working as they were made and are marked so; add them again to have their rules in the policy.

## Custom providers

Add a custom one as YAML adds a provider type of your own as an OpenShell provider profile. Iwato lints it and runs its own checks before saving, and stores it as `profiles/ID.yaml` in the config folder (read when Iwato starts, so you can edit it with another editor). Ids starting with `iwato-` are reserved for Iwato's own. A custom profile needs `endpoints`: OpenShell gives the sandbox a credential only where an endpoint is bound to it (Iwato's own profiles have none, as attaching one adds Iwato's rule for it). OpenShell puts a credential only where its `auth_style` says (`bearer` or `basic`: the `Authorization` header; `header` with `header_name`; `query` with `query_param`; `path` with `path_template`), and without one only in `Authorization`: declare it when the service takes the key in another header, the query or the path. A placeholder sent anywhere else gets 403 `credential_placement_mismatch`.

## OAuth providers

For MCP servers, the Claude account sign-in and the xAI subscription, Iwato runs the sign-in, hands the refresh token to the gateway, which refreshes it from then on, and forgets it ([ADR 0009](../adr/0009-refresh-tokens-stay-in-the-gateway.md)). Iwato's config folder never holds a refresh token.

### MCP servers by URL

The type **MCP server (OAuth)** connects a remote MCP server that registers clients itself (dynamic client registration), such as Atlassian's (Jira and Confluence: `https://mcp.atlassian.com/v2/mcp?tools=all`, suggested in the URL field), Linear, Notion, Sentry, Cloudflare or Hugging Face. Enter its URL; the name, if left empty, comes from the host (`mcp.linear.app`: `linear`), and the variable is `MCP_NAME_TOKEN` (`MCP_LINEAR_TOKEN`). Iwato registers as `Iwato (NAME)`, so the server's page and its list of connected apps name the provider. The scopes the server lists are all checked at first: uncheck those you do not need. Allow it in the server's page; on another device such as a phone, after allowing, copy the address of the page that failed to open and paste it into Iwato. After you allow it, Iwato reads the server's tools once and shows the scopes granted, how many of its tools are allowed (at first those the server marks read-only), and the command that registers the server in the sandbox's `claude`. A server that gives clients a secret works too: the secret goes to the gateway with the refresh token. Servers that need a client registered beforehand (GitHub's, Asana's) cannot be connected this way.

The providers view shows the refresh state; Refresh now refreshes at once. When the grant needs authorizing again, use Reconnect (the same for the Claude sign-in and the xAI subscription); attached sandboxes need a restart after reconnecting, since the placeholder changes. Reconnect also reads the tools again, but a sandbox the provider is attached to keeps its rule: detach and attach the provider, or save the allowed tools, to take the new list.

The tools are chosen in the providers list: press **Choose allowed tools** in the provider's row (which counts them). The dialog lists the read-only tools and the others, checked if allowed; check or uncheck any of them and press **Save allowed tools**. Sandboxes the provider is attached to can then call the checked ones without approval, at once and without a restart. A policy proposal cannot name an MCP tool, so an agent cannot ask for one: allow it here. Methods a server takes beyond MCP's own (such as `events/list`) are not tools and pass only by name: write them in the same dialog, one per line ([ADR 0039](../adr/0039-the-owner-allows-an-mcp-servers-other-methods.md)). Other paths on the server's host (file downloads, a plain API) take ordinary rules: an agent proposes the methods and paths, or you add them in the policy tab, and they go without the provider's credential. A sandbox the provider was attached to before this was possible takes such proposals after you save the allowed tools once. The rule `provider_NAME_blocked` allows nothing; it is what lets OpenShell take these proposals ([ADR 0045](../adr/0045-an-mcp-servers-other-paths-take-rest-rules.md)). A reconnect keeps the choice for the tools still listed, and the methods. Deleting the provider removes its type too. Providers of different servers can be attached to one sandbox; two providers of the same server cannot, as OpenShell refuses two credentials for one destination.

A provider of the former **Atlassian** type shows as a type Iwato no longer offers: delete it and connect Atlassian again by its URL, then register the MCP in the sandbox with the new command (its variable is now `MCP_NAME_TOKEN`).

### Claude account sign-in for Claude Code

Iwato signs in with Claude Code's own public client id (not one Anthropic issued to Iwato), as `claude auth login` does. On the PC, Sign in with Claude comes back to Iwato by itself; on a phone, use **Sign in on a phone (paste a code)** and paste the code Claude's page shows (`code#…`). The sandbox's `claude` reads `CLAUDE_CODE_OAUTH_TOKEN`; Iwato also sets the token's scopes (`CLAUDE_CODE_OAUTH_SCOPES`, in `~/.config/iwato/env`) so that `/usage` works. Open a new terminal after attaching the provider to a running sandbox. claude.ai connectors stay off: the provider's rule does not allow their host. Check with `claude -p 'hello'`.

Anthropic's terms govern subscription (Free, Pro, Max) OAuth tokens: see [Legal and compliance](https://code.claude.com/docs/en/legal-and-compliance). Here only Claude Code in the sandbox uses the token, but Iwato signs in with Claude Code's client id. If the gateway's first refresh fails, Iwato says so.

Iwato no longer offers the "Claude Code (setup token)" type. A provider made with it keeps working and shows under "Other", where it can still be detached and deleted.

### ChatGPT sign-in for Codex

Iwato signs in to auth.openai.com with Codex's device code login (the same steps on a PC and a phone), using Codex's own public client id. Turn on device code authorization for Codex in ChatGPT's settings (Security) first. In the sandbox, the terminals write `~/.codex/auth.json` with the provider's placeholder for the token and your ChatGPT account id itself (not a secret; Codex checks it against your workspaces), only when there is none or it is Iwato's, so `codex` starts signed in; the gateway refreshes the token. A Codex provider signed in with an earlier version needs **Reconnect** once, then a restart: until then `codex` fails with `selected workspace missing from routing discovery`. Do not print that file: a placeholder in an agent's conversation stops it. If you ran `codex login` before, run `codex logout` and open a new terminal. Check with `codex exec 'hello'`. Codex's apps (connectors), plugins and telemetry are not in the provider's rule: approve or reject their proposals.

Iwato no longer offers the OpenAI API type. A provider made with it stays until you delete it in **Providers**: detach it, then delete it. For an API key, add a [custom provider](#custom-providers).

### Antigravity CLI

Iwato offers no sign-in for the Antigravity CLI (agy): since November 2026 Google has been reported to suspend Antigravity access, and sometimes whole accounts, when it is used through third-party software, and the sign-in Iwato made (with agy's own client, refreshed by the gateway) may count as such. Sign in with `agy` itself in the sandbox if you use it, with the preset Antigravity CLI in the sandbox for its sign-in and API ([agents](agents.md#antigravity-cli)); its token then sits in the sandbox (`~/.gemini/antigravity-cli/`), where programs there can read it, instead of only a placeholder. A provider made with an earlier version stays until you delete it in **Providers**; delete it, and delete `~/.gemini/antigravity-cli/antigravity-oauth-token`, which Iwato wrote with its placeholder.

### xAI subscription for Grok Build

Iwato signs in to auth.x.ai with a device code (the same steps on a PC and a phone), using Grok Build's own public client id (not one xAI issued to Iwato). In the sandbox, Iwato sets `GROK_AUTH_PROVIDER_COMMAND` for terminals (in `~/.config/iwato/env`, read by the standard image's shell) so that `grok` uses the token. If you ran `grok login` before, run `grok logout`. Check with `grok -p 'hello'`.

## Subscription usage

With `claude`, `codex` or `agy` installed and signed in to a subscription in a running sandbox, the sidebar shows **Subscription usage** under the totals: grouped by service, listing only the windows each service actually has (a model's own window, such as Claude's Fable week or Gemini's Claude and GPT models once used, is indented below). Each row shows its window tag, percentage, remaining time, a bar coloured at the resource levels of the settings (80% and 95% by default) and pace severity, and for weekly windows an even-pace mark with the projected pace multiplier (e.g. `1.4×` amber, `2.2×` red). Hovering shows full details and reset times, and a click (or tap) opens a chart of that window: its readings, the previous week's, an even pace and the forecast to the reset. Iwato keeps 8 weeks of readings in its config folder (`usage-history.jsonl`). An older reading is dimmed, with why on hover. On a phone it is in the ≡ menu. On Windows the tray icon's tooltip shows the same in a line per service.

Iwato asks each service's own CLI inside a running sandbox where it is installed and signed in (through Iwato's provider or its own login), every 5 minutes while a page is open (every 30 otherwise), and calls no usage API itself. No prompt is sent to a model:

- Claude: `claude`'s `get_usage` request, the data behind its `/usage`. Anthropic marks it experimental, so it may change
- Codex: `codex app-server`'s `account/rateLimits/read`
- Gemini (Antigravity): `agy -p /usage --output-format json`, which Google has said is fine to run

It stays with the sandbox last read while that one runs, as another may be signed in to another account. While that sandbox is stopped and no other can be read, the last reading stays, said to be older; once it is signed out or deleted, the row goes away. When it cannot be read, open the CLI in a terminal of that sandbox, sign in again if it asks, and update it if it is old. Grok is not shown yet.
