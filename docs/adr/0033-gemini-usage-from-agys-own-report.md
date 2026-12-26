# 0033. Read Gemini's usage from agy's own report

- Status: Proposed; its "Claude's and Codex's usage stay on `curl`" superseded by [0050](0050-usage-from-each-cli.md)
- Date: 2026-12-02

## Context

- Iwato stopped reading Antigravity's (Gemini's) usage, and removed its sign-in, after reports (Nov 2026) that Google suspends Antigravity access used through third-party software: the reader queried Cloud Code's `v1internal` API under the Antigravity app's User-Agent
- Google's side said (Dec 2026, <https://x.com/rodydavis/status/2127795079528214756>) that running `agy -p /usage` is fine. With `--output-format json` it prints the quota groups (`command.data.groups[].buckets[]`: window, remaining fraction, reset)
- Without Iwato's sign-in there is no provider: agy keeps its own token in the sandbox it was signed in in, so [ADR 0026](0026-subscription-usage-read-in-a-sandbox.md)'s "a sandbox the provider is attached to" cannot pick one
- CodexBar runs the same report in the background and met two traps: agy's auto-updater ran on every probe (gigabytes of downloads), and a failed silent sign-in opened a browser tab every refresh
- Claude's and Codex's usage stay on ADR 0026's `curl`: their CLIs' `/usage` prints text only, Claude's without the 5-hour window, and Claude's needs the CLI in the sandbox and leaves a session per run

## Decision

- Gemini's usage is `agy -p /usage --output-format json`, run with one exec in a running sandbox where agy is installed (found with `mise which` or on `PATH`). It stays in the sandbox last read while that runs and has agy, even when the report fails there: another sandbox's agy may be signed in to another account. Otherwise the running sandboxes are tried until one answers, within one limit
- It runs from a temporary folder, with `AGY_CLI_DISABLE_AUTO_UPDATE=true` and `open`, `xdg-open` and `BROWSER` replaced by a program that fails, under a 100-second limit; same schedule as the others
- The Gemini group gives the 5-hour and weekly windows; another group (Claude and GPT models) is a row of its own once used (`5h-model`, `7d-model`)
- Gemini is shown once a sandbox has agy; afterwards, as for the others, a missing sandbox leaves the last reading, said to be older

## Consequences

- Iwato calls no Google API itself and holds no Google token; agy does what it does when the owner types the command
- Each reading starts agy (its language server) in the sandbox, every 5 minutes while a page is open
- A sign-in that needs the owner shows as "could not read" until they run `agy` in a terminal
- Which account is read depends on the sandbox: with agy signed in to different accounts in several sandboxes, the reading (and its history) changes account when the sandbox last read stops or loses agy
