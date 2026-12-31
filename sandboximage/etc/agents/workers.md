# Workers: renting a bigger machine

For work that needs more CPU, memory or GPU than this sandbox has. The owner gives a sandbox a budget; within it, renting needs no approval. Renting costs the owner money: rent what the work needs, and return it as soon as it is done.

`http://policy.local`:

- `GET /v1/workers`: the budget left, the limits, the images and your workers. `no_budget`: ask the owner to set one in Iwato (the sandbox's Resources)
- `POST /v1/workers/offers`: what could be rented, at no cost; at most 40, so narrow it down with the conditions below. `hours` is needed; the rest is as for renting. Weigh price against processor, memory, country, `reliability` and `hours_offered`, and rent the one you choose by its `offer`. A GPU shows only when you ask for one (`"gpus": 1`). `advertised_…_mbps` is the host's own claim and can be far off
- `POST /v1/workers`: rents the cheapest machine that fits, or with `offer` one that was listed in the last 10 minutes (then only `image`, `hours` and `reason` go with it). The budget must cover half an hour more than `hours`; what is not used comes back. `hours` and `reason` are needed; the rest is optional: `cpus`, `memory_gib`, `disk_gib` (at least 20), `gpus`, `gpu_memory_gib` (of each), `gpu_model` (a part of its name), `image`, `interruptible` (cheaper, but it may be taken away at any time), `countries` and `not_countries` (`["JP"]`; a machine whose country is not known is left out), `max_hourly_cost` (dollars), `source`
- `GET /v1/workers/NAME?wait=300`: answers once it is no longer `preparing`, which takes some minutes. `round_trip_ms` and `upload_mb_per_s` were measured from here when it was first reached: hosts differ a hundredfold. Before copying much, return a slow one and rent in another country; no `upload_mb_per_s` means too slow to measure. One that ended by itself is under `ended` in `GET /v1/workers` for an hour, with why
- `POST /v1/workers/NAME/extend` with `{"hours": 1}`
- `DELETE /v1/workers/NAME`: returns it. Its files are lost

```sh
curl -sS http://policy.local/v1/workers -d '{"cpus": 16, "memory_gib": 32, "hours": 2, "reason": "Build the release"}'
rsync -a src/ worker-1.iwato.internal:src/
ssh worker-1.iwato.internal 'cd src && make -j16'
```

- `ssh`, `scp` and `rsync` to `NAME.iwato.internal` need no key and no rule
- **A worker has no internet**, only its loopback: nothing can be downloaded or installed there, and UDP does not work. Download here and copy it over (`pip download`, then `pip install --no-index --find-links`). Besides its image it has build-essential, git, python3 (with venv), rsync and tmux. You are not root
- Choose rather than take the cheapest when you copy gigabytes (a near country), when the work's licence or data leaves out countries, or when the GPU matters
- Workers are x86-64 with Ubuntu 24.04
- One connection sends at most some 10 MB/s to a machine 180 ms away, less for small files: copy gigabytes over 4 to 8 at once (`xargs -P8`, a large file in parts)
- Connections can break: run long work under `tmux`, and copy results back as you go. A worker ends with its rental, or when Iwato's network part has not reached it for 30 minutes
- Whoever owns the machine can read what you copy to it: no credentials, and nothing the owner would not want read
