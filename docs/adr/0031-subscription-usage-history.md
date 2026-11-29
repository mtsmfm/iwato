# 0031. Keep the subscriptions' usage over time

- Status: Accepted
- Date: 2026-11-29

## Context

- [ADR 0026](0026-subscription-usage-read-in-a-sandbox.md) keeps only each service's last reading, in memory: the sidebar shows where a window is, not whether it will last until its reset
- The owner wants the history as a chart and a warning when the current pace runs a window out first
- The services answer only the current percent and reset time; none gives a history or a pace (Claude's answer has a `pace` field, always null so far)

## Decision

- Each window's reading is appended to `usage-history.jsonl` in the config folder when its percent or reset changes (one JSON line: time, service, window, model, percent, reset). Readings older than 8 weeks are dropped when Iwato starts and once a day. It holds no secret; **Delete everything** deletes it
- The forecast is computed from it: the faster of the window's average pace and its last day's (the last hour's for windows of a day or less), carried on to the reset. `GET /api/usage` gives each window the percent expected at the reset and, when it comes first, the time it reaches 100%
- The sidebar shows bars only: the numbers are in the title. Windows of a day or more get a mark where an even pace would be now, and a bar turns amber when the forecast reaches 100% before the reset. A click opens the window's chart (`GET /api/usage/history`): the readings, the previous window's, an even pace and the forecast

## Consequences

- Iwato only knows what it read: a gap while no sandbox had the provider shows as a flat line, and a burst between two readings as one step
- The forecast is a straight line from the recent pace; a quiet night after a busy day lowers it the next morning
- The file grows with the readings that change (at most one line per window every 5 minutes while a page is open), a few hundred kilobytes for 8 weeks
