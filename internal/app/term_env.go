package app

import (
	"slices"
	"strings"
)

// The terminals' environment beyond what the sandbox was created with.
// OpenShell fixes a sandbox's environment when it creates it (no update,
// and a provider's values are placeholders), so Iwato keeps a file in the
// sandbox user's home, ~/.config/iwato/env, which the standard image's
// shell init reads (sandboximage/etc/env.sh, from /etc/profile.d and
// /etc/bash.bashrc, before the owner's ~/.profile and ~/.bashrc).
//
// Each line is conditional on a provider's variable, which OpenShell's
// supervisor puts in the environment of the main process and of every exec
// once the provider is attached (and takes away once it is detached): the
// main terminal sees the providers of each start, the extra terminals
// those of the supervisor's last sync. A line that depends on the kind of
// provider, not only on its variable, is in the file only while such a
// provider is attached: Iwato writes the file on every start and after
// every attach or detach on a running sandbox (when it differs). A value
// set before (the sandbox's environment, the parent shell) is kept, and the
// owner's rc files, read later, still win. The one gap is the first start
// of a new home volume: the main shell may start before Iwato's first write.

// termEnvPath is the file, relative to the home.
const termEnvPath = ".config/iwato/env"

// termEnvContent is the file: grok's GROK_AUTH_PROVIDER_COMMAND when the
// xAI subscription provider gives XAI_OAUTH_TOKEN, Codex's auth.json with
// the Codex sign-in provider and its account (codexAuthLines), with a
// Claude sign-in provider (claudeSignIn) its scopes, as both Claude
// providers give CLAUDE_CODE_OAUTH_TOKEN, and TZ for a zone other than UTC.
func termEnvContent(claudeSignIn bool, codexAccount, zone string) string {
	s := "# Written by Iwato; edits here are lost.\n" +
		"# Set your own values in ~/.bashrc (read later).\n" +
		termEnvIf(grokOAuthCredentialKey, "GROK_AUTH_PROVIDER_COMMAND", grokAuthCommand) +
		codexAuthLines(codexAccount) +
		// Claude Code scrolls 3 lines per wheel report only in the terminals it
		// knows (VS Code, Windows Terminal); 1 elsewhere.
		termEnvDefault("CLAUDE_CODE_SCROLL_SPEED", "3")
	if zone != "" && zone != utcZone {
		s += termEnvDefault("TZ", zone)
	}
	if claudeSignIn {
		s += termEnvIf(claudeOAuthCredentialKey, "CLAUDE_CODE_OAUTH_SCOPES", claudeCodeScopes)
	}
	return s
}

// claudeCodeScopes tells Claude Code what the sign-in token may do: it
// takes a token from CLAUDE_CODE_OAUTH_TOKEN as inference-only otherwise
// and hides /usage (user:profile). user:mcp_servers is left out: claude.ai
// connectors go through mcp-proxy.anthropic.com, which the profile does
// not allow.
var claudeCodeScopes = strings.Join(slices.DeleteFunc(strings.Fields(claudeScopes), func(s string) bool { return s == "user:mcp_servers" }), " ")

// hasClaudeSignIn tells whether a provider of the Claude sign-in profile
// is among the attached ones.
func hasClaudeSignIn(list []ProviderInfo, attached []string) bool {
	for _, p := range list {
		if slices.Contains(attached, p.Name) && providerBase(p) == claudeSubscriptionProfileID {
			return true
		}
	}
	return false
}

// termEnvIf is a line that exports name=value when the variable cond is
// set and name is not.
func termEnvIf(cond, name, value string) string {
	return `if [ -n "${` + cond + `-}" ] && [ -z "${` + name + `-}" ]; then export ` + name + "=" + shellQuote(value) + "; fi\n"
}

// termEnvDefault is a line that exports name=value when name is not set.
func termEnvDefault(name, value string) string {
	return `if [ -z "${` + name + `-}" ]; then export ` + name + "=" + shellQuote(value) + "; fi\n"
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// termEnvScript writes the file ($1) as the sandbox user when it differs,
// without going through a link (the directories are the user's own, made
// when missing; the file is replaced by a rename).
const termEnvScript = exportHome + `set -u
umask 077
h=${HOME:-}
case $h in /*) ;; *) exit 0 ;; esac
[ -d "$h" ] && [ ! -L "$h" ] && [ -O "$h" ] && [ -w "$h" ] || exit 0
f=$h/` + termEnvPath + `
own() {
  [ -L "$h/$1" ] && return 1
  [ -e "$h/$1" ] || mkdir -m 700 "$h/$1" 2>/dev/null || return 1
  [ -d "$h/$1" ] && [ ! -L "$h/$1" ] && [ -O "$h/$1" ] && [ -w "$h/$1" ]
}
own .config && own .config/iwato || { echo "~/.config/iwato is not a directory of the user's own" >&2; exit 1; }
t=$h/.config/iwato/.env.$$
rm -f "$t"
set -C
printf '%s' "$1" >"$t" || exit 1
if [ -f "$f" ] && [ ! -L "$f" ] && cmp -s "$t" "$f" 2>/dev/null; then rm -f "$t"; else mv -f "$t" "$f"; fi
`
