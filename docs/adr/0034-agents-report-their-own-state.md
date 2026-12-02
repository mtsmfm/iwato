# 0034. Agents that report their own state are judged by it

- Status: Accepted
- Date: 2026-12-02

## Context

ADR 0017 and 0018 judge a terminal done from its screen. Agents pause in ways a screen cannot tell from an end: Claude Code ends its turn while background subagents or commands still run, a permission prompt or a question takes the working line away, and the line's wording changes between versions. The owner gets "stopped" pushes while the agent still works, and a block that waits for them reads the same as an end.

Agents report their state in the terminal stream: the Program Status Protocol, OSC 7501 (`state=idle|working|blocked|done|error`, `kind=permission|question|auth` for a block, a base64 `msg`, child records by `id` for subagents). Claude Code (since 2.1.295) sends it only after the terminal answers its `OSC 7501 ; ?` before the DA1 that follows; Codex sends it unasked; Grok, pi and Kimi do too. Orca reads it and announces nothing from idle timers; Omarchy tried alerts from tmux activity and silence and removed them as noisy.

Not chosen: the agents' hooks (ADR 0017's reasons stand: per tool, per sandbox), and reading Claude Code's title glyphs (it drops them once the probe is answered, and they change between versions).

## Decision

This amends ADR 0017 and 0018 for terminals whose program reports its state; for the others they stand.

- Iwato's emulator answers the probe and keeps what the program reports of itself. Child records (subagents) are not kept: the program's own state decides, as in Orca, and a table of children that may never be cleared would hold a terminal at working. A `clear` (Claude Code sends it at exit) or a reset (RIS) drops it, and the terminal is judged from its screen again, from a fresh start
- A change to done, blocked (with what it waits for: an approval, an answer, a sign-in) or error is pushed once it held 3 seconds or the agent went on to anything but work (idle, or a `clear` as a one-shot run quits), as are later blocks: some agents report done between steps and work on. A block is pushed only while it still holds after the 3 seconds (one answered or dropped at once waits for no one). The same report sent again is no new end; one with another line (the next approval) is. Idle is not taken as an end
- While a state is reported, its screen and its bells (BEL, OSC 9/777/99) push nothing: an agent at its prompt rings again later ("waiting for your input"), which the done push already said
- The page's stopped marks follow it: set on done, blocked and error, gone on working

## Consequences

- Waiting for background work, thinking without output and long tool runs are no longer pushed as done; an approval or a question is pushed as such, with the agent's own line
- An agent that quits without a `clear` (killed, crashed, or one that does not send it) leaves its last state: the terminal pushes nothing until it is reset or ends
- An agent that ends its turns with idle instead of done is never pushed as done
- A reattach (the daemon's hello says the terminal was not created, or OpenShell's main process, which replays on every connect) leaves the probe unanswered for the first 5 seconds: the replay may hold an old probe, and the answer would land on a shell's command line. DA1 and the other queries in a replay are still answered
