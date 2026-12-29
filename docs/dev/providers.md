# Providers: how they work and how to check them on real hardware (Windows WSLc)

How a provider's credential reaches a program's request is in [architecture.md](architecture.md) (`providers*.go`, `internal/policy`, `internal/netd`). In CI no real service sees it; the steps below check that on real hardware.

Run `providers-check.sh` inside the sandbox (it never prints tokens). To get it there, paste it into a terminal or put it under the home.

## Profiles (profiles/)

Iwato's profiles are `profiles/ID.yaml`, in the format of OpenShell's provider profiles. They are embedded in the exe and read by `internal/policy` (`ParseProfileYAML`), which rejects unknown keys and what it does not support. What only the UI uses (display name, category heading, description, value field names, usage hints, experimental, OAuth, hint commands) is not in the YAML but in `providers_profiles.go`. **View the profile as YAML** in the providers panel shows the file (`GET /api/provider-profiles/ID`).

A provider's rule goes into the sandbox's policy when it is attached: a change to `presets/providers/` reaches a sandbox when the provider is attached again.

## Uninspected rules and providers

A credential goes only into inspected traffic (`protocol: rest` etc.). A rule that allows a provider's endpoint without inspection (L4, or `tls: skip`) would take its requests, so Iwato:

- does not attach a provider when the policy has such a rule, and names the rule. **Remove this destination from the rule, and attach** removes that endpoint from the rule and then attaches
- while attached, refuses approving a proposal as proposed and hand-added rules that allow the endpoint uninspected. Narrowing them to inspected methods and paths passes

On real hardware: in a sandbox without providers, approve curl → api.anthropic.com:443 with its L4 row checked (or add an uninspected rule) → attaching the claude provider is refused with the rule's name → **Remove this destination from the rule, and attach** → it attaches → the sandbox still starts after a restart.

## (a) gh api user

