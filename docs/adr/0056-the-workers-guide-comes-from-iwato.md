# 0056. The workers' guide comes from Iwato

- Status: Accepted
- Date: 2026-12-31

## Context

[ADR 0035](0035-short-agents-md-with-topic-files.md) keeps the agents' topic files in the image. The workers' one describes an API that `iwato-netd` serves and that changes with Iwato, while a sandbox keeps its image until it is recreated: after an update, agents went on without knowing that they can choose among offers.

Mounting the file into sandboxes was not chosen: it needs a restart too, and a sandbox's mounts are part of what the runtime guards.

## Decision

- `iwato-netd` serves the guide at `http://policy.local/v1/workers/guide`, also without a budget. `/AGENTS.md` names this address in place of a topic file
- `GET /v1/workers` names it too (`guide`), for images whose text points to the old file
- The other topic files stay in the image: they describe the image

## Consequences

- The guide is as new as Iwato's network part, in every sandbox
- An agent needs one request instead of reading a file
