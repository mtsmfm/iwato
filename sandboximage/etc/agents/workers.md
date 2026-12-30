# Workers: renting a bigger machine

For work that needs more CPU, memory or GPU than this sandbox has. The owner gives a sandbox a budget; within it, renting needs no approval. Renting costs the owner money: rent what the work needs, and return it as soon as it is done.

`http://policy.local`:

- `GET /v1/workers`: the budget left, the limits, the images and your workers. `no_budget`: ask the owner to set one in Iwato (the sandbox's Resources)
- `POST /v1/workers`: rents the cheapest machine that fits. The budget must cover half an hour more than `hours`; what is not used comes back. `hours` and `reason` are needed; the rest is optional: `cpus`, `memory_gib`, `disk_gib` (at least 20), `gpus`, `gpu_memory_gib` (of each), `gpu_model` (a part of its name), `image`, `interruptible` (cheaper, but it may be taken away at any time)
- `GET /v1/workers/NAME?wait=300`: answers once it is no longer `preparing`, which takes some minutes
- `POST /v1/workers/NAME/extend` with `{"hours": 1}`
- `DELETE /v1/workers/NAME`: returns it. Its files are lost

```sh
curl -sS http://policy.local/v1/workers -d '{"cpus": 16, "memory_gib": 32, "hours": 2, "reason": "Build the release"}'
rsync -a src/ worker-1.iwato.internal:src/
ssh worker-1.iwato.internal 'cd src && make -j16'
```

- `ssh`, `scp` and `rsync` to `NAME.iwato.internal` need no key and no rule
- **A worker has no internet**, only its loopback: nothing can be downloaded or installed there, and UDP does not work. Download here and copy it over (`pip download`, then `pip install --no-index --find-links`). Besides its image it has build-essential, git, python3 (with venv), rsync and tmux. You are not root
- Workers are x86-64 with Ubuntu 24.04
- Connections can break: run long work under `tmux`, and copy results back as you go. A worker ends with its rental, or when Iwato's network part has not reached it for 30 minutes
- Whoever owns the machine can read what you copy to it: no credentials, and nothing the owner would not want read
