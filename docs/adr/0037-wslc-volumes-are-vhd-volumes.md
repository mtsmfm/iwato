# 0037. Volumes on WSLc are VHD volumes of their own

- Status: Accepted
- Date: 2026-12-19

## Context

- WSLc's default volume driver, `guest`, is Docker's `local` driver inside the session's VM: every home lives in the session's `storage.vhdx`, a dynamic, not sparse VHDX that does not shrink when a volume is deleted, and still holds the deleted data until compacted (`docs/user/settings.md`)
- WSLc's `vhd` driver makes one dynamic VHDX per volume, `volumes\<name>.vhdx` in the session's folder, formatted ext4 and deleted with the volume (microsoft/WSL `src/windows/wslcsession/WSLCVhdVolume.cpp`). `SizeBytes` is required and cannot be raised later; the folder cannot be chosen per volume. Its root is owned by root, which the driver already hands to the sandbox user (`internal/openshell/wslc/volumeowner.go`), and it is empty, so Docker still copies the image's home into a new one
- Alternatives: a size per sandbox (a cap set too small cannot be raised, which traps the owner); a smaller fixed cap (ext4's metadata, spread over the VHDX's 1 MiB blocks, grows with the cap: about 150 MiB for 256 GiB against 540 MiB for 1 TiB, estimated with `mkfs.ext4` on a sparse file, but a home of models or caches may outgrow it)

## Decision

On WSLc, Iwato creates the sandboxes' volumes (the homes, and the paths outside the home of older sandboxes) with `--driver vhd --opt SizeBytes=` 1 TiB (`vhdVolumeBytes` in `engine.go`), dynamic. Existing `guest` volumes stay as they are and are still accepted; nothing is migrated. The gateway's state volume stays `guest`. Docker engines are unchanged.

## Consequences

- Deleting a home deletes its VHDX: the space returns to Windows and no data stays in the session's VHDX
- Each home's VHDX starts at roughly 0.5 GiB (estimated, not measured on Windows) and does not shrink while the volume exists (sparse VHD volumes: microsoft/WSL#41742, WSL 3.1). ext4 reserves 5 % for root, so the sandbox user can fill about 973 GiB
- The session attaches every VHD volume when its VM starts, stopped sandboxes' too: many homes slow the start, and a VHDX that cannot be opened makes only its sandbox fail to start. A VM takes at most 254 disks (`MAX_VHD_COUNT`, the session's own included): past about 250 VHD volumes, the rest cannot be attached
- A volume's registration (its VHDX path) is in the session's Docker labels: if the session's VHDX is lost, the VHDX files remain but WSLc cannot take them back
