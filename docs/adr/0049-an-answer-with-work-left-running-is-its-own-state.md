# 0049. An answer with work left running is its own state

- Status: Accepted
- Date: 2026-12-23

## Context

Claude Code goes on reporting `working` (OSC 7501, ADR 0034) after its turn ended while a command it started still runs. Waiting for tests that is right, and nothing should be pushed. With a server left running it never becomes `done`, and the owner, whose turn it is, sees an agent at work.

Its report tells the two apart from a turn in progress: only once the turn ended does the message read "1 shell still running". Each thing left running has a child record (`id`, `title`), cleared when it ends.

Not chosen: Claude Code's `Stop` hook, whose `background_tasks` says the same, as cmux uses (settings in every sandbox, for one agent; ADR 0034's reasons stand); telling tests from servers (the report does not, and the title lets the owner judge).

## Decision

This amends ADR 0034, which kept no child records.

- `working` with a message of the form "N … still running" is the state `background`. The sidebar shows it apart from working and done, with the titles of what runs
- Of the child records only the titles are kept, until the child ends or the program reports done or idle, and shown (at most 8) only in that state. They never decide the state
- `background` pushes nothing and leaves no stopped mark, as `working`; the phone's count of waiting terminals leaves it out, as it does done

## Consequences

- It needs no new image: a daemon with `status` is enough
- It hangs on Claude Code's wording. When that changes, the terminal shows as working, as before
- The titles can be fewer than what runs, when a child's report is no longer in the output replayed after Iwato restarts
- A server left running is not pushed about: the owner sees it in the list only
