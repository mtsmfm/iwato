# 0044. main's builds take nothing from pull requests

- Status: Accepted
- Date: 2026-12-22

## Context

Agents push branches to this repository, and the owner installs `edge` without looking at each branch. Yet an unmerged pull request could reach it:

- `image.yml` tagged both main's and pull requests' images `src-<hash>` and did not rebuild an existing one, so main could publish an image a pull request had built. Releases read the BuildKit cache pull requests wrote
- Jobs whose token writes packages or releases ran the pull request's own scripts. Such a token can replace any tag or release, `edge` included
- The hash left out `internal/agentsmd`, which the daemon contains: images that differ could share a tag

Alternatives: pull requests from forks only (needs a second account, and forks get no builds to try, ADR 0019); a signature the updater checks (larger; can be added on top); building both images on every push to main (the gateway takes up to 17 minutes, and a new digest recreates the owners' gateways).

## Decision

This supersedes the image tags in ADR 0019 and ADR 0024; the rest of both stays.

- main tags its images `main-src-<hash>` and takes only those; the edge exes and main's e2e pin only those. Pull requests tag theirs `src-<hash>`, and use main's when it has the same sources
- main and pull requests write separate BuildKit caches. main and releases read only main's
- No job whose token writes packages or releases runs code from a pull request. The scripts run in jobs with a read-only token. Dockerfiles, and the daemon those jobs built, are used only inside BuildKit

## Consequences

- After a merge that changes an image's sources, main builds it again: edge waits for it, though main's cache shortens the build
- This holds only while a pull request cannot change the workflows, since GitHub runs the pull request's own version of them. The tokens given to agents must not have GitHub's `Workflows` permission, so the owner pushes workflow changes
- A token with `Contents: write` can still replace a release through the API: in a sandbox, the owner refuses such a proposal
- `release.yml` runs whatever commit a `v*` tag names, so those tags need a ruleset that keeps agents from creating them
- A pull request can still publish an image under the hash of another's sources: `src-` images are only as trusted as every open pull request
- A change to `scripts/pr-build-comment.sh` takes effect once merged
- `pr-<N>` builds remain unmerged code, as ADR 0019 says
