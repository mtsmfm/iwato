# 0040. A terminal is pushed about only for what its program says

- Status: Accepted
- Date: 2026-12-20

## Context

ADR 0017 and 0018 guess from the screen when a terminal is done: work is a screen that keeps changing, done is a minute without change, with owner input windows, volatile rows, ticking counters and agents' working hints taken out (`notifier.go`). ADR 0034 made agents that report their state (OSC 7501) judged by that, and left the screen's guess for the other programs and for sandboxes whose daemon cannot tell when a program went away.

The guess still pushes when output merely pauses (a log that goes quiet, a shell after a command, an agent in an older sandbox), and the owner found Iwato's notifications too frequent next to Slack's or Discord's, which notify for what is addressed to the owner. Orca announces nothing from idle timers; Omarchy removed its tmux silence alerts as noisy (ADR 0034).

Not chosen: keeping the guess behind a setting (the owner does not want guesses); a shell's own report of a command's end (OSC 133), which needs shell integration in the image and can come later as a report like OSC 7501.

## Decision

This supersedes ADR 0017 and 0018, and the screen's judgement that ADR 0034 returns to.

- A terminal is pushed about only when its program says so: the state it reports (ADR 0034), or, from a program that reports none, a bell or a desktop notification (BEL, OSC 9, OSC 777 `notify`, OSC 99) outside the owner's input windows (5 seconds after any client input), at once and at most once a minute per terminal
- The screen is never judged: output that stops changing pushes nothing
- The page's stopped mark shows while the program reports done, blocked or error: it goes on working (ADR 0034) and when the state goes (the program quit). A bell pushes and leaves no mark: with no screen to watch, nothing would tell when the owner took the terminal up again

## Consequences

- Pauses in output no longer push; what is pushed is what an agent or a program meant to tell
- A long command in a shell is pushed only if it rings (`make; printf '\a'`)
- Claude Code before 2.1.295 and sandboxes created before ADR 0034's daemon get no done push, only their bells (Claude Code's "Terminal bell" notifications): update Claude Code, recreate the sandbox
- An agent that neither reports its state nor rings is never pushed
- A bell while a page is in use shows nothing: it is not pushed then, and not marked
- A one-shot agent run (`claude -p`) loses its mark once it quits, usually before a page shows it: its end is pushed only while no page is in use
