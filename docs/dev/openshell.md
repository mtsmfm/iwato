# OpenShell behaviour Iwato relies on

Upstream OpenShell behaviour (v0.1.5; some findings date from v0.1.2) that Iwato depends on or works around, and upstream bugs that are still open. Feature-specific findings live with the feature: SFTP and the policy's `read_only` in `files.md`, credentials and uninspected rules in `providers.md`, GPUs in `gpu.md`. `docs/dev/upstream/` holds the patch and the scripts referred to here. Re-check these when upgrading OpenShell.

## HOME and the image's ENV

Checked with the official Docker driver on 2026-10-07 (v0.1.2; `VERSION=X.Y.Z bash docs/dev/upstream/env-check-docker.sh` re-checks it):

- HOME is the working directory (`/sandbox`), whatever the image's `ENV HOME` says. Only `--env HOME=...` at creation takes effect. Iwato therefore sets `HOME=/home/dev` in the creation environment (`sandboxEnv`)
- The image's ENV stays in the main process but is gone in an exec. Anything a terminal needs from the image goes through shell startup files instead (`/etc/profile.d`, `/etc/bash.bashrc`; e.g. the GPU environment in `gpu.md` and `~/.config/iwato/env` in `providers.md`)
- An exec's `--workdir` changes only PWD

## The Policy Advisor guide does not reach the workload (NVIDIA/OpenShell#3698, closed by the stale bot)

The supervisor means to install the guide (`/etc/openshell/skills`, and `/AGENTS.md` when the image has none) but writes it into its own container. Checked on 2026-10-07 with the Docker driver (WSL, Docker 29.2.1): none of the three files arrive, neither for a sandbox created after enabling `agent_policy_proposals_enabled` nor for one where it is enabled while running. v0.1.4 behaves the same. The image carries the guide instead (ADR 0005); the WSLc driver copied it into the workloads it created before that (`internal/openshell/wslc/README.md`).

#3698 was closed without a fix for inactivity (2026-10-24); not re-checked since v0.1.4. To re-check on a new version: `VERSION=X.Y.Z bash docs/dev/upstream/skill-check-docker.sh` on any Linux with Docker (WSL with Docker Desktop works). Once upstream fixes it, images that follow the convention could drop their copy.

## openshell-sandbox does not exit on SIGTERM as PID 1 (NVIDIA/OpenShell#4635 closed; the cause is #5329, open)

`openshell-sandbox` (0.1.2 through v0.1.5), running as the container's PID 1, answers SIGTERM by logging `Sandbox boundary received termination signal` and SIGKILLing the workload, but then does not exit. The stop timeout runs out and the container is killed (exit 137). This is OpenShell's behaviour, not WSLc's: the official Docker driver hangs the same way when the workload container is stopped directly (`docker stop -t 10`: 7 of 8 runs hit the timeout on 2026-10-07; `bash docs/dev/upstream/sigterm-repro-docker.sh [RUNS]` reproduces it). When it is not PID 1 it stops within 0.1 s with exit 0.

Cause (found 2026-10-07 with an instrumented v0.1.2 sandbox): a deadlock. The supervisor waits for the main process with a `Wait` request; the sandbox serves it on a blocking task (`serve_one` → `dispatch` → `ManagedProcess::wait`) that waits on a std Condvar, which an async task on the runtime (`spawned.wait()` in `ManagedProcess::spawn`) notifies. On SIGTERM the sandbox kills the main process and drops the runtime at once; the drop first cancels the async tasks (so the notification never comes) and then waits for the blocking pool (`BlockingPool::shutdown`). The stacks of a hung sandbox match this. Why only as PID 1 is a guess: the exit wait then sees every process in the namespace, so the notification misses the drop. v0.1.4 through v0.1.6 have the same shape (`BoundaryRuntime::shutdown` only calls `deactivate`).

