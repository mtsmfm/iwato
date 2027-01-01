# 0061. Modal as a source of workers

- Status: Accepted
- Date: 2027-01-02

## Context

Modal's sandboxes start in seconds and are billed by the second, with $30 of free credits a month. They differ from the machines of [ADR 0053](0053-budgeted-workers.md): the address is a relay's, GPUs run only under gVisor, whose kernel has neither seccomp's user notification nor Landlock, and there is no API for prices or stock.

With the Modal provider an agent can run code there itself, but that code reaches the internet.

## Decision

- **Modal is a source like the others**: the same needs, offers, budget, tunnel and `ssh`. CPUs and memory are asked for and limited at the same number, so an hour has one price
- **Nothing reaches out from the start on.** The image is built at Modal with the tools in it, and the sandbox starts with an outbound policy that blocks everything, name lookups too. Only the worker's port is published, as raw TCP, and the tunnel inside is Iwato's own
- CPU machines (`modal/vm`) have a kernel of their own, and the isolation of 0053 is in place there as well
- **GPU machines (`modal/gvisor`) rely on Modal's policy alone.** `iwato-init` starts no program there before it has seen that no address outside answers and that no name is looked up. Only an offer marked `closed` allows this; anywhere else a worker without the isolation ends
- GPUs can be taken away by Modal, so they are offered only to who asks for `interruptible`
- A sandbox is made to live 24 hours, the most there is: the lease and Iwato end it sooner. An extension past that is refused
- The relay's host name is looked up when Iwato lists the machines: everything else goes on with addresses
- Modal's Go SDK is used. Its API is gRPC and is not promised to stay

## Consequences

- On GPU machines a fault in Modal's blocking lets a worker's programs out. Whoever runs Modal can read what is sent there anyway, as at every source
- The prices are typed in. When Modal raises them, the budget is wrong until Iwato is updated
- A CPU costs several times RunPod's: an agent that only looks at the price rarely chooses Modal for CPU work
- The first use of an image takes minutes. The agent is told to ask again, and Modal goes on building
- Tried on 2027-01-02 in both kinds: TCP, UDP, ICMP and name lookups got nowhere, and none of Modal's files that a worker's program can read had the worker's key or a token
