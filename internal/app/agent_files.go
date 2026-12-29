package app

// agentFilesScript places the agents' global instruction files in the
// sandbox user's home so that they read /AGENTS.md ($1), which no agent
// reads by itself: ~/.claude/CLAUDE.md importing it, and ~/.codex/AGENTS.md
// and ~/.gemini/AGENTS.md (agy's) linking to it. It runs as the sandbox
// user (so the files are the user's), places a file only when there is none (a
// dangling link counts), never goes through a link to a directory, and
// does nothing when the home or /AGENTS.md does not fit (any image).
const agentFilesScript = exportHome + `set -u
umask 022
a=$1
h=${HOME:-}
case $h in /*) ;; *) exit 0 ;; esac
[ -d "$h" ] && [ ! -L "$h" ] && [ -O "$h" ] && [ -w "$h" ] || exit 0
[ -f "$a" ] && [ -r "$a" ] || exit 0
# own DIR: $h/DIR, a directory of the user's own (made when missing).
own() {
  [ -L "$h/$1" ] && return 1
  [ -e "$h/$1" ] || mkdir -m 700 "$h/$1" 2>/dev/null || return 1
  [ -d "$h/$1" ] && [ ! -L "$h/$1" ] && [ -O "$h/$1" ] && [ -w "$h/$1" ]
}
absent() { [ ! -e "$1" ] && [ ! -L "$1" ]; }
set -C
if own .claude && absent "$h/.claude/CLAUDE.md"; then
  printf '@%s\n' "$a" >"$h/.claude/CLAUDE.md" 2>/dev/null && echo "placed ~/.claude/CLAUDE.md"
fi
if own .codex && absent "$h/.codex/AGENTS.md"; then
  ln -s "$a" "$h/.codex/AGENTS.md" 2>/dev/null && echo "placed ~/.codex/AGENTS.md"
fi
if own .gemini && absent "$h/.gemini/AGENTS.md"; then
  ln -s "$a" "$h/.gemini/AGENTS.md" 2>/dev/null && echo "placed ~/.gemini/AGENTS.md"
fi
exit 0
`
