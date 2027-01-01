# Settings and reset

[日本語](ja/settings.md)

Open **Settings** from the sidebar. They have:

- **Devices and log**, at the top: **Sign in on another device** (a one-time link and QR code, see [getting started](getting-started.md)) and **Show the log**. Each closes the settings
- **Iwato updates**: this build and, when there is one, the new build (published exes only: edge follows the edge pre-release, a release the latest release). On edge, **Try a pull request build** lists the open pull requests' builds to install one, and **Back to edge** returns. See [updating](getting-started.md#updating-iwato)
- **言語 / Language**: automatic (the browser's language: Japanese, otherwise English), 日本語 or English. Remembered per browser. Some messages are still Japanese only
- **Resources**: show or hide the sandboxes' CPU, memory, GPU and home size on the cards and the sidebar (amber from 80 %, red from 95 %). See [sandboxes](sandboxes.md#resources)
- **Agents' logos**: the marks of the agents in the list of terminals. **Fetch the logos** takes each agent's icon from its official site (claude.ai, chatgpt.com, antigravity.google, grok.com), keeps it on this PC and shows it instead; **Back to the marks** removes them. The logos are their owners' trademarks, and Iwato does not distribute them
- **Start with Windows** (Windows only): starts Iwato when you sign in to Windows, without opening the page (it goes to the notification area; a taken port is waited for). The tray menu has the same switch. It is the current user's Run entry, listed in Task Manager's Startup apps, where turning it off shows here as off
- **Time zone**: the sandboxes' time zone (`TZ`): this PC's (the default), UTC or a zone from the list. Terminals opened after a change use it
- **Startup checks**: WSLc or the Docker engine, its settings and the configuration, each OK, a warning or a problem, with how to fix it. Check again runs them again
- **Standard image**: where it comes from and when it was created and pulled; with a development build, **Update the standard image**. See [sandboxes](sandboxes.md#where-the-image-comes-from)
- **Where to rent workers**: the API keys of RunPod, Vast.ai and Modal, which only Iwato uses. For Modal paste the command with the token that its page shows, or `ID:SECRET`. See [sandboxes](sandboxes.md#workers-renting-bigger-machines)
- **Port publishing**: this PC only, Tailscale or off, with the Tailscale secret, the owner logins and nodes. See [publishing](publishing.md)
- **Signed-in devices**: each browser signed in to Iwato, with when it signed in and was last used. Sign out signs this browser out; Revoke signs another one out and closes its terminals; Sign out everywhere else does that for every other one. A sign-in otherwise ends after some days without use (7 by default) or some days after it began however much it is used (30 by default); both numbers are set here, and a change applies to the sign-ins there are too (`-session-hours` fixes a lifetime in hours instead)
- **Delete everything**, at the bottom (below)

## The config folder and `iwato.json`

Iwato keeps everything of its own in the folder of `iwato.json`: `%LOCALAPPDATA%\iwato` on Windows, `~/.config/iwato` on macOS and Linux (`$XDG_CONFIG_HOME/iwato` when set), a folder you start it in that already has `iwato.json`, or the folder of `-config` ([ADR 0027](../adr/0027-config-folder-in-the-users-config-dir.md)). The Startup checks show the path:

| File | What |
|---|---|
| `iwato.json` | the configuration and the sandboxes' settings |
| `iwato.log`, `iwato.log.1` | the log |
| `image-build.log` | image pulls and builds |
| `agent-logos.json` | the agents' logos, when you fetched them |
| `presets/*.yaml` | your presets ([network policy](network-policy.md#your-own-presets)) |
| `profiles/*.yaml` | your provider profiles ([providers](providers.md#custom-providers)) |
| `ingress-secret.bin`, `ingress/` | the Tailscale secret (encrypted with DPAPI on Windows or a Keychain key on macOS; a 0600 file on Linux) and node states |
| `native/` | the providers' values and the key of `iwato-netd`'s volume (kept like the Tailscale secret) |
| certificates, sessions, Web Push keys, app passwords | secrets Iwato made |

Iwato writes `iwato.json` itself; most of it is set from the page. Settings that have no screen yet:

- `"termTrace": true`: record terminal output ([terminals](terminals.md#terminal-recordings))
- `"wslc"`: the full path of `wslc.exe` when it is not on `PATH`
- `"docker"` (macOS, Linux): the `docker` CLI's path ([macOS and Linux](getting-started.md#differences-from-windows))
- per-port publishing settings ([publishing](publishing.md#per-port-settings))

Stop Iwato before editing `iwato.json` by hand.

## Delete everything

Delete everything at the bottom of the settings deletes everything Iwato made and returns to the state of a first run. Type `reset` to confirm.

Deleted:

- all sandboxes and their volumes (also volumes left from deleted sandboxes)
- the policies, the providers with their credentials, and `iwato-netd` with its container and volumes
- Iwato's images (the standard image, only those Iwato prepared)
- the secrets in the config folder: the Tailscale secret and nodes (logged out first), the Web Push keys and subscriptions, every device's sign-in, the files' app passwords and secret URLs; on macOS also the Keychain key that encrypts these secrets
- sign-ins to providers in progress (MCP servers, Claude, xAI): canceled first

Kept: `iwato.exe`, the logs, the WSLc session (its VHDX) itself, other images you gave sandboxes. Your own presets and provider profiles (`presets/`, `profiles/`) and the settings in `iwato.json` (publishing and so on) are also kept by default; a checkbox in the dialog deletes them too.

The VHDX is the virtual disk WSLc keeps the sandboxes in. It may not shrink after the reset, so data from the deleted volumes kept in it (the providers' tokens, and homes made by earlier versions; newer homes are VHDX files of their own, deleted with them) may still be recoverable from it. To be sure, remove the WSLc session (or compact its VHDX) after the reset.

When it ends, every device is signed out. Sign in again with **Open Iwato** in the tray menu (Windows) or the new sign-in URL the console prints; Iwato prepares the images again, which takes a few minutes. It cannot run while the images are being prepared.
