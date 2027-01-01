# TODO

Open work. Decisions live in `docs/adr/`; this file lists only the work. Remove items when done.

## Native sandboxes (ADR 0052)

- A sandbox's first start saves its attached providers and then its first policy. When that fails in between and a provider is attached before the next start, the sandbox has only that provider's rules (`Native.make`). Save both at once
- Not supported, as no provider of Iwato's uses them: credentials in the URL path (`auth_style: path`), inside WebSocket messages, and `credential_signing` (SigV4)
- Limit: a program that speaks plain HTTP to an endpoint bound to a provider has its credential sent unencrypted, except to port 443
- Limit: the blocked traffic listed in the policy tab is forgotten when `iwato-netd` restarts
- Limit: when `iwato-netd` restarts while Iwato is closed, the sandboxes have no network until Iwato runs again
- [ ] Verify on real hardware (Windows): the takeover from OpenShell, a GPU, the agents with real providers (substitution, refresh while Iwato is closed), Firefox and Chromium with the sandbox's CA
- [ ] Chromium without `--no-zygote`: `iwato-init` does not refuse `capset`, which OpenShell did. Once checked, drop the flag from the image's `install.md` and the user docs

## Network modes (ADR 0054)

- [ ] Verify on real hardware: a new sandbox reads a site without a rule, a `POST` is refused and shown, an existing sandbox stays strict after the update
- Limit: a program that takes the sandbox's certificate but speaks something other than HTTP inside TLS on 443 fails without showing in the blocked traffic
- Limit: **Allow** on a host with both refused requests and a connection that could not be inspected makes an inspected rule, which does not help the latter: add a rule that lets everything through by hand
- Limit: a mode changed while a new sandbox starts for the first time (its image is being pulled) may not apply. The Policy tab then shows the mode it has
- Limit: a proposal for one write, once approved, ends the free reading of its host. Only `network.md` tells agents to include the reads

## Workers (ADR 0053)

- [ ] Try at RunPod: the deletion when the lease ends, and the community cloud with ADR 0059. The rest was tried on 2027-01-01 (CPU and GPU), at Vast.ai on 2026-12-30
- [ ] The images in `internal/app/worker_images.go` are pinned by hand: renew them now and then
- [ ] The owner's own images; the public downloads level; the owner's Linux machines and VMs
- Without a chosen offer the cheapest is taken whatever its processor: CPU-only work often lands on an old Xeon
- [ ] Modal (ADR 0061): its prices and GPUs in `internal/rent/modal.go` are typed in from its page, as no API tells them: compare them now and then
- Limit: what Modal bills for more than 1 TiB out a month ($0.04 a GiB) is not counted, nor is what building an image costs there
- [ ] `checkClosed` (a GPU worker at Modal) tries IPv4 and name lookups only. Modal's containers had no IPv6 address on 2027-01-02
- Limit: Modal tells no country, so a request that names countries gets none of its machines
- Limit: RunPod may offer a GPU older than Turing, which the `pytorch` image cannot use; at Vast.ai they are left out
- Limit: a machine that has its address only after Iwato was closed waits for Iwato to be opened, at most 20 minutes
- Limit: a request being handled while Iwato restarts may rent twice; the second machine shows in the sandbox's Resources
- Limit: an extension can go past the time a Vast.ai host offers its machine, which then ends early
- Limit: without `traffic_gb` the budget does not count Vast.ai's traffic; only hosts that ask at most $0.005 are taken then
- Limit: what was carried in the last 2 seconds is not counted when `iwato-netd` crashes
- Limit: a machine whose answer was lost and that ended before Iwato listed it costs nothing in the book
- Limit: a worker whose own program is killed (out of memory) does not delete itself at Vast.ai; Iwato returns it when it runs
- Limit: a flood of a machine's public port from many addresses can still keep the owner out; the work there is then lost when the lease ends, and a machine that was never reached is returned after 30 minutes, which are paid for
- Limit: RunPod does not tell a host's kernel; on one before Linux 6.7 the worker ends itself, and the next rental may get the same host
- Limit: a listener that a provider adds to the container's loopback after the worker started is not noticed. Docker's name server moves to another port when the engine restarts under running containers (`live-restore`): a program could then send data out in DNS queries
- Limit: one SSH connection to a worker sends at most 2 MiB per round trip (`x/crypto/ssh`'s window), some 11 MB/s at 180 ms; several at once each have a TCP connection
- Limit: dozens of uploads to a worker over a line of some 50 KB/s can hold up a lease's renewal for its minute; the connections it was for are cut
- Limit: SSH connections whose line went away without a word count toward a worker's 64 for up to 3 minutes
- Limit: at RunPod a country is asked for as preferred data centers; whether a pod is ever put elsewhere is not tried. Its community machines tell no country
- Limit: a worker is measured once, with one upload of 3 seconds; what others do on its line changes
- [ ] `List` takes any published TCP port for the worker's, and `sshd` in termd counts `env` requests after keeping them
- [ ] The owner limits a sandbox to some tiers (ADR 0057) or countries
- An idle worker runs to the end of its rental: ADR 0053's return of idle ones is not there
- Limit: a machine Vast.ai calls offline is kept, and paid for, until its rental ends or it is returned
- Limit: a sandbox made from an image of your own needs `/etc/iwato/ssh-workers.conf` in its ssh configuration, which images based on the standard one have
- Limit: until `iwato-init` arrives, a Vast.ai machine deletes itself only when its image could install `curl`; Iwato returns it when it runs again

## Subscription usage (ADR 0050)

- [ ] The Antigravity CLI's sign-in provider was removed since Google was reported (Nov 2026) to suspend Antigravity access used through third-party software (in git history: `antigravity.go`, `iwato-antigravity-subscription`, PR #150; ADR 0030's client secret support stays in `code_flow.go`/`oauth_grant.go`). Bring it back only if Google allows Iwato's sign-in and the refresh

