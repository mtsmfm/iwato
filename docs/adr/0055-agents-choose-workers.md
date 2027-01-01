# 0055. Agents choose among the machines Iwato lists

- Status: Accepted; its limit on the price of traffic superseded by 0058
- Date: 2026-12-31

## Context

[ADR 0053](0053-budgeted-workers.md) has Iwato rent the cheapest machine that fits and shows regions and the source to the owner only. In use that was too little:

- The cheapest machine can be a bad one. One host that advertised 900 Mbit/s took 0.05 MB/s from the sandbox, another 8.5; the agent could neither see where a machine was nor ask for another kind.
- Some work may not run everywhere: a model's licence can leave out countries.
- A machine that ended while it was prepared was gone without a word.

The sources differ: Vast.ai lists single machines, RunPod kinds of machines by data center, and clouds such as EC2 instance types by region.

## Decision

- **An agent can list offers and rent one of them.** An offer has the same fields for every source: source, one machine or a kind, country, price, the price of traffic, CPUs, memory, disk, GPU, whether it can be interrupted. What a source does not tell is left out, never guessed. What only some sources tell (processor, reliability, advertised line speed, how long it is offered, stock) is shown to weigh, but is no condition: it would leave out the other sources.
- **Only what Iwato listed can be rented**, for 10 minutes, by a name that means nothing outside that sandbox. So the conditions of each source (verified hosts, the kernel, the price of traffic) are not the agent's to drop, and the budget holds as before.
- The list has 40 offers at most: first the two cheapest of each source, country and GPU, so that it shows the choice there is, then the cheapest of the rest.
- Without an offer Iwato still picks the cheapest. Both ways take countries, countries to leave out, the most an hour may cost, and a source. A machine whose country is not known fits neither condition on countries.
- **The speed is measured, not taken from the source**: once, when a worker is first reached, for 3 seconds. The agent decides what to do about a slow one; Iwato returns none by itself.
- A worker that ended without being returned is shown for an hour, with the reason as far as Iwato can tell.

## Consequences

- The agent learns which providers the owner uses, and roughly where the machines are. The keys and the providers' own errors stay with the owner.
- A new source has to say the country, the price of traffic and whether an offer is one machine or a kind; nothing changes for the agents.
- EC2 and the like charge much more for traffic: before one is added, traffic has to count toward the budget. All of a worker's traffic passes `iwato-netd`, which can count it.
- The owner cannot forbid a country for all sandboxes; the agent has to be told.
