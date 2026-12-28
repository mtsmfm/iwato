# TODO

Open work. Decisions live in `docs/adr/`; this file lists only the work. Remove items when done.

## Subscription usage (ADR 0050)

- [ ] The Antigravity CLI's sign-in provider was removed since Google was reported (Nov 2026) to suspend Antigravity access used through third-party software (in git history: `antigravity.go`, `iwato-antigravity-subscription`, PR #150; ADR 0030's client secret support stays in `code_flow.go`/`oauth_grant.go`). Bring it back only if Google allows Iwato's sign-in and the gateway's refresh

## macOS (ADR 0002)

- [ ] Release asset and a Homebrew tap (unsigned; `docs/user/getting-started.md` explains removing the quarantine attribute)
- [ ] Try it on a real Mac with Colima, Docker Desktop (host networking on) and OrbStack: the gateway's port reaching the Mac, `/var/run/docker.sock` in each VM, the Keychain prompt-free, sandboxes, terminals, files, ingress
- [ ] Consider stopping the engine's VM (or telling the owner) when all sandboxes are stopped; the startup checks show the VM's CPUs and memory
- [ ] Podman (upstream's `openshell-driver-podman`) as another engine

## Windows resources (ADR 0002)

- [ ] Verify on real hardware: whether the WSLc session's VHDX shrinks after deleting images and volumes and pruning; whether memory returns to Windows when all sandboxes are stopped
- [ ] If the VHDX does not shrink, consider documenting how to shrink it (WSLc session settings, or Optimize-VHD etc.)
- [ ] Verify on real hardware (ADR 0037): a new home's VHDX size right after creation and after an hour (ext4's background inode-table init); the image's home is copied in and owned by the sandbox user; the volumes screen lists it; the session's start time with many homes
- [ ] Verify on real hardware: a sandbox with a memory limit (`--memory`) that fills it has its largest program ended while the other sandboxes keep running, and whether WSLc gives it swap besides, as Docker does (as much again)
- [ ] The memory limit's slider (and its default of three quarters of the VM) shows only once a running sandbox's resources were read: read the VM's memory another way (the gateway container's `/proc/meminfo`) if creating the first sandbox without a limit matters

## Image convention (ADR 0005)

- [ ] Verify on real hardware: an existing sandbox (old image) keeps starting and attaching after the update, then recreate it; `wslc image inspect` shows the `iwato.entrypoint` label (Config.Labels) so new sandboxes run the daemon

## Publishing (ADR 0003)

- [ ] Check `*.localhost` on Windows hardware: Firefox, Edge, `curl.exe` and PowerShell's name resolution (`docs/dev/ingress.md`)
- [ ] In auto mode a plain-HTTP connection silent for DetectWait (300 ms) is relayed as TCP (`detect`): a browser's preconnected socket then holds a Backend place, and HTTP sent on it later skips the proxy's Host/Origin/cookie rewriting

## Presets

- [ ] Import user presets from a URL
- [ ] Still unverified against real traffic: pip/uv, `gem install`, `uv python install` through `releases.astral.sh` (where it redirects). yarn's `registry.yarnpkg.com` is in no preset
- [ ] Taking a preset out of a sandbox created before an update keeps each rule the update changed (`presetRemoval` reports it as kept). The Playwright rules changed the shared `preset_storage_googleapis_com`, so this hits packages, tools and agents alike
- [ ] A preset with the shared `preset_storage_googleapis_com` (packages, tools, agents; Antigravity CLI through tools) cannot be added to a sandbox that lacks that rule but has another rule with the same storage.googleapis.com:443 endpoint (no path, as an approved host-wide proposal has): OpenShell would fold it there, so Iwato refuses with `preset_would_fold` until that rule is taken out. Tools got it with Playwright's bucket

## Providers

- [ ] Codex's Responses WebSocket relies on the patched supervisor's routing by method (ADR 0042). Drop that part of `openshell.patch` once upstream ships it (ai-openshell/openshell#6787).
- [ ] Claude Code sign-in (`iwato-claude-subscription`): on real hardware, check that Anthropic takes the sign-in without `org:create_api_key` and the gateway's refresh (a form body; Claude Code sends JSON), and the access token's lifetime; review the type against Anthropic's legal and compliance page on subscription OAuth tokens

## MCP servers by URL (ADR 0036)

- [ ] Try on real hardware: Atlassian, a server with public clients (Linear) and one with confidential clients (Hugging Face): consent, refresh, rotation, the read tools allowed and a write denied (`docs/dev/providers.md` (d))
- [ ] Atlassian: whether its tools carry `readOnlyHint`. If none do, every Jira and Confluence tool has to be allowed in the provider's dialog
- [ ] Atlassian's default scopes are all it lists (42): a shorter default set for servers that list many
- [ ] Two flows for the same new server at once (a second started while the first exchanges its code) take the same name; the second's failed create deletes the first's record and profile
- [ ] Listing the tools shares the sign-in's 2 minutes: a server slow enough to use them up loses the grant (start over)
- [ ] A reconnect that fails after its profile was made keeps the new profile and record: if the server changed its token endpoint or client type meanwhile, the old grant no longer refreshes (reconnect again)
- [ ] The tool lists of attached sandboxes follow a reconnect only after a detach and attach
- [ ] Two providers of the same server cannot be attached to one sandbox (OpenShell refuses one endpoint bound to two providers)
- [ ] MCP proposals for an MCP server's host are refused when submitted (ADR 0039: one MCP contract per host and port, none in `policy.local`'s proposals; REST ones pass, ADR 0045). Follow OpenShell PR #4736 (keeps `mcp.versions`, refuses `allow_all_known_mcp_methods`): once it is in, write the provider's rule without `allow_all_known_mcp_methods` (the core methods listed), so that a proposal with the same versions matches
- [ ] The rule `provider_NAME_blocked` (ADR 0045) works around OpenShell comparing inspection contracts per host and port, not per path. Report it upstream, and drop the rule once fixed

