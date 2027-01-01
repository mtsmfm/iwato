# 0053. Rented workers within a budget

- Status: Accepted; hiding the source and the regions from the agent superseded by 0055, refusing machines with a listener on the loopback by 0059, one amount for all sources by 0060
- Date: 2026-12-29

## Context

A sandbox sometimes needs more CPU, memory or GPU than the owner's machine has. Today the agent can only be given a cloud provider's API key and each request approved by hand:

- Code on the rented machine has open internet access, so the sandbox's network policy no longer limits where data goes ([iwato-modal.yaml](../../profiles/iwato-modal.yaml)).
- Every rental and every address needs an approval, most often with spot instances, which come and go.
- Nothing returns a machine the agent forgot, and nothing limits the cost.

What the owner wants to decide is how much may be spent and where data may go, not each address. [ADR 0052](0052-native-sandbox-runtime.md) reserves `*.iwato.internal` for burst workers and sets their boundary. This ADR adds the budget and how a worker is used.

## Decision

The agent, its conversation, the credentials and the home stay in the sandbox. Iwato rents **workers** for heavy work and gives the sandbox a connection to them.

### Budget

- The owner sets, per sandbox: an amount, how many workers at once, the longest rental, and the network level (below). Within them, renting needs no approval. Anything beyond them is a proposal. The amount is a total: when it is spent, the owner adds to it.
- **The cost is reserved before renting**: the highest price for the whole rental, disk included, and for the 30 minutes a machine may take to end itself after it. So a short rental is not cheaper in the book than in fact. What was not used goes back when the provider confirms the deletion. Extending reserves again.
- The reservation is saved before the provider is called, with an id that makes the call repeatable. A rental whose outcome is unknown keeps its reservation until it is found or known not to exist.
- Iwato's amount is an estimate (traffic, taxes and rounding differ): the docs recommend a limit at the provider as well.

### Where workers come from

