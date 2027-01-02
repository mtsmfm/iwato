# 0060. A budget for each source

- Status: Accepted
- Date: 2027-01-02

## Context

A sandbox had one amount for all the places it rents from ([ADR 0053](0053-budgeted-workers.md)). What it showed as spent was the sum over them, which matches no provider's own page. The money differs too: RunPod and Vast.ai are paid in advance, each from its own balance, and others give free credits every month. And an owner could not keep one sandbox from one source.

## Decision

- The owner sets an amount for each source, per sandbox. Without one, or with 0, nothing is rented there. How many at once and the longest rental stay one limit for all
- There is no total to set: the page only shows the sum
- Agents see what is left by source. Offers show only what the rest at their source can pay for
- An amount is used up once, like before. It does not come back every month, whatever the source gives
- Removing a source's API key removes the amounts for it
- A budget from before is dropped and the owner sets it again: what was spent of it was not kept by source. Machines that are rented go on to their end

## Consequences

- What is left at one source cannot be used at another: an agent may be refused although the sum would do
- A new source has no amount until the owner gives it one
