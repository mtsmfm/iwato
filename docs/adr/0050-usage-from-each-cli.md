# 0050. Read every subscription's usage from its own CLI

- Status: Proposed
- Date: 2026-12-26

## Context

- Gemini's usage is agy's own report ([ADR 0033](0033-gemini-usage-from-agys-own-report.md)); Claude's and Codex's were a `curl` to undocumented endpoints with the provider's placeholder ([ADR 0026](0026-subscription-usage-read-in-a-sandbox.md)): requests that pose as the CLI, and two ways to pick a sandbox and to fail
- ADR 0033 kept `curl` because the CLIs' `/usage` prints text only. Both CLIs also answer structured requests: Claude Code `get_usage` over `--input-format stream-json` (the Agent SDK's, marked experimental; 5-hour, weekly and per-model windows; `--no-session-persistence` leaves no session), Codex `account/rateLimits/read` in `codex app-server`

## Decision

- Claude's and Codex's usage are those requests, run as Gemini's: one exec in the sandbox last read while it runs and has the CLI signed in, else the running sandboxes until one answers; same schedule. No provider is needed
- A CLI that is not signed in to a subscription counts as missing: the next sandbox is tried. When none answers, the last reading stays only while its sandbox is stopped
- The script reads the terminals' environment file (Claude's scopes, Codex's sign-in) and runs from a temporary folder; Claude Code runs in safe mode (no hooks, plugins or MCP servers) without its auto-update
- No fallback to `curl`

## Consequences

- Iwato calls no usage endpoint and names no token in its scripts; what goes out is what the CLI sends
- Also shows usage for a CLI signed in by itself, without Iwato's provider
- A provider without its CLI in a running sandbox is no longer read, and an old CLI without the request shows as "could not read" until it is updated
- `get_usage` may change or be renamed in any Claude Code release; Iwato then has to follow
- As for Gemini, sandboxes signed in to different accounts change the account read when the last one stops
