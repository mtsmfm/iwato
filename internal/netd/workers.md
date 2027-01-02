# Workers: renting a bigger machine

For work that needs more CPU, memory or GPU than this sandbox has. The owner gives a sandbox a budget for each source; within it, renting needs no approval. Renting costs the owner money: rent what the work needs, and return it as soon as it is done.

`http://policy.local`:

- `GET /v1/workers`: the budget left at each source (what is left at one cannot be used at another; a source not named there is not rented from), the limits, the images and your workers. `no_budget`: ask the owner to set one in Iwato (the sandbox's Resources)
- `POST /v1/workers/offers`: what could be rented, at no cost; at most 40, so narrow it down with the conditions below. `hours` is needed; the rest is as for renting. Weigh price against processor, memory, country, `reliability` and `hours_offered`, and rent the one you choose by its `offer`. A GPU shows only when you ask for one (`"gpus": 1`); without, leave the GPU fields out (`"gpus": 0` is the same), and the machine may still be one with a GPU, when that is the cheapest. `advertised_…_mbps` is the host's own claim and can be far off
- `POST /v1/workers`: rents the cheapest machine that fits, or with `offer` one that was listed in the last 10 minutes (then only `image`, `hours` and `reason` go with it). The budget must cover half an hour more than `hours`; what is not used comes back. `hours` and `reason` are needed; the rest is optional: `cpus`, `memory_gib`, `disk_gib` (at least 20), `gpus`, `gpu_memory_gib` (of each), `gpu_model` (a part of its name), `image`, `interruptible` (cheaper, but it may be taken away at any time), `countries` and `not_countries` (`["JP"]`; a machine whose country is not known is left out), `tiers` (only these, below), `max_hourly_cost` (dollars), `traffic_gb` and `max_traffic_cost_per_gb` (below), `source`
- `GET /v1/workers/NAME?wait=300`: answers once it is no longer `preparing`, which takes some minutes. `round_trip_ms` and `upload_mb_per_s` were measured from here when it was first reached: hosts differ a hundredfold. Before copying much, return a slow one and rent in another country; no `upload_mb_per_s` means too slow to measure. `breaks` and `last_break` tell of connections that broke. One that ended by itself is under `ended` in `GET /v1/workers` for an hour, with why
- `POST /v1/workers/NAME/extend` with `{"hours": 1}`, `{"traffic_gb": 10}` or both
- `DELETE /v1/workers/NAME`: returns it. Its files are lost

```sh
curl -sS http://policy.local/v1/workers -d '{"cpus": 16, "memory_gib": 32, "hours": 2, "reason": "Build the release"}'
rsync -a src/ worker-1.iwato.internal:src/
ssh worker-1.iwato.internal 'cd src && make -j16'
```

- `ssh`, `scp` and `rsync` to `NAME.iwato.internal` need no key and no rule
- At Modal a worker is ready in seconds, and its CPUs are dear: good for short work. Its GPUs show only with `"interruptible": true`. It lives at most 24 hours, which `extend` cannot move, and `try_again` while an image is used the first time means what it says
- **A worker has no internet**, only its loopback: nothing can be downloaded or installed there, and UDP does not work. Download here and copy it over (`pip download`, then `pip install --no-index --find-links`). Besides its image it has build-essential, git, python3 (with venv), rsync, tmux, jq, bc, zstd and pigz. You are not root
- Choose rather than take the cheapest when you copy gigabytes (a near country), when the work's licence or data leaves out countries, or when the GPU matters
- Many hosts charge for each GB copied, either way. `traffic_gb` is how much you will copy in all: then their offers show too, `expected_cost` (which the list is ordered by) is for the hours and the traffic, and both are reserved. At that amount the connections end and new ones are refused (`traffic_used_up`, `traffic_used_gb` tells how far it is); `extend` with more goes on. Without it only hosts that ask at most $0.005 a GB show, which most data centers do not
- Workers are x86-64 with Ubuntu 24.04
- `cpus` are threads, and says nothing of their speed: look at `cpu_model`. No AVX2 in Xeons up to "v2" (E5-2650 v2) and in AMD's before Zen (Opteron, FX): programs built for it end with "Illegal instruction". Check with `grep -c avx2 /proc/cpuinfo` before copying much
- One connection carries at most some 10 MB/s to a machine 180 ms away, and small files less. Pack and compress first, then copy gigabytes over 4 to 8 connections at once, both ways; when one of them is slow, only its part is late:

  ```sh
  tar -I 'zstd -T0' -cf data.tzst data && split -n 8 data.tzst part. && rm data.tzst
  ls part.* | xargs -P8 -I{} rsync --partial {} worker-1.iwato.internal:
  ssh worker-1.iwato.internal 'cat part.* | tar -I zstd -xf - && rm part.*'
  ```
- Connections can break: run long work under `tmux`, and copy results back as you go. A worker ends with its rental, or when Iwato's network part has not reached it for 30 minutes
- Whoever runs the machine can read what you copy to it: no credentials, and nothing the owner would not want read
- `tier` in an answer is the source's own class of the machine; `"tiers": ["runpod/secure"]` rents only from those named. None promises that nobody can look: put unpublished data on a worker only when the owner has said that it may go to that tier
  - `runpod/secure`: partners' data centers (Tier 3 or 4) with certificates such as SOC 2 and ISO 27001. RunPod's terms forbid hosts to look into pods (https://docs.runpod.io/references/security-and-compliance)
  - `modal/vm`, `modal/gvisor`: Modal's own service (SOC 2), which runs on the machines of several clouds; `vm` has CPUs only, GPUs are in `gvisor`
  - `runpod/community`: single providers RunPod has vetted; no certificates are named
  - `vast/datacenter`: companies Vast.ai has vetted, in certified data centers; its pages differ on which certificate is needed (https://docs.vast.ai/guides/reference/faq/security)
  - `vast/verified`: anyone's machine that passed automatic checks of its reliability and speed, not of who runs it
