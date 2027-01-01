# 0059. Workers beside Docker's name server

- Status: Accepted
- Date: 2027-01-01

## Context

[ADR 0053](0053-budgeted-workers.md) uses no rented container where something else listens on the loopback: a worker's programs reach the loopback, and a listener there could pass on what it gets. Docker's name server does, at `127.0.0.11` in every container on a network of its user's. At RunPod every machine tried has it (CPU and GPU, both clouds), so none became a worker.

A filter on each socket (`SO_ATTACH_FILTER`, locked) would know the address, but recent kernels want `CAP_NET_ADMIN` for it on TCP, which a rented container does not have.

## Decision

- Where something listens, a worker's programs are kept from its port with **Landlock**, which everything they start inherits and nothing takes off, and with Docker's name server from port 53 too, which the engine redirects to it
- Landlock as first released for TCP does not see a connection made by sending (`MSG_FASTOPEN`): the seccomp filter refuses that flag, on every worker
- The filter also refuses the socket option `TCP_ULP`, on every worker: where a host has SMC loaded, Linux 5.17 and later let a program swap its socket for one bound to no device, which neither Landlock nor the binding holds. Kernel TLS is lost with it
- The check at the start stays: a listener, or port 53 there, that still answers a worker's program ends the worker. So does a machine without Landlock for TCP (Linux 6.7)
- Where nothing listens, nothing changes: Linux 5.14 is enough

## Consequences

- RunPod can be used: its machines had Linux 6.8 with Landlock on 2027-01-01
- An engine that restarts under running containers (`live-restore`, off by default) opens its name server on another port, which nothing keeps the programs from: one that looks for it could send data out in DNS queries. Ending the worker when that happens was written and taken out: it leaves a second open, and would also end workers whose programs use `127.0.0.11` themselves
- Landlock knows ports, not addresses: a worker's programs cannot connect to servers of their own on those ports either. The name server's is a random high one
- Tried in Docker on a network of the user's: connecting, both kinds of Fast Open and UDP, over IPv4 and IPv6, all reach the name server without this, and none with it. That was on Linux 6.18; the same tries reached nothing on two machines of RunPod's with Linux 6.8 (CPU and GPU)
