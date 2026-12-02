# 0034. Agents that report their own state are judged by it

- Status: Accepted
- Date: 2026-12-02

## Context

ADR 0017 and 0018 judge a terminal done from its screen. Agents pause in ways a screen cannot tell from an end: Claude Code ends its turn while background subagents or commands still run, a permission prompt or a question takes the working line away, and the line's wording changes between versions. The owner gets "stopped" pushes while the agent still works, and a block that waits for them reads the same as an end.

Agents now report their state in the terminal stream: the Program Status Protocol, OSC 7501 (`state=idle|working|blocked|done|error`, `kind=permission|question|auth` for a block, a base64 `msg`, child records by `id` for subagents). Claude Code (since 2.1.295) sends it only after the terminal answers its `OSC 7501 ; ?` before the DA1 that follows; Codex sends it unasked; Grok, pi and Kimi do too. Orca reads it and announces nothing from idle timers; Omarchy tried alerts from tmux activity and silence and removed them as noisy.

Not chosen: the agents' hooks (ADR 0017's reasons stand: per tool, per sandbox), and reading Claude Code's title glyphs (it drops them once the probe is answered, and they change between versions).

## Decision

This amends ADR 0017 and 0018 for terminals whose program reports its state; for the others they stand.

- Iwato's emulator answers the probe and keeps the records (64 at most). The state is blocked when the program or a subagent is blocked, working while any record works, else the program's own. A `clear` of the root (Claude Code sends it at exit) or a reset (RIS) drops them all, and the terminal is judged from its screen again
- A change to done (or idle after working), blocked (with what it waits for: an approval, an answer, a sign-in) or error is pushed once it held 3 seconds, as are later blocks: some agents report done between steps and work on
- While it works or is blocked, and for 10 seconds after it reported done, idle or error, its screen and its bells (BEL, OSC 9/777/99) push nothing; after that they are judged as before, from a fresh start, since the agent may have quit without a `clear`
- The page's stopped marks follow it: set on done, blocked and error, gone on working

## Consequences

- Waiting for background work, thinking without output and long tool runs are no longer pushed as done; an approval or a question is pushed as such, with the agent's own line
- An agent killed while it works, without a `clear`, leaves that state: its terminal pushes nothing until it is reset or ends
- A reattach answers probes in the replayed output again, as it already does DA1 and the other queries
