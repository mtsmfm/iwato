# 0035. A short /AGENTS.md that names topic files

- Status: Accepted
- Date: 2026-12-14

## Context

Every agent session reads `/AGENTS.md` whole: Claude Code through `~/.claude/CLAUDE.md` (`@/AGENTS.md`), Codex and the Antigravity CLI through links (`agent_files.go`). By December 2026 the image's text had grown to 12.5 KB (about 3,000 tokens), sent with every request of every session. Most of it serves a few situations: how to word a rule, Atlassian's MCP, installing agent CLIs and browsers, the desktop, the GPU. ADR 0016 puts what agents need into what they already read, and leaves open how much of it must be read every time.

Not chosen:

- Agent skills (loaded when their description matches): each agent has its own place and format (`~/.claude/skills`, Codex's), so Iwato would place and keep one copy per agent, and agents without skills would get nothing
- Dropping the details: they were each written after an agent got a situation wrong

## Decision

- `sandboximage/AGENTS.md` keeps what an agent must know before it can think of looking: what a denial looks like and that it proposes a rule at once, never printing a placeholder, what persists, no root, the package cooldown and installing from the lockfile. Each other topic gets one line that names the situation and the file to read first. A topic whose failure announces itself and costs little goes to a topic file without a line of its own (a rebuilt program's "binary integrity" denial: the denial's message and the guide read on a denial cover it, and a restart recovers). What only the owner's request brings up stays in the user docs (`termTrace` recordings). What an agent finds out at once by itself is not said (the image's contents, git's SSH remotes for GitHub, which `/etc/gitconfig` rewrites), nor what a file it must read anyway says (waiting for a proposal's decision: submitting one needs the Policy Advisor guide)
- The details are plain Markdown files in `sandboximage/etc/agents/`, which the existing `COPY etc/ /etc/iwato/` installs as `/etc/iwato/agents/*.md`. Any agent can read them; no helper command is added (ADR 0016)
- A test (`TestAgentsMDIndexesTheTopicFiles`) checks that `/AGENTS.md` names every topic file, that every `/etc/iwato/agents/` path in the texts exists, and that `AGENTS.md` stays under 6,000 bytes

## Consequences

- Every session reads about 3.5 KB instead of 12.5 KB
- An agent that does not read a topic file in its situation misses the detail; the line in `/AGENTS.md` names the situation to make that less likely. A new detail goes into a topic file unless an agent would get it wrong without knowing to look
- Sandboxes get the change when they are recreated with a newer image; an older image keeps its long `/AGENTS.md`
