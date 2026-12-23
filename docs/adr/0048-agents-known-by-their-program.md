# 0048. Agents are known by the program that runs

- Status: Accepted
- Date: 2026-12-23

## Context

The sidebar lists terminals by topic or title (ADR 0046, 0047). Some agents put their own name before the title ("Antigravity CLI · Fix the login"), which fills the row, and a topic does not tell which agent it is.

A logo tells it at a glance, but the logos are trademarks: Anthropic, OpenAI and Google ask for permission to use theirs, and Anthropic and OpenAI forbid changing them. The licenses of icon collections cover the drawings, not the trademarks.

Not chosen: agents announcing themselves (it depends on each agent following an instruction, and costs a command per session); an id in OSC 7501 (not every agent reports); shipping the logos, as several open source tools do.

## Decision

- The sandbox daemon tells the name of the program in the terminal's foreground, each time it changes: the base name of its command, or of the script an interpreter runs. Never its arguments
- The page has the table of known agents (program, name, mark), so a new agent needs no new image. It shows the mark and leaves the agent's name out of the title
- From a daemon that does not tell the program, the page goes by a title that starts with an agent's name
- Iwato ships marks of its own, which do not resemble the logos. When the owner asks, and only then, it fetches the icon each agent's site shows in a browser's tab, keeps it on the owner's PC and shows it unchanged
- Screenshots and videos in the repository show the marks

## Consequences

- It works for every agent without its cooperation, and stops when the agent ends
- An agent behind a wrapper that stays in the foreground, or inside tmux, is not known
- The program is looked at when the terminal writes, at most once a second once its process group has had the foreground for a second
- Fetching gives no permission from the owners of the logos; it keeps them out of what Iwato distributes
- A site that moves its icon or refuses the request leaves the mark, or the icon fetched before. Codex shows ChatGPT's icon
