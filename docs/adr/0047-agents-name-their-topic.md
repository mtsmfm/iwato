# 0047. Agents name their topic through a command

- Status: Accepted
- Date: 2026-12-23

## Context

The sidebar lists terminals by title (ADR 0046). An agent's title is often only its own name ("Claude Code"), so several agents look alike. OSC 7501 reports a state and what an agent waits for, not what it works on.

Not chosen: a hook or a plugin per agent (one implementation per CLI, and changes to the owner's settings); asking a model to summarize the screen (it costs tokens, and Iwato does not judge the screen, ADR 0040); the first prompt (often long, and Iwato would have to read what the owner types); setting the title (the agents overwrite it).

## Decision

- `/AGENTS.md` asks every agent to run `iwato-topic "TOPIC"` at the start of a task and when the task changes
- The command writes Iwato's own OSC 6464 (`topic;BASE64`) to the outermost terminal among its parents: agents run commands without a terminal, or in one of their own
- Iwato keeps it with the terminal, at most 60 characters and none of them control characters, and forgets it when the program goes away. The page shows it as text, before the title

## Consequences

- One mechanism for every agent that reads `/AGENTS.md`; a topic is only as reliable as the agent's following of it
- It costs one command per task and a few lines in every session's context; Claude Code asks for permission once unless allowed
- Any program in the sandbox can set a terminal's name in the list, as it can its title
- It needs an image with the command; inside tmux the command's parents do not lead to the owner's terminal
- The daemon replays the last topic it read whole: one split between two reads is lost, or an older one shows, once Iwato attaches again after more than 1 MiB of output
