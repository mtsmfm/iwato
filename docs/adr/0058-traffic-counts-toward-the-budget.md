# 0058. Traffic counts toward the budget

- Status: Accepted
- Date: 2027-01-01

## Context

Each Vast.ai host sets a price for a GB in and out. The budget did not count it, so Iwato took only hosts that ask at most $0.005. On 2027-01-01 that left out half of the machines, and 94 of 116 in the `vast/datacenter` tier, whose prices go up to $0.05: 100 GB are $5 that no budget would hold.

A higher limit alone, or one the agent sets, was not chosen: the budget is what the owner trusts.

## Decision

- A need may say `traffic_gb`, what will be copied both ways. Then a host's price of traffic does not matter, and its cost is reserved with the rental's: the GB and a fifth more (packets sent again and headers, which Iwato does not see), and what the machine downloads to start
- `iwato-netd`, which carries all of a worker's traffic, counts the bytes. At the limit it ends the SSH connections and opens no more; the worker goes on, and `extend` takes more GB within the budget. 200 MB past it, which only a worker that sends unasked reaches, the tunnel ends too
- The counts are in a file on `iwato-netd`'s volume, by the rental's key. Every running `iwato-netd` adds its part, so neither an update nor a restart forgets any; a rental is settled once its count is known
- A machine whose price of traffic rises above its offer's is returned, as one whose hour does. Without `traffic_gb` this is only above $0.005
- Offers tell `expected_cost`, for the hours and the traffic asked for, and come in its order. `max_traffic_cost_per_gb` narrows them
- Without `traffic_gb` all is as before: hosts up to $0.005, not counted

## Consequences

- Sources with dear traffic, such as EC2, can be added
- The amount stays an estimate. A provider may count otherwise, and what strangers send to the machine's port is not seen
- An `iwato-netd` that crashes loses the count of its last 2 seconds