1. In the menu's **Providers**, add type GitHub, name `github-personal`, with a GitHub token (a fine-grained PAT etc.)
2. Choose `github-personal` under **GitHub** when creating a sandbox (or attach it from an existing sandbox's ⋯ → **Providers** and **Restart now**)
3. In a terminal, `sh providers-check.sh github`. Success: `GH_TOKEN` and `GITHUB_TOKEN` are placeholders and `login: <you>` is printed

On failure, look at denied requests in the **Policy** tab. `credential handle is not permitted on this request` means the destination does not carry the credential.

## (b) git clone / push (private repository)

1. In (a)'s sandbox, `sh providers-check.sh git OWNER/PRIVATE-REPO`. A successful clone means git sent the placeholder from the credential helper as Basic auth and `iwato-netd` substituted it
2. The GitHub provider's initial rule (ADR 0022) does not allow push (clone and fetch only). Commit in the clone and `git push`: it stops with 403 and a policy proposal appears (agents such as Claude Code propose on their own). Approving it adds a rule for the push's paths that carries the token by default (the approve dialog's credential choice); the push then goes through.
3. Retry `git push`. The token arrives without reattaching or restarting

## (c) claude (iwato-claude-subscription, experimental)

0. The standard image has no claude. Install it in the sandbox with mise (`mise use -g claude@latest`, the Agent CLIs preset) (the home `/home/dev` is always a volume, so no reinstall later)
1. Add a provider of type **Claude Code** as in (l)
2. Attach it to the sandbox and restart (or open a new terminal)
3. `sh providers-check.sh claude`. `PROVIDER-OK` means Claude Code runs on the placeholder and `iwato-netd` substitutes `Authorization: Bearer` to `api.anthropic.com`
4. Check interactive `claude` too: `/status` shows `CLAUDE_CODE_OAUTH_TOKEN` as the auth

To check, and on failure:

- In the Claude Code 2.1.287 binary, `CLAUDE_CODE_OAUTH_TOKEN` is used as the Bearer as is, without checking the format (`sk-ant-oat01-`). A version that checks the format would not work
- `ANTHROPIC_API_KEY` or `ANTHROPIC_AUTH_TOKEN`, if set, take precedence
- The provider's initial rule allows `api.anthropic.com` only. Telemetry and other destinations show up as proposals; approve or reject them

## (d) MCP servers by URL (iwato-mcp-NAME), Atlassian's first

[ADR 0036](../adr/0036-remote-mcp-servers-sign-in-with-a-generic-oauth-flow.md). The type **MCP server (OAuth)** takes a remote MCP server's https URL (`mcp_oauth*.go`):

- Discovery from the URL: the protected resource metadata at the URL's path, then at the root; the authorization server's RFC 8414 metadata, then OpenID Connect's
- A client registered as `Iwato (NAME)`. It is public when the registration answers without a secret, else confidential (`client_secret_post` or `client_secret_basic`)
- PKCE, `state` and `resource`
- The scopes default to all the server lists, plus `offline_access` only when it lists it

Iwato.exe hands the refresh token (and a confidential client's secret) to `iwato-netd`, which refreshes at the discovered token URL before the expiry. The sandbox gets only the placeholder. With the new access token, Iwato.exe reads `tools/list` once (`mcp_tools.go`). It sends initialize and notifications/initialized and reads every page, taking JSON or SSE answers, with the session id and the negotiated version. Then it makes the provider's profile and rule from an `MCPServer` in `iwato.json` (`mcp_servers.go`):

- Profile `iwato-mcp-NAME`, made at sign-in and again at start from `iwato.json`:
  - the credential: `MCP_NAME_TOKEN`, bearer, refreshed at the discovered token URL
  - material `client_id`, `refresh_token` and `resource`, plus `client_secret` (secret) and `token_endpoint_auth_method` for a confidential client
  - Claude Code's binaries; `iwato/credential-hosts` is the URL's host
- Rule: the URL's path and below, inspected as MCP. It allows `tools/call` for the tools the owner checks in the provider's dialog, at first those marked `readOnlyHint: true` ([ADR 0038](../adr/0038-the-owner-chooses-an-mcp-servers-tools.md); `POST /api/providers/NAME/tools` with every allowed tool, applied at once to attached sandboxes; the record keeps the read ones denied and the others allowed), whose names pass `strict_tool_names`. With none, the rule lists the core methods one by one, without `allow_all_known_mcp_methods`: with that and no tool rule, every tool is allowed. Next to the tools, it allows by name the methods beyond the core the owner writes in the same dialog (`methods`, kept as `allowedMethods`; [ADR 0039](../adr/0039-the-owner-allows-an-mcp-servers-other-methods.md)): no glob, not `tools/call`. A proposal cannot add one: `policy.local`'s proposals are REST, WebSocket or L4
- A second rule, `provider_NAME_blocked`: a REST endpoint on `/.iwato-blocked/NAME` that denies everything, so that the ambiguity check takes REST proposals for the server's other paths ([ADR 0045](../adr/0045-an-mcp-servers-other-paths-take-rest-rules.md))
- Deleting the provider deletes the profile and the record
- Reconnecting reads the tools again, but the rule of a sandbox the provider is attached to stays as it was. Detach and attach to take the new list
- Two providers of one server cannot share a sandbox: their rules bind the same endpoint to different providers, which Iwato refuses

The type `iwato-atlassian` (Atlassian's own profile and hand-written rule) is retired: its providers show as a type Iwato no longer offers, and are deleted and connected again by URL.

### Open points

- Atlassian: whether its tools carry `readOnlyHint`. The provider's dialog lists the read tools; if it shows none, every Jira or Confluence tool has to be allowed there. A list of Atlassian's read tools by name (as `iwato-atlassian`'s rule had) would then be the fix
- Lifetimes of the access and refresh tokens, and whether the refresh token rotates. Iwato's log (menu **Log**) shows them on connect, never the values:
  - `mcp oauth: NAME: token response fields ..., lifetimes map[expires_in:N ...] s, refresh_token true, scope "..."`: the exchange's response (`refresh_token_expires_in` etc. would show here)
  - `NAME: refreshed; access token lifetime ...`: the first refresh right after connecting
- Rotation: two successful **Refresh now** in a row mean `iwato-netd` stores and uses the new refresh token. A failure of the second points at storing the rotation

### Steps

1. Start the new exe. `iwato-atlassian` is no longer imported; a provider made with it shows as a type Iwato no longer offers
2. (Optional) In Windows PowerShell, check the metadata Iwato reads:

       curl.exe -s https://mcp.atlassian.com/.well-known/oauth-protected-resource/v2/mcp
       curl.exe -s https://auth.atlassian.com/.well-known/oauth-authorization-server/VCeDsk8ZHncYF1g234fKtc4lNipbBhu3

3. In Atlassian admin, check that Rovo MCP's "domain control" allows clients returning to localhost (127.0.0.1) (skip if not an admin)
4. Menu **Providers** → type **MCP server (OAuth)**, the URL `https://mcp.atlassian.com/v2/mcp?tools=all` (the URL field suggests it), name `atlassian-work` → **Connect to an MCP server** → uncheck the scopes not needed, **Ask for authorization** → **Allow on the server**. Atlassian's page names `Iwato (atlassian-work)`
   - Browser on the same PC: after logging in and allowing, Atlassian returns to `http://127.0.0.1:PORT/callback` with a page saying the authorization was received (「許可を受け取りました」). Iwato shows that it is connected, the scopes granted, how many tools are allowed, the command, and **Iwato refreshes it**
   - Phone (over the tailnet): the 127.0.0.1 page cannot open after allowing. Copy the URL from the address bar, paste it into Iwato's **Redirect URL** and **Send**
   - Without a return within 5 minutes the listener closes (start over)
5. The log has `mcp oauth: atlassian-work: N tools, M read-only`. Press **Refresh now** twice: both succeed and the expiry moves
6. Attach `atlassian-work` from the sandbox's ⋯ → **Providers** and **Restart now**
7. Register the MCP in a terminal with the command Iwato shows, in single quotes (with double quotes the shell writes the placeholder into the settings, which breaks after reconnecting):

       claude mcp add --transport http atlassian-work 'https://mcp.atlassian.com/v2/mcp?tools=all' --header 'Authorization: Bearer ${MCP_ATLASSIAN_WORK_TOKEN}'

8. `sh providers-check.sh mcp atlassian-work`. Success: `MCP_ATLASSIAN_WORK_TOKEN` is a placeholder and `MCP-OK ...` comes back. In interactive `claude`, `/mcp` shows atlassian-work connected and a Jira issue can be read
9. Narrowing by destination: sending the placeholder to another allowed destination gets 403 (substituted only on mcp.atlassian.com /v2/mcp)
10. The MCP keeps working in the same claude for over an hour (past the access token's expiry; the placeholder does not change on refresh)
11. Reconnect: revoke Iwato in Atlassian's profile (connected apps) → **Refresh now** (or the next automatic refresh) shows "Authorization needed again" → **Reconnect** to allow again. Sandboxes that have it become **Restart pending** (a new grant changes the placeholder); restart and repeat 8
12. Read tools: reading a Jira issue works and creating one is denied (the policy tab shows the denied `tools/call`). Checking the tool in the provider's dialog and saving makes creating work without a restart (the policy tab shows the change). Also note which `MCP-Protocol-Version` the requests carry and whether `claude` complains about the refused `DELETE` when it exits
13. Another server that registers public clients (Linear: `https://mcp.linear.app/mcp`, no name: `linear`) attached to the same sandbox works beside it. One that registers only confidential clients (Hugging Face: `https://huggingface.co/mcp`) shows `(client client_secret_basic ...)` (or `client_secret_post`) in the log's `waiting on` line, and refreshes the same way

On failure:

- "Cannot register a client with SERVER (dynamic client registration)": for Atlassian, possibly refused by domain control. Client ID Metadata Documents need metadata published at an https URL, which Iwato does not have, so they are not used
- "The first refresh failed": note the state and failure code (`invalid_target` / `invalid_request` would point at the refresh's form)
- The MCP fails in `/mcp` with "Authorization header ... rejected": does `claude mcp get NAME` still show `${MCP_NAME_TOKEN}`? If it shows the placeholder string, it was registered with double quotes; `claude mcp remove NAME` and redo 7. Also look at denied requests in the policy tab

## Model hubs, generation, GPU clouds and hosting (common)

`iwato-openrouter`, `iwato-huggingface`, `iwato-civitai`, `iwato-comfy-cloud`, `iwato-vastai`, `iwato-runpod`, `iwato-modal`, `iwato-cloudflare`, `iwato-backblaze` and `iwato-fal` are not checked against the real services. The comment at the top of each YAML gives the sources (official code and docs) and what could not be checked.

- **Substitution**: a value's variable holds a placeholder (`iwato_cred_v1_…`), replaced only where the profile's credential places it (`auth_style`: `bearer`/`basic` in `Authorization`, which also takes Basic and token; `header` in `header_name`; `query` in `query_param`), in requests to the policy's endpoints bound to the provider. In the body only for JSON at endpoints with `request_body_credential_rewrite: true`, up to 256 KiB (larger bodies fail, so Comfy Cloud enables it only for `/api/prompt`)
- **Download hosts (no value needed)**: Hugging Face's `cdn-lfs*.huggingface.co` and `*.hf.co` (Xet: `cas-bridge.xethub.hf.co` etc.), Civitai's signed-URL storage, Comfy Cloud's output storage and fal's CDN (`v3.fal.media` and the like: outputs at public URLs, uploads at signed URLs or with the CDN token `rest.fal.ai` returns) carry their own authorization in signed URLs, and clients send no value there. They are not in the providers' initial rules or `iwato/credential-hosts`: a bound endpoint would substitute the placeholder there too (the value could reach a CDN). They appear as ordinary proposals on the first download; check the host and approve the reads (inspected, so a stray placeholder stops with 403)
- **Writes and billing**: Hugging Face uploads, Civitai generation (Buzz), creating or deleting Vast.ai instances and RunPod pods, Cloudflare deploys, and Backblaze B2 uploads and deletes are not allowed by the providers' initial rules. They show up as proposals; approving one with the credential attached allows it (ADR 0022). OpenRouter inference, running Comfy Cloud workflows and fal runs are what those keys are for, so they are allowed

To check (each with `sh providers-check.sh NAME`, never printing tokens; add a provider of the type, attach it and restart first):

## (e) OpenRouter (iwato-openrouter)

1. Type **OpenRouter**, value: an OpenRouter API key (`sk-or-...`)
2. `sh providers-check.sh openrouter`. Success: `OPENROUTER_API_KEY` is a placeholder, `GET /api/v1/key` is 200 and a chat reply comes back. By hand:

       curl -s https://openrouter.ai/api/v1/models -H "Authorization: Bearer $OPENROUTER_API_KEY" | head -c 200

3. Python SDK: `OpenAI(base_url="https://openrouter.ai/api/v1", api_key=os.environ["OPENROUTER_API_KEY"])`.

## (f) Hugging Face (iwato-huggingface)

1. Type **Hugging Face**, value: a User Access Token (`hf_...`; read is enough)
2. `sh providers-check.sh huggingface`. Success: `HF_TOKEN` and `HUGGING_FACE_HUB_TOKEN` are placeholders, `name: <you>`, and `hf auth whoami` (older: `huggingface-cli whoami`) prints your name. Install `hf` with `uv tool install huggingface_hub` or `pip install --user huggingface_hub` (approve pypi.org etc. as proposals)
3. The last line's small download triggers proposals for the CDN (`cdn-lfs*.huggingface.co` or `*.hf.co`). Approve the reads, retry, and expect `200 https://…`. Also try `hf download OWNER/REPO` on a gated or private model
4. git: `git clone https://huggingface.co/OWNER/REPO` (private: `https://USER:$HF_TOKEN@huggingface.co/...`; a Basic password placeholder is substituted too)
5. To check: the destinations of Xet transfers (`hf_xet`: `cas-server.xethub.hf.co`, `cas-bridge.xethub.hf.co` etc.) and `hf.co` short URLs. See denied requests in the policy tab. Uploads (`hf upload`) propose `POST /api/…/commit/…` etc.

## (g) Civitai (iwato-civitai)

1. Type **Civitai**, value: a Civitai API key (account settings)
2. `sh providers-check.sh civitai`. Success: `CIVITAI_API_TOKEN` and `CIVITAI_TOKEN` are placeholders, `/api/v1/me` returns your data and the favourites list comes back (`CIVITAI_TOKEN` as Bearer; a `?token=` query is not substituted)
3. Download: `curl -fLOJ -H "Authorization: Bearer $CIVITAI_TOKEN" https://civitai.com/api/download/models/ID` with a model that needs a login. The storage host (unknown) shows up as a proposal; approve the reads and add the host name to this document and the profile's comment
4. Generation (`POST /v2/consumer/workflows` on orchestration.civitai.com) is proposed (approving it with the token attached allows it). It spends Buzz, so try a cheap one

## (h) Vast.ai (iwato-vastai)

1. Type **Vast.ai**, value: a Vast.ai API key (for narrower permissions, one made with `vastai create api-key --permission_file`)
2. Install `vastai` (`uv tool install vastai` or `pip install --user vastai`). `vastai set api-key` is not needed (it reads VAST_API_KEY)
3. `sh providers-check.sh vastai`. Success: `VAST_API_KEY` is a placeholder, `vastai show user` returns the account and `vastai search offers` (PUT /api/v0/search/asks/) lists offers
4. `vastai create instance …` is proposed (it costs money). If approved, check through `vastai destroy instance ID` afterwards (DELETE, also proposed)
5. To check: whether `--explain` shows only console.vast.ai/api/v0. cloud.vast.ai and run.vast.ai (serverless, with the key in the JSON body) are not in the provider's rule

## (i) Comfy Cloud (iwato-comfy-cloud)

1. Type **Comfy Cloud**, value: a platform.comfy.org API key (`comfyui-...`; the API needs a paid subscription)
2. `sh providers-check.sh comfy`. Success: `COMFY_CLOUD_API_KEY` and `COMFY_API_KEY` are placeholders, `/api/user` is 200 and `/api/queue` answers (substituted in `X-API-Key`)
3. Running a workflow: run Comfy's documented example (`POST /api/prompt`, `wss://cloud.comfy.org/ws?clientId=…&token=$COMFY_CLOUD_API_KEY`, fetching outputs from where `GET /api/view`'s 302 points) in python. To check:
   - the WebSocket's `?token=` is not substituted (the profile places the key in `X-API-Key`); whether the WebSocket works without it
   - Partner Nodes: whether `/api/prompt` with the placeholder in `extra_data.api_key_comfy_org` passes (body substitution is enabled for `/api/prompt` only; the other `/api` paths are endpoints that do not overlap it)
   - the output storage (the 302's target, unknown) shows up as a proposal; approve the reads and add the host name to this document and the profile's comment
   - image uploads (`POST /api/upload/image`, multipart) over 256 KiB pass (body substitution only on `/api/prompt`)

## (j) RunPod (iwato-runpod)

`providers-check.sh` has no RunPod case; check by hand.

1. Type **RunPod**, value: a RunPod API key. Install `runpodctl` with mise (`mise use -g github:runpod/runpodctl`) or the `runpod` Python SDK
2. `RUNPOD_API_KEY` is a placeholder, and listing the account's pods with `runpodctl` or the SDK (`runpod.get_pods()`) works (GraphQL queries and REST GETs)
3. Creating, starting or deleting a pod and serverless runs (`POST /v2/ID/run`) are proposed (they cost money). Approving them with the token attached allows them
4. To check: the destinations in the profile's comment (`api.runpod.io`, `rest.runpod.io`, `api.runpod.ai`, `hapi.runpod.net`); see denied requests in the policy tab

## (k) Grok Build with an xAI subscription (iwato-grok-subscription, experimental)

Grok Build with a personal xAI account (SuperGrok, X Premium, …). Iwato.exe logs in at `auth.x.ai` with the device code flow (RFC 8628: `POST /oauth2/device/code` → the user confirms the code on xAI's page and allows → poll `POST /oauth2/token`) and hands the refresh token to `iwato-netd`, which refreshes the access token at `https://auth.x.ai/oauth2/token`, and the sandbox only gets the `XAI_OAUTH_TOKEN` placeholder. Based on xai-org/grok-build's source (`config.rs`, `device_code.rs`, `oidc/protocol.rs`, `external_auth.rs` in `crates/codegen/xai-grok-login`, and the user guide's `02-authentication.md`); not checked against real xAI.

Note: the login uses Grok Build's own public client ID (`b1a00492-…`, no secret), grok's scopes and `referrer=grok-build`. It is not a client xAI issued to Iwato, so it stops working if xAI blocks or changes it.

### How grok gets the token

grok supports an external auth command, `GROK_AUTH_PROVIDER_COMMAND` (run with `sh -c`; it uses the JSON `{"access_token", "expires_in", "issuer"}` on stdout. With `issuer` `https://auth.x.ai` it treats it as an xAI session and sends `Authorization: Bearer` and `X-XAI-Token-Auth: xai-grok-cli` to `cli-chat-proxy.grok.com`; before expiry and after a 401 it reruns it with `GROK_AUTH_EXPIRED=1`). Iwato makes it a command that prints `XAI_OAUTH_TOKEN` (`grokAuthCommand`) and puts it into the terminal environment file `~/.config/iwato/env` (`term_env.go`):

- At every start Iwato writes this file as the sandbox user (only when the content differs; links are not followed). The content does not depend on attachment: a line that exports the command only when `XAI_OAUTH_TOKEN` is set and `GROK_AUTH_PROVIDER_COMMAND` is not yet. `termd` gives `XAI_OAUTH_TOKEN` to terminals opened while the provider is attached
- The standard image's `/etc/iwato/env.sh` reads the file from login shells (`/etc/profile.d/iwato-env.sh`) and interactive shells (`/etc/bash.bashrc`) (only the user's own regular file, not a link). No agent names are in it (the image is agent-neutral). The user's `~/.profile` and `~/.bashrc` run later, so a `GROK_AUTH_PROVIDER_COMMAND` set there wins
- So attaching or detaching takes effect in the first terminal after a restart (like other providers' **Restart pending**), and in terminals opened afterwards. The file is needed once; the only gap is the first start of a new home volume (the first shell may start before Iwato's first write; one more restart fixes it). **Recreate** keeps the home volume, so the file is already there
- With your own image, have shell startup read `~/.config/iwato/env`

Precedence (Auth Precedence in grok's guide, `flow.rs`): a model's `api_key` > the session (`~/.grok/auth.json`) > `XAI_API_KEY`. With the command set, it is the first means when there is no session, and refreshes go through it. A previous `grok login` record in `~/.grok/auth.json` is used until it expires (then the command's result replaces it), so `grok logout` first. The command's result is also written to `~/.grok/auth.json`, but it holds the placeholder. Until a restart after detaching, running shells keep the command (after the restart there is no `XAI_OAUTH_TOKEN`, so it is not set; the file's line stays), the command fails and grok falls back to a browser login (which cannot refresh).

### Open points on xAI's side

- Whether the device code login works from Iwato: grok also sends `x-grok-client-version` and `x-grok-client-surface`; Iwato does not. A refusal shows `device code request: HTTP …`
- Refresh: `iwato-netd` sends only `grant_type=refresh_token, client_id, refresh_token` (as grok does for personal accounts). For team or organization logins (`principal_type` Team / Organization in the access token) grok also sends `principal_type` and `principal_id`, so Iwato refuses those. If the first refresh fails, the UI shows "The first refresh failed"
- Token lifetimes and rotation: Iwato's log on connect (`xai oauth: NAME: token response fields ..., lifetimes ...`, `refreshed; access token lifetime ...`). Two **Refresh now** in a row succeed
- Whether grok works with a placeholder token (not a JWT): grok does not verify the token and only peeks at `principal_type` when it is a JWT. xAI sees the real token (in `/user` etc.) only after the proxy's substitution

### Steps

1. Start the new exe
2. Menu **Providers** → type **Grok Build** → **Connect to xAI**. A code and **Allow in xAI** appear. On a PC or a phone, log in on xAI's page, check the code matches and allow (within the time limit). Iwato shows "Connected as grok-subscription" and **Iwato refreshes it**, with the expiry and the next refresh
3. Press **Refresh now** twice in the list; both succeed
4. Attach it from the sandbox's ⋯ → **Providers** and **Restart now** (or choose it in the create form). Install grok with mise (`mise use -g grok`, the Agent CLIs preset)
5. In a terminal, `cat ~/.config/iwato/env` shows an `export GROK_AUTH_PROVIDER_COMMAND=…` line conditional on `XAI_OAUTH_TOKEN`, `echo "$GROK_AUTH_PROVIDER_COMMAND"` prints the command, and `sh -c "$GROK_AUTH_PROVIDER_COMMAND"` prints `{"access_token":"<placeholder>",…,"issuer":"https://auth.x.ai"}` (the placeholder is not a secret, but do not paste it into an agent's conversation)
6. `grok logout`, then `grok -p 'hello'`. A reply means grok sent the placeholder to `cli-chat-proxy.grok.com/v1` and `iwato-netd` substituted it. Interactive `grok` starts right away, without a login screen
7. The same grok keeps working for over an hour (the placeholder does not change on refresh)
8. Reconnect: logging in again with **Reconnect** makes sandboxes that have it **Restart pending** (the placeholder changes). Restart and repeat 5 and 6
9. After detaching and restarting, neither `XAI_OAUTH_TOKEN` nor `GROK_AUTH_PROVIDER_COMMAND` is set (the conditional line in `~/.config/iwato/env` stays)

On failure:

- Look at denied requests in the policy tab. Paths other than `/v1` on `cli-chat-proxy.grok.com`, and other hosts (trace uploads etc.), show up as proposals; decide whether they are needed.
- "The first refresh failed": note the state and failure code (`oauth_invalid_grant`: rotation or client_id; `oauth_invalid_request`: extra parameters needed)

## (l) Claude Code with a Claude account sign-in (iwato-claude-subscription, experimental)

Iwato.exe signs in with Claude Code's public OAuth client (authorization code with PKCE: a loopback redirect on the PC, or Claude's page showing a code to paste from a phone) and hands the refresh token to `iwato-netd`, which refreshes the access token; the sandbox gets the `CLAUDE_CODE_OAUTH_TOKEN` placeholder. The profile's comment gives the sources; it is not checked against real Anthropic. `TestClaudeFlow` covers the flow with a fake.

1. Menu **Providers** → type **Claude Code** → **Sign in to Claude** → **Sign in with Claude** (on a phone: **Sign in on a phone (paste a code)** and paste the code Claude's page shows)
2. Press **Refresh now** twice; both succeed. If the first refresh fails, the UI says so (`iwato-netd` sends a form body; Claude Code sends JSON)
3. Attach it and restart, then `sh providers-check.sh claude` as in (c)

## (m) Cloudflare (iwato-cloudflare)

`providers-check.sh` has no Cloudflare case; check by hand.

1. Type **Cloudflare**, value: a Cloudflare API token (not the global API key). Install wrangler with mise (`mise use -g npm:wrangler`) and set `CLOUDFLARE_ACCOUNT_ID` in the terminal
2. `CLOUDFLARE_API_TOKEN` is a placeholder, and `wrangler whoami` and `wrangler deployments list` work (GETs). `wrangler d1 info DB` checks GraphQL queries (POST `/client/v4/graphql`)
3. `wrangler deploy` is proposed (it needs writes, including the assets upload with its own JWT). Approving them with the token attached allows them
4. To check: cloudflared (`mise use -g cloudflared`) after `cloudflared tunnel login` (its token is in cert.pem, not the variable): `cloudflared tunnel list` passes and `cloudflared tunnel create` is proposed. See denied requests in the policy tab

## (n) Codex with a ChatGPT sign-in (iwato-codex-subscription, experimental)

Iwato.exe signs in at `auth.openai.com` with Codex's device code login (Codex's public client `app_EMoamEEZ73f0CkXaXp7hrann`; not RFC 8628: `POST /api/accounts/deviceauth/usercode`, the owner enters the code at `/codex/device`, `POST /api/accounts/deviceauth/token` answers an authorization code and its PKCE verifier, exchanged at `/oauth/token`) and hands the refresh token to `iwato-netd`. The provider has two credentials: `CODEX_CHATGPT_ACCESS_TOKEN` (refreshed) and `CODEX_CHATGPT_ACCOUNT_ID` (the id token's `chatgpt_account_id`, Codex's `chatgpt-account-id` header). The account id is also in the provider's config (`chatgpt_account_id`): Codex compares it with the workspaces chatgpt.com lists, so it cannot be a placeholder. Codex reads neither variable: the terminals' `~/.config/iwato/env` writes `~/.codex/auth.json` with the access token's placeholder and the account id from the config (only when absent or Iwato's, marked by the refresh token `iwato-gateway-refreshes`; not for a provider signed in before the config held the id, until a reconnect), and points Codex's own refresh at a closed local port (`CODEX_REFRESH_TOKEN_URL_OVERRIDE`).

### Open points on OpenAI's side

- The device code login must be turned on for the account (ChatGPT's settings, Security); otherwise the start fails with `oauth_codex_device_disabled`
- Refresh: Codex sends JSON; `iwato-netd` sends a form (`grant_type`, `client_id`, `refresh_token`). The token endpoint takes a form for the code exchange; the refresh is not verified. Refresh tokens are single use
- Placeholders in `~/.codex/auth.json` stay valid while the provider stays attached; a reconnect needs a restart and a new terminal

### Steps

1. Menu **Providers** → type **Codex** → **Sign in with ChatGPT**. Enter the code at OpenAI's page; Iwato shows "Connected as codex-subscription"
2. Press **Refresh now** twice; both succeed
3. Attach it and restart; install codex with mise (`mise use -g codex`, the Agent CLIs preset)
4. In a new terminal: `sh providers-check.sh codex` (both variables are placeholders, `auth.json` is Iwato's, `codex exec` replies; `selected workspace missing from routing discovery` means `auth.json` has no real account id)
5. Interactive `codex` starts without a login screen and answers; `/status` shows the ChatGPT account
6. `codex exec 'hello'` answers at once, without `Reconnecting... N/5` or `Falling back from WebSockets to HTTPS` (the Responses WebSocket passes, ADR 0042). The HTTP fallback on the same path passes too: `curl -sS -X POST -H "Authorization: Bearer $CODEX_CHATGPT_ACCESS_TOKEN" -H "chatgpt-account-id: $CODEX_CHATGPT_ACCOUNT_ID" -H 'Content-Type: application/json' -d '{}' https://chatgpt.com/backend-api/codex/responses` gets OpenAI's answer (a 400 for the empty request), not Iwato's 403
7. Denied requests (apps `/backend-api/ps/mcp`, plugins, telemetry on `ab.chatgpt.com`) show in the policy tab; decide whether they are needed

## (o) Backblaze B2 (iwato-backblaze)

`providers-check.sh` has no Backblaze case; check by hand, with an application key limited to one test bucket.

1. Type **Backblaze B2**, values: the key's keyID and applicationKey. Install the CLI with `uv tool install b2` (and rclone with `mise use -g rclone` to check it too)
2. The four variables are placeholders, and `b2 account get`, `b2 ls`, `b2 ls b2://BUCKET` and `b2 file download b2://BUCKET/NAME ./x` work: the sign-in at api.backblazeb2.com is Basic with both placeholders inside (`iwato-netd` decodes and rewrites it), the rest goes to apiNNN and fNNN with the returned token. `rclone ls :b2:BUCKET` and `rclone cat :b2:BUCKET/NAME` work the same way (rclone signs in with GET)
3. `b2 file upload BUCKET ./x NAME` is proposed: first `b2_get_upload_url` on apiNNN.backblazeb2.com (approve with the credential), then the upload to `pod-*.backblaze.com` (approve without it). `b2 rm` is proposed too
4. See denied requests in the policy tab.

## (p) fal (iwato-fal)

1. Type **fal**, value: a key from fal.ai/dashboard/keys (`ID:SECRET`)
2. `sh providers-check.sh fal`. Success: `FAL_KEY` is a placeholder and flux/dev's price comes back (`"prices"`): `Authorization: Key PLACEHOLDER` is substituted although the scheme is not Bearer (the profile places it as a header on `authorization`). A 401 `authorization_error` means no key arrived. (`/v1/account/billing` needs a key with `billing:usage:read`: an inference key gets 403)
3. A run (spends a little credit): `uv run --with fal-client python -c 'import fal_client; print(fal_client.subscribe("fal-ai/fast-sdxl", {"prompt": "a cat"}))'` goes through queue.fal.run (submit, status, result). Fetching the image it names on `v3.fal.media` is proposed: approve it without the credential
4. `fal_client.upload_file("x.png")` asks rest.fal.ai for a CDN token (allowed) and then posts to `v3.fal.media`, which is proposed: approve it without the credential. That first upload falls back to `rest.fal.ai/storage/upload/initiate?storage_type=gcs` (allowed) and a PUT to the signed URL it returns, sent with `Authorization: Key` (fal-client's default header): that proposal must not get the credential (the key would reach the storage host). Run the upload again: it goes to `v3.fal.media`
5. See denied requests in the policy tab.
6. Where data goes: a queued run with `?fal_webhook=URL` makes fal post the result to that URL, and any app on fal gets the inputs sent to it. The policy cannot narrow either (rules match paths, not queries; app ids are paths of every owner): the user docs say so, as for Modal