## Images (ADR 0004)

- [ ] Verify the arm64 image (for macOS)
- [ ] OpenShell's seccomp denies `capset`, so Chromium 160 starts only with `--no-zygote` (141 starts without it). The browser checks call `chromium.launch()` without it and break once `~/.cache/iwato-browser`'s Playwright is updated. Upstream: allow a `capset` that raises nothing

## Windows app (ADR 0025) and phone access (ADR 0023)

- [ ] Verify on real hardware: the tray (click, menu, message boxes, no console windows for `wslc`), starting with Windows (Task Manager's Startup apps and its switch), the page's tailnet node (a phone signing in, terminals over it), the reconnect after `wsl --shutdown`, a stopped sandbox's node going offline and coming back without `-1`

## Notifications (ADR 0040, 0041, 0043)

- [ ] Verify on real hardware: `GetLastInputInfo` from the tray app (typing on the PC keeps the phone quiet; a phone rings again once the PC is left 5 minutes; a locked PC)
- [ ] Limit: at the PC, a push to this PC's subscription that fails (404/410 after its browser data was cleared, or another error) is not sent to the other devices instead
- [ ] Limit: a browser on this PC with notifications on at both `127.0.0.1` and the tailnet address shows each push twice
- [ ] A subscription the push service refuses with 403 is kept and fails at every push. A 403 can also mean a wrong clock, which would remove every subscription: decide from the reasons the log shows

- [ ] Limit: a terminal's mark goes after a reattach when its program's last OSC 7501 report fell out of the daemon's 1 MiB replay (over 1 MiB of output since, with no new report), though the agent still sits at done or blocked
- [ ] Limit: a one-shot agent run (`claude -p`) that ends while a page is in use leaves no mark (it quits within a poll) and is not pushed, as with the screen's judgement before

## Distribution

- [ ] Distribute the Windows exe unsigned through winget and/or scoop (no code-signing certificate)

## OpenShell

- [ ] The gateway image runs v0.1.12's Docker driver under the v0.1.14 gateway: releases since v0.1.13 publish no drivers (moved to ai-openshell/desktop, no release yet; #6042, #6705). Take desktop's driver (or its gateway image, ai-openshell/packages#29) once published
- [ ] Bump `github.com/ai-openshell/sdk-go` from v0.1.13 to v0.1.14 once published (`v0.1.14`'s `sandbox.proto` only added the experimental `child_sandboxes_enabled`, so `v0.1.13` stays wire-compatible meanwhile)
- [ ] Since v0.1.12 an L7 log line names only the policy that decided the request (`[policy:- engine:l7]` for a request no rule allows, and for an audited one); `parseLogged` takes the rule of the last allowed CONNECT to the host and port. A denial on the plain-HTTP forward proxy has no CONNECT before it, so it shows on no rule; with two rules on one host and port and their connections overlapping, a request can show on the other rule. The CONNECT names the first rule by name, so with rules for different paths of a host (an MCP server's and a REST one beside it, ADR 0045) a denial outside that rule's paths shows nowhere; and `endpointFor` does not match `/mcp` with `/mcp/**`, so a denied tool shows nowhere either
- [ ] Since v0.1.11 OpenShell keeps a connection open across a policy reload only when the whole matched endpoint (its L7 rules included), its middleware and the credentials it used are unchanged (#5361). Iwato's patch, dropped in v0.1.12, kept it open whenever the connection-level admission was: approving a path on an inspected endpoint now closes that endpoint's open connections. Bring a readmission back only if this cuts streams in practice

## Native runtime (ADR 0052)

- Not supported, as no provider of Iwato's uses them: credentials in the URL path (`auth_style: path`), inside WebSocket messages, and `credential_signing` (SigV4)
- Limit: a program that speaks plain HTTP to an endpoint bound to a provider has its credential sent unencrypted, except to port 443
- [ ] Keep the key of `iwato-netd`'s files with `internal/protect` and unlock each netd that starts; when it is refused, start over with an empty volume; with the cutover
- [ ] Show the parts of a sandbox's policy the native runtime drops (`policy.Dropped`), so that the owner can allow them again; with the cutover
- [ ] While an old `iwato-netd` finishes its connections, send it each new state too, and remove it when it refuses one: its connections must not outlive the policy; with the cutover
- [ ] Rules for some programs only allow nothing: `iwato-netd` does not know a connection's program. Show them with the dropped parts
- [ ] Carry `iwato-init` in the exes (as `internal/termbin` does `iwato-entrypoint`) for `internal/runtimeinstall`; with the cutover
- [ ] Firefox and Chromium keep CAs of their own (NSS): add the sandbox's; with the cutover

## On hold

- [ ] Fix zoxide changing `$?` in the prompt