## macOS (ADR 0002)

- [ ] Release asset and a Homebrew tap (unsigned; `docs/user/getting-started.md` explains removing the quarantine attribute)
- [ ] Try it on a real Mac with Colima, Docker Desktop and OrbStack: the Keychain prompt-free, sandboxes, terminals, files, ingress
- [ ] Consider stopping the engine's VM (or telling the owner) when all sandboxes are stopped; the startup checks show the VM's CPUs and memory
- [ ] Podman as another engine

## Windows resources (ADR 0002)

- [ ] Verify on real hardware: whether the WSLc session's VHDX shrinks after deleting images and volumes and pruning; whether memory returns to Windows when all sandboxes are stopped
- [ ] If the VHDX does not shrink, consider documenting how to shrink it (WSLc session settings, or Optimize-VHD etc.)
- [ ] Verify on real hardware (ADR 0037): a new home's VHDX size right after creation and after an hour (ext4's background inode-table init); the image's home is copied in and owned by the sandbox user; the volumes screen lists it; the session's start time with many homes
- [ ] Verify on real hardware: on WSLc, a sandbox that fills its memory limit has its largest program ended while the other sandboxes keep running, and the engine's execs (terminals, files, changing the limits) work with the container's cgroup divided
- [ ] The memory limit's slider (and its default of three quarters of the VM) shows only once a running sandbox's resources were read: read the VM's memory another way (`iwato-netd`'s `/proc/meminfo`) if creating the first sandbox without a limit matters

## Publishing (ADR 0003)

- [ ] Check `*.localhost` on Windows hardware: Firefox, Edge, `curl.exe` and PowerShell's name resolution (`docs/dev/ingress.md`)
- [ ] In auto mode a plain-HTTP connection silent for DetectWait (300 ms) is relayed as TCP (`detect`): a browser's preconnected socket then holds a Backend place, and HTTP sent on it later skips the proxy's Host/Origin/cookie rewriting

## Presets

- [ ] Import user presets from a URL
- [ ] Still unverified against real traffic: pip/uv, `gem install`, `uv python install` through `releases.astral.sh` (where it redirects). yarn's `registry.yarnpkg.com` is in no preset
- [ ] Taking a preset out of a sandbox created before an update keeps each rule the update changed (`presetRemoval` reports it as kept). The Playwright rules changed the shared `preset_storage_googleapis_com`, so this hits packages, tools and agents alike
- [ ] A preset with the shared `preset_storage_googleapis_com` (packages, tools, agents; Antigravity CLI through tools) cannot be added to a sandbox that lacks that rule but has another rule with the same storage.googleapis.com:443 endpoint (no path, as an approved host-wide proposal has): it would be folded there, so Iwato refuses with `preset_would_fold` until that rule is taken out. Tools got it with Playwright's bucket

## Providers

- [ ] Claude Code sign-in (`iwato-claude-subscription`): on real hardware, check that Anthropic takes the sign-in without `org:create_api_key` and the refresh (a form body; Claude Code sends JSON), and the access token's lifetime; review the type against Anthropic's legal and compliance page on subscription OAuth tokens

## MCP servers by URL (ADR 0036)

- [ ] Try on real hardware: Atlassian, a server with public clients (Linear) and one with confidential clients (Hugging Face): consent, refresh, rotation, the read tools allowed and a write denied (`docs/dev/providers.md` (d))
- [ ] Atlassian: whether its tools carry `readOnlyHint`. If none do, every Jira and Confluence tool has to be allowed in the provider's dialog
- [ ] Atlassian's default scopes are all it lists (42): a shorter default set for servers that list many
- [ ] Two flows for the same new server at once (a second started while the first exchanges its code) take the same name; the second's failed create deletes the first's record and profile
- [ ] Listing the tools shares the sign-in's 2 minutes: a server slow enough to use them up loses the grant (start over)
- [ ] A reconnect that fails after its profile was made keeps the new profile and record: if the server changed its token endpoint or client type meanwhile, the old grant no longer refreshes (reconnect again)
- [ ] The tool lists of attached sandboxes follow a reconnect only after a detach and attach
- [ ] Two providers of the same server cannot be attached to one sandbox (one endpoint is bound to one provider)

## Images (ADR 0004)

- [ ] Verify the arm64 image (for macOS)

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

## On hold

- [ ] Fix zoxide changing `$?` in the prompt