- The owner registers the sources in Iwato's settings (machines of their own, cloud accounts). Only Iwato uses their credentials.
- **The agent does not need to know the source.** It asks through `http://policy.local` for what the work needs: CPUs, memory, disk, architecture, GPU memory or model, how long, whether it can be interrupted, and why. Iwato chooses the cheapest source that fits, the owner's own machines first.
- The answer is the same for every source: the worker's name, what it has, its end, its cost and what is left of the budget. So are the states (preparing, ready, interrupted, ended) and the errors (nothing fits, over the budget). Regions, instance types and a source's own errors are shown to the owner only.
- **A worker starts from an official image** (Ubuntu, PyTorch, NVIDIA's CUDA), which the agent picks by a short name. Iwato publishes none of its own. The start command installs a few tools (compilers, git, Python, rsync, tmux), since nothing can be installed later, then waits on the worker's port for `iwato-init`: Iwato sends it after a greeting made for this rental, the machine takes only the bytes whose hash is in its command, and becomes it. The user, the paths and the tools are the same with every image.
- The images' programs run as root with the network open until then. So Iwato has the list, each by its digest; an agent cannot name another image or add packages.
- Adding or changing a source changes nothing for the agent.

### Network

- The agent's programs run as an ordinary user, with limits that everything they start inherits and nothing takes off. Iwato's own program there runs as another user, without root's rights either: its port is public. `iwato-netd` runs beside it when the level allows downloads.
- The cheap offers (RunPod's pods, most of Vast.ai's) are containers, connected to the internet from the start and without the rights to make a network namespace. Two kinds of isolation, chosen by what the machine allows, with the same result:
  1. **No network** (`--network none`), where Iwato can start containers: the owner's machines and VMs.
  2. **Sockets bound to loopback**, inside a rented container: a seccomp filter hands every creation of an IPv4 or IPv6 socket to Iwato's program, which makes a TCP one, binds it to the device `lo` and puts it in the program's place (`SECCOMP_IOCTL_NOTIF_ADDFD`). The kernel refuses to take the binding off without `CAP_NET_RAW`. Only the numbers given to `socket` are looked at, never the program's memory, so there is no race, and connecting, polling and options work as usual. UDP is refused: `IP_PKTINFO` gets around the binding. So are the other families but Unix sockets, io_uring and other ABIs. A machine where something else listens on the container's loopback, as Docker's name server does on a user-defined network, is not used: it could pass on what it gets. The filter needs Linux 5.14; Vast.ai is asked for hosts with Ubuntu 22.04 or later.
- Tried in Docker's default container on Linux 6.8 and 7.0 with a capture outside: no packet of the program's left it, and nothing outside reached its servers. Each rented container is tested the same way before it is used; one that fails is returned, and a weaker way is never taken.
- Levels:
  1. **None** (default): only the connection to its sandbox.
  2. **Public downloads**: destinations the owner chose among those the sandbox's policy allows, straight from the VM, without credentials.
- Widening the level is always the owner's decision, whatever is left of the budget.
- A worker gets no provider credential, refresh token or CA key. Requests that need a credential are made from the sandbox. The machine has no cloud role, and the agent's programs cannot reach a metadata service.

### Use

- A worker has a name, `worker-1.iwato.internal`. `ssh`, `scp` and `rsync` to it work without a key in the sandbox and without a rule. SSH to the internet stays closed.
- **`iwato-netd` relays the connection**: the sandbox's `iwato-netd` recognises the name and sends the bytes through an encrypted, mutually authenticated tunnel to Iwato's program on the worker, which hands them to an SSH server that runs as the agent's user (`internal/termd`). Only the sandbox that rented the worker can open it, and the agent does not see the machine's address.
- The owner's `iwato-netd` opens the tunnel: one TCP connection to the address and port the provider publishes, TLS with a key on each side made for this rental, and every SSH connection inside it (`internal/mux`). Nothing is opened on the owner's side, and a scan of the port meets TLS that wants the owner's key, not SSH. A machine without a public TCP port is not rented.
- The worker's key goes through the provider's API, so the provider and the operator can read it: they can read the worker anyway, and the key is of no use for another one. The agent's programs do not get it.
- When the tunnel breaks it is opened again, but its SSH connections end: long work runs under `tmux` or `nohup`.
- Not chosen: the worker as a node of the owner's tailnet (a rented machine would be in the owner's network).
- The relay does not depend on `iwato.exe`: connections go on while it is closed. It neither inspects nor records what goes through.
- Files are copied by the agent, in both directions. This replaces ADR 0052's manifests and quarantined output directories. Results land in the sandbox, which is already the boundary for code that is not trusted.
- When a spot instance is taken away, Iwato may rent another under the same name within the budget. Its files are gone: saving progress is the agent's work, and the agent is told that the worker is new.

### Return

- A worker is returned when the agent says so, when it is idle, at the end of the rental, or when its sandbox is deleted.
- The machine also ends without Iwato. The owner's `iwato-netd` (not `iwato.exe`) renews a **lease** over the tunnel every 30 seconds: 30 minutes, or less when the rental ends sooner. When it is over, Iwato's program on the machine ends it in the way its source has: by exiting, where the provider deletes a machine whose program ended (RunPod's `terminateOnExit`, with `stopAt` in case the program hangs), or with a key that can only delete that machine (Vast.ai's per-instance key, never given to the agent's programs), or by a shutdown that deletes (EC2). A stopped machine whose disk is still billed is deleted at the next start of Iwato. A source without such a way is not supported. For an owner's machine that sleeps, a choice of the end of the rental only can come later.
- At start Iwato compares its records with the provider's list, by tag, and returns what is left over.

### Order

The lowest price decides, so containers come first.

1. The worker itself, without a provider: SSH, the isolation, the tunnel, the names.
2. RunPod and Vast.ai (interruptible offers included), with the budget.
3. The owner's Linux machines, and VMs (EC2 spot and others) where they are cheaper, for work without a GPU above all.

## Consequences

- One approval covers many rentals, and approvals are about money and destinations.
- This replaces ADR 0052's limit of workers to VMs with Docker.
- UDP does not work on a worker, not even inside it, and name lookups only know `localhost`.
- The isolation holds against the agent's programs, not against the machine's operator.
- **The machine's operator can read what is sent to it, and could change the results.** Neither the budget nor the network level protects against that: the page says so where the budget is set.
- With public downloads, an allowed destination that also takes uploads can receive data, as in the sandbox itself.
- The owner's connection carries what is copied between the sandbox and the worker.
- Pay-per-use APIs (OpenRouter, fal, serverless GPUs) are not covered: they need the cost of each request.
