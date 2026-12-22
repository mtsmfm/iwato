# 0046. The sidebar lists the terminals

- Status: Accepted
- Date: 2026-12-23

## Context

The owner runs several agents at once, one per terminal, in several sandboxes. The page listed sandboxes in the sidebar and a sandbox's terminals as numbered tabs over the terminal, so which terminal waits was seen only after opening its sandbox, and a tab's number did not say what it was. Iwato already keeps what each program reports of itself (ADR 0034, 0040) and its title.

Not chosen: one terminal per sandbox (an agent and a shell on the same files need two); showing a state judged from the screen (ADR 0040); a flat list without sandboxes (the policy, the files and the providers belong to a sandbox, and the title of a shell does not say where it runs).

## Decision

- The sidebar lists each running sandbox's terminals under its name, with the program's title and state. The row of tabs over the terminal goes
- On phones a bar names the terminal in view, with its state and how many others wait for the owner; a tap opens the same list over the terminal. A row of chips hid the waiting ones off the screen
- The sandbox stays the unit of everything else: its entry opens it, keeps its place, its counts and Ctrl+1–9
- The states come from memory in one request for all sandboxes, never from the engine

## Consequences

- A terminal of another sandbox is one press away, and which one waits shows from anywhere
- A terminal goes by its title, and by a number ("Terminal 2") only until its program sets one; a program that reports nothing has a grey dot
- On phones, going to another terminal takes two taps
- The sidebar is wider (248px), and its list scrolls sooner
- A state can be up to 3 seconds late