Since v0.1.9 the sandbox gives up 2 s after SIGTERM (NVIDIA/OpenShell#5279, #5342), so a stop no longer waits for the runtime's kill timeout; the lost wake-up itself is #5329. Proposed fix: `docs/dev/upstream/openshell-sandbox-shutdown-wait.patch` (still applies to v0.1.9): in `BoundaryRuntime::shutdown`, record "boundary terminated" as the exit unless one is known and wake the Condvar. On WSLc the patched sandbox stopped 0.1 s after SIGTERM (60 s timeout before), and the e2e passes with it.

How Iwato avoids it, as the Docker driver does: the WSLc driver stops the supervisor first (`stop --time 5`, then remove), so the supervisor ends the workload through the sandbox and no `Wait` is left when the workload container gets its SIGTERM (`stop --time 2`). Measured on WSLc: 0.61 s, exit 1 (`received SIGTERM before supervisor confirmation`), three out of three; the official `openshell sandbox stop` takes about 0.5 s with the same exit. The short 2 s grace (`stopTimeoutSec` in `driver.go`) stays for when the workload container is stopped directly (e.g. the host shuts down).

## Unchanged setuid/setgid calls are refused (ai-openshell/openshell#4102, open)

The workload's seccomp filter (`crates/openshell-sandbox/src/linux/child_seccomp.rs`) refuses the whole `setuid` family with EPERM, even when the id does not change. Ubuntu 24.04's GNU Make 4.3 starts recipes with `posix_spawn(POSIX_SPAWN_RESETIDS)`, whose child calls `seteuid(getuid())` and `setegid(getgid())` (raw syscalls, which `libiwato-noid.so` cannot catch), so every recipe fails with `make: CMD: Operation not permitted` (native gems and wheels too); `python3 -c 'import os; os.posix_spawn("/bin/true", ["true"], os.environ, resetids=True)'` shows it in one line. The image replaces it with GNU Make 4.4.1 (`/usr/bin/make`, diverted with `dpkg-divert`; cmake runs `/usr/bin/gmake`, a link to it), which does not reset the ids. Xvfb hits the same filter (`gpu.md`). The fix is #4104 (open on 2026-12-01); once it is released, both workarounds can go.

## Listening sockets outlive their process (NVIDIA/OpenShell#4331, fixed in v0.1.4)

Up to v0.1.2 the network broker (the supervisor, PID 1) kept its own duplicate of every socket it created for a sandbox process while Created / Bound / Listening (`crates/openshell-isolation-interface/src/linux/socket_registry.rs`). After the listening process exited, the socket stayed in LISTEN in `/proc/net/tcp`, held only by PID 1, and still accepted connections until OpenShell's sweep ran. The sweep runs when a sandbox process's bind fails with EADDRINUSE (`bind_socket` → `collect_closed_socket_entries` in `crates/openshell-sandbox/src/network_broker.rs`) and treats a socket as live when some sandbox process (other than the broker) has its inode in `/proc/*/fd`.

v0.1.4 releases the broker's duplicates after listen (NVIDIA/OpenShell#4444). Sandboxes created before v0.1.4 keep the supervisor image and `openshell-sandbox` they were created with (both drivers pin them at creation) until recreated, so Iwato's ingress still triggers the sweep before reading `/proc/net/tcp`: it binds the supervisor's DNS relay 127.0.0.53:53, which always fails with EADDRINUSE (`ingress.ListenScript`, [ingress.md](ingress.md)). On v0.1.4 that is one harmless failed bind. Reading `/proc/*/fd` from Iwato's exec does not work instead: an OpenShell exec cannot read `/proc/PID/fd` of processes started in other sessions (such as the main terminal), so every port looked ownerless.

## Sandboxes created before v0.1.5

v0.1.5 renames the bootstrap's and descriptor's `outer_fence` to `provisioning_evidence` (both refuse unknown fields), changes the frames between `openshell-sandbox` and the supervisor to protobuf, and gives every start a new runtime generation. The WSLc driver pins both runtimes per sandbox and keeps the key the sandbox was created with, rebinding it to each new generation. Upstream's Docker driver (Iwato's gateway on macOS and Linux) reads the stored bootstrap as the new type and starts the current supervisor image, so a Docker sandbox created before v0.1.5 cannot start again until it is recreated (its home volume stays; read from the source, not tried).

## Which runtime images a sandbox runs

