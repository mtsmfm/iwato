# Coding agents in a sandbox

[日本語](ja/agents.md)

The standard image contains no agent CLI and no agent settings. Install each agent inside the sandbox with mise, as the sandbox user. Everything lands in the home, so it survives recreating the sandbox ([sandboxes](sandboxes.md#only-the-home-persists)).

## Network for installing

The presets Tool installs and Agent CLIs (both on by default in the create form) allow installing and updating the agents from the start ([presets](network-policy.md#presets)). You can also put them into a sandbox later from the policy tab.

The agents' API hosts (`api.anthropic.com`, `api.x.ai`, `chatgpt.com`, …) are not in the default presets: attach the agent's provider, or approve the agent's proposals ([providers](providers.md)). With the provider attached, `claude` works right after `mise use -g claude`. Anything else an agent needs, it proposes ([proposals](network-policy.md#how-rules-get-proposed)).

## Claude Code

```sh
mise use -g claude
```

It installs into `~/.local/share/mise/installs/claude/<version>`; Claude Code's own updates go into `~/.local/share/claude/versions/<version>`. For the API (`api.anthropic.com:443`), attach a provider of type "Claude Code" ([providers](providers.md)) or approve the proposal.

## Grok Build

```sh
mise use -g grok
```

It installs into `~/.local/share/mise/installs/grok/<version>`; grok's own updates go into `~/.grok/downloads`. Use the provider Grok Build (sign in with a personal xAI account such as SuperGrok). See [providers](providers.md#xai-subscription-for-grok-build).

## Codex

```sh
mise use -g codex
```

mise installs it from openai/codex's GitHub releases. codex only tells about new versions and does not update itself (update with `mise use -g codex@latest`). Use the provider Codex (a ChatGPT account). See [providers](providers.md#chatgpt-sign-in-for-codex).

## Antigravity CLI

```sh
mise use -g agy
```

mise installs it from google-antigravity/antigravity-cli's GitHub releases into `~/.local/share/mise/installs/agy/<version>`. Sign in with `agy` itself: Iwato offers no provider for it (see [providers](providers.md#antigravity-cli)). For its sign-in and API, put the preset Antigravity CLI in (off by default: the create form, or the policy tab's Presets); any program in the sandbox can then use that API. Update with `mise use -g agy@latest`: agy's own updater is not allowed, because it replaces the executable in place and OpenShell then keeps it off the network until the sandbox restarts.

## Other agents

Approve their proposals.

## The sandbox's instructions for agents (`/AGENTS.md`)

The standard image has `/AGENTS.md`, which explains the environment to agents: how a blocked connection looks and how to propose a rule, what persists, that credentials are placeholders, the package-manager defaults ([sandboxes](sandboxes.md#package-manager-defaults)), git over HTTPS, the desktop. Agents read it at the start of every session, so it is kept short: details (how to word a rule, providers, installing agent CLIs and browsers, the desktop, the GPU) are in `/etc/iwato/agents/`, one file per topic, which `/AGENTS.md` names with when to read it ([ADR 0035](../adr/0035-short-agents-md-with-topic-files.md)). No agent reads `/AGENTS.md` by itself, so on every start of a sandbox Iwato places, **only when absent**:

- Claude Code: `~/.claude/CLAUDE.md`, one line `@/AGENTS.md` that includes it
- Codex: `~/.codex/AGENTS.md`, a symbolic link to `/AGENTS.md`
- Antigravity CLI: `~/.gemini/AGENTS.md`, a symbolic link to `/AGENTS.md`

An existing file (whatever its content, even a broken symbolic link) is left alone. Iwato does nothing when the home is missing, not owned by the sandbox user or a symbolic link, when `~/.claude`, `~/.codex` or `~/.gemini` is a symbolic link or a file, or when the image has no `/AGENTS.md`. To opt out, create your own `~/.claude/CLAUDE.md`, `~/.codex/AGENTS.md` or `~/.gemini/AGENTS.md` (an empty one is enough; the home persists). To keep the instructions in your own file, add the line `@/AGENTS.md`. For other agents, point their global instructions file at `/AGENTS.md`.

## Topics

`/AGENTS.md` also asks agents to name the task they work on, in a few words, with the command `iwato-topic "Speed up search"`. The sidebar shows it as the terminal's name until the agent quits or names another task. Whether an agent does it, and how well it words it, is up to the agent; without a topic the terminal shows its title.

- Claude Code asks for permission the first time it runs the command. To allow it beforehand, add `"Bash(iwato-topic:*)"` to `permissions.allow` in `~/.claude/settings.json`
- A sandbox needs an image that has the command: recreate an older one
- It does not work inside tmux
