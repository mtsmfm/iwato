# Network: proposing a rule

Outbound connections go only where the sandbox's policy allows. Iwato answers a blocked HTTP request with 403 and `{"error":"policy_denied","reason":…,"method":…,"host":…,"path":…}`; other blocked connections fail. The owner decides each proposal in Iwato; none is approved by itself.

The owner may have chosen a mode in which a host that no rule names can be read (`GET` and `HEAD` on ports 80 and 443, no body, no credentials) without a rule: `GET /v1/policy/current` then has `iwato_read_network`. Just try a read, and propose only what is refused:

- `only_reads`, `only_anonymous_reads`: it sends something, or credentials. Propose a rule
- `read_limit`: the sandbox has sent as much in URLs as it may in a day. Propose a rule for the hosts you still need
- `not_inspectable` (in `/v1/denials`; the connection fails): the program does not accept the sandbox's certificate, or does not speak HTTP. Propose an endpoint without `protocol`
- Once a rule names a host, only its rules hold: include the reads you need of it

## The API

`http://policy.local`, from any program in the sandbox:

- `GET /v1/denials?last=10`: what was blocked last, newest first
- `GET /v1/policy/current`: the policy as YAML
- `POST /v1/proposals`: proposes rules. The answer has `accepted_chunk_ids` (one per accepted rule) and `rejection_reasons` (why the others were refused before the owner saw them: fix and send those again)
- `GET /v1/proposals/ID/wait?timeout=300`: waits for the owner's decision, up to 300 seconds; `/v1/proposals/ID` answers at once. `status` is `pending` (ask again), `approved` (retry what was blocked) or `rejected` (`rejection_reason` has the owner's words: follow them, or ask the owner)

```sh
curl -sS http://policy.local/v1/proposals -d '{
  "intent_summary": "Create a pull request in ORG/REPO, as asked. Needs the GitHub token.",
  "operations": [{"addRule": {"ruleName": "github_pr_create", "rule": {
    "endpoints": [{"host": "api.github.com", "port": 443, "protocol": "rest",
      "rules": [{"allow": {"method": "POST", "path": "/repos/ORG/REPO/pulls"}}]}],
    "binaries": [{"path": "/usr/bin/gh"}]}}}]
}'
```

An endpoint has `host`, `port` or `ports`, and:

- HTTP and HTTPS, git over HTTPS included: `"protocol": "rest"` with `rules` (methods and paths), or `"access": "read-only"`, `"read-write"` or `"full"`. `"path"` limits the endpoint to a part of the host
- WebSocket: `"protocol": "websocket"` with `access`
- Anything else (ssh, databases): no `protocol`. It cannot be inspected or narrowed: say so in `intent_summary`
- An address inside the owner's network: `"allowed_ips"` too

`deny_rules` are refused: list only what the task needs.

## What to propose

- **Propose freely.** Submit every rule the task needs without asking first, and keep doing so until the owner tells you to stop. Never retry a blocked request in a loop.
- **As narrow as the task allows**: the exact host and port, the methods and the paths. A blocked HTTPS connection does not tell the path, but you know what you were doing (`gh api -X PUT /repos/OWNER/REPO/contents/FILE`): propose that. No wildcard hosts such as `*.com`.
- **A rule is for every program.** `binaries` only tells the owner what asked.
- **`intent_summary` is for the owner**: what you are doing and why, in one or two sentences. Say when the request needs a provider's token: a proposal cannot carry it, the owner attaches it when approving.
- **Never put query strings, tokens or other secrets in a path.**
- **Versions are `*`**, so that the next version needs no approval: `/go/go*.linux-amd64.tar.gz`. `*` matches one path component, `**` several. Do not use `**` for a version.
- **Read wide, write narrow.** `GET`, `HEAD` and `OPTIONS` may use `**` inside the scope below. `PUT`, `POST`, `PATCH` and `DELETE` name the exact path, with `*` only for an id or a number (`/repos/ORG/REPO/pulls/*/merge`).
- **Hosts where anyone can publish files** (`github.com`, `api.github.com`, `raw.githubusercontent.com`, `gist.github.com`, `gitlab.com`, `huggingface.co`, `storage.googleapis.com`, object-storage buckets, package registries that take uploads) say nothing about who wrote the content. Limit the path to the owner the task is about (organization, account or bucket) and, when it is about one repository, to that repository; inside that, use `*` for what changes from one request to the next:
  - git over HTTPS: `GET /ORG/REPO/info/refs`, `POST /ORG/REPO/git-upload-pack`, and to push `POST /ORG/REPO/git-receive-pack`. Write the path as the remote's URL has it (with `.git` when the URL has it), and take `ORG/REPO` from the remote or the task
  - GitHub REST: `/repos/ORG/REPO/**` for reads, the exact path for writes
  - raw content and archives: `/ORG/REPO/**`
  - `ORG/*` only when that owner is the user's own or the task names it. Never wildcard the owner itself (`/*/*/...`, `/**`), and never allow such a host by its name alone
- At most 30 proposals wait at once. The same rule again returns the waiting proposal's ID.
- Writes through a provider (`git push`, creating a PR): see `/etc/iwato/agents/providers.md`
