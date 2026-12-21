# 0042. A WebSocket endpoint takes only its upgrade and messages

- Status: Proposed
- Date: 2026-12-21

## Context

Codex opens the Responses API as a WebSocket on `chatgpt.com/backend-api/codex/responses` and falls back to `POST` on the same path. It falls back when its WebSocket retries are used up (HTTP for 5 minutes) and at once when the socket is closed with 1009 before an answer, which OpenShell's relay does to a client message over 4 MiB (Codex's first message on a connection carries the whole conversation).

In OpenShell v0.1.12 a path takes one protocol. A REST endpoint refuses upgrades (403 `unsupported_l7_protocol`), so with the Codex provider's REST rule every start of codex waits about 8 seconds for its retries before it uses HTTP. A WebSocket endpoint refuses every request that is not an upgrade, and the relay and the policy engine (`sandbox-policy.rego`, `selected_l7_protocol`) route a request to the most specific matching path; so a WebSocket endpoint on the exact path (OpenShell's own fix for its Gator profile, ai-openshell/openshell#6409) refuses the fallback, and a long session can then not continue. Upstream issue: ai-openshell/openshell#6787.

Not chosen: turning off Codex's WebSocket (0.179 has no switch; the built-in `openai` provider cannot be overridden, and a renamed provider records sessions under another id); the exact-path rule alone (the fallback refused); waiting for upstream (the 8 seconds until then).

## Decision

- The patched supervisor (ADR 0021) also routes by method: a WebSocket endpoint takes only `GET` (the upgrade) and `WEBSOCKET_TEXT` (its messages). Any other request on its path goes to the most specific matching endpoint of another protocol, in the relay, the forward proxy and the policy engine alike
- The Codex provider's rule adds a WebSocket endpoint on `/backend-api/codex/responses` beside the REST `/backend-api/codex/**`
- The patch is dropped when upstream ships an equivalent

## Consequences

- codex starts without the wait, and its HTTP fallback passes under the REST rule
- A `GET` without an upgrade on a WebSocket path is still refused, as upstream: only other methods move
- The change is not limited to Codex: every policy with a WebSocket endpoint more specific than another endpoint on the same path now sends that path's non-`GET` requests to the other endpoint instead of refusing them. The other endpoint's own rules decide, so nothing is allowed that its rules do not allow
- The gateway is the release's and validates as before (the two paths differ in specificity). A Cedar policy's routing is not patched
