# Network: proposing a rule

How to submit a proposal is in `/etc/openshell/skills/policy_advisor.md` (OpenShell's Policy Advisor guide; also a skill in `/etc/openshell/skills/policy-advisor/`). What to put in it:

- Make the proposal as narrow as the task allows: the exact host and port, and for HTTP APIs an L7 REST rule with the methods and paths you are about to use. A rule the owner approves applies to every program, whatever `binaries` says, so name the program you are using and do not write helpers to fit a rule. A blocked HTTPS connection does not tell you the path, but you know what you were doing (for example `gh api -X PUT /repos/OWNER/REPO/contents/FILE`): propose that.
- OpenShell may already have drafted a broad host:port proposal for the denial. Submit your narrower one anyway; it supersedes the broad draft.
- Write `intent_summary` for the owner: what you are doing and why, in one or two sentences. Say so when the traffic cannot be inspected (ssh, database protocols) and the rule therefore cannot be narrowed to paths. git over HTTPS is inspected: its rule takes the repository's paths.
- Writes through a provider (`git push`, creating a PR): see `/etc/iwato/agents/providers.md`

## Programs you rebuild

- OpenShell pins the SHA-256 of every executable in a connection, the process and each parent, the first time it sees that path; once the file at the path changes, its connections are denied ("binary integrity check failed", "Binary integrity violation ... executable changed") until the sandbox restarts, and nothing re-trusts it (at most 4096 paths are pinned per run). So build each version to a new path, for example `v=~/bin/app-$(date +%s); go build -o "$v" ./cmd/app && ln -sfn "$v" ~/bin/app`, and delete old builds, or tell the owner that each rebuild needs a sandbox restart. `go run` already builds to a new path.
- A denial (in its message or `/v1/denials`) that names the integrity check is not a missing rule: do not retry it in a loop and do not propose a broader rule for it.