Upstream's Docker driver starts every supervisor from the gateway's current `supervisor_image` (`spawn_docker_control_process`; a new gateway removes the old supervisors at startup) and stages its current `openshell-sandbox` into a stopped workload on each start, so a restart is enough. The WSLc driver keeps both per sandbox until it is recreated: the supervisor image's ID is in the sandbox's state (`supervisor-image`, used on every start) and `openshell-sandbox` is copied into the workload only at creation (`stageWorkload`; `rotate` does not restage it). So with a new supervisor image (an OpenShell update, or a gateway image that carries a patched supervisor) existing WSLc sandboxes keep the old one. The state also records the sandbox runtime image's ID (`sandbox-image`); `openshell_runtime.go` compares both with the IDs of the driver's current refs and the card shows **Recreate to update**. Refreshing them on a stopped sandbox's start would be possible (restage the binary, rewrite `supervisor-image`), but only when the stored bootstrap and descriptor are in the new version's format, so the driver does not.

## The patched supervisor: HTTP/2 for opted-in endpoints (NVIDIA/OpenShell#2426)

Upstream's L7 proxy offers only `http/1.1` in ALPN, so gRPC clients (Modal) cannot use an inspected, credentialed endpoint. Iwato builds `openshell-supervisor` from v0.1.14's source plus `internal/openshell/gateway/openshell.patch` (ADR 0021). The patch offers `h2` only to the `host:port` destinations listed in `OPENSHELL_HTTP2_ENDPOINTS` when the supervisor is built (the gateway's Dockerfile: `iwato-modal`'s endpoints; a host may be a pattern as in policy endpoints, so `input-plane.*.modal.com` covers the function calls' hosts the server names per region), and only when every endpoint of the route is inspected REST without SigV4 or body rewriting, the tunnel carries credentials and no middleware applies. Every other destination keeps `http/1.1` only, as upstream. Each h2 stream goes through the same admission as an HTTP/1 request (policy, placeholder rewriting in headers, path and query); a denied stream gets 403 and a `:path` that is not origin-form 400, without affecting the others; a placeholder in a request body or trailer resets the stream.

The list is a build setting, not a profile or policy field, because the gateway is the unpatched release and drops fields it does not know.

The patch also routes by method on a path a WebSocket endpoint shares with another endpoint (ADR 0042, ai-openshell/openshell#6787): a WebSocket endpoint takes only `GET` and `WEBSOCKET_TEXT`, and any other request goes to the most specific matching endpoint of another protocol, in the relay, the forward proxy and `sandbox-policy.rego` (`selected_l7_protocol` takes the method). The Codex provider's WebSocket endpoint relies on it: without it, codex's `POST` fallback on `/backend-api/codex/responses` is refused.

The patch also raises the supervisor's gRPC receive limit from tonic's 4 MiB to 64 MiB: the sandbox-local policy API looks a proposal up by listing all draft chunks, and the gateway keeps decided ones, so a sandbox with many past proposals failed with `gateway_lookup_failed` (`decoded message length too large`).

The patch is the diff of the `iwato/vX.Y.Z` branch of Iwato's fork (github.com/mtsmfm/openshell) from the release (`git diff vX.Y.Z BRANCH_COMMIT`), and the branch is rebased, and re-checked, on each OpenShell bump. For v0.1.14 it is `iwato/v0.1.14` (`bad154a8`): `iwato/v0.1.13`'s commits rebased onto v0.1.14 with no code changes. The patch no longer keeps relays open across policy reloads: since v0.1.11 upstream does that itself (#5361; a connection is re-checked against the new policy and closed only when its rules, middleware or credentials changed).

## The Docker driver is v0.1.12's (ai-openshell/openshell#6705)

Since v0.1.13 the release publishes no compute drivers: they moved to ai-openshell/desktop, which has published none yet (#5200, #6042). The gateway image keeps v0.1.12's `openshell-driver-docker` under the v0.1.14 gateway, as upstream suggests in the meantime (#6705; unsupported, upstream asks to upgrade both together). Between v0.1.12 and v0.1.14 the compute driver and launch protos only gained fields and lost the experimental `ComputeDriverAppEndpoints`, and the crates that write the bootstrap did not change. Replace it with desktop's driver once one is published.

