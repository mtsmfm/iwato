# 0032. Files from /, not only the home

- Status: Accepted
- Date: 2026-11-29
- Supersedes: the SFTP root of [ADR 0012](0012-iwato-entrypoint-in-the-image.md) (`-root /home/dev`) and of [ADR 0005](0005-sandbox-image-convention.md) ("It is rooted at the home")

## Context

- The daemon's SFTP server (`iwato-entrypoint sftp -root /home/dev`, [ADR 0012](0012-iwato-entrypoint-in-the-image.md)) kept the files tab, the editor and image paste to the home: the range OpenShell's SFTP had shown before ([ADR 0005](0005-sandbox-image-convention.md)), not a security boundary. The server runs as the sandbox user, so it reaches what a terminal reaches
- Agents leave files in `/tmp` and elsewhere, which the owner could not open in the editor or the drive
- Landlock keeps the sandbox user from listing `/` and folders such as `/home` (`os.OpenRoot("/")` fails), while `/home/dev`, `/tmp`, `/usr` and the policy's other paths can be read
- Also considered: one SFTP channel per readable folder, joined in Iwato. No image change, but moves between folders become copies, links across them break, and each folder needs its own channels

## Decision

- `iwato-entrypoint sftp -root / -show PATHS` serves the whole filesystem (`internal/rootsftp`, no `os.Root` for /). A folder it may not list lists the next components of the shown paths under it: Iwato passes the paths its policy lets the sandbox user read (`sandboxPolicy`) and the workspace, so `/` lists `home`, `tmp`, `usr`, … and `/home` lists `dev`. `/` leaves out `/proc`, `/sys` and `/dev`, whose endless or sizeless files make WebDAV clients that read everything hang; they stay reachable by path
- The daemon says so with the capability `sftp-whole`. Iwato uses it when the daemon has it; an older daemon keeps the home. An image without the daemon keeps the drive on OpenShell's workspace, without the editor and image paste (which need absolute paths: OpenShell's SFTP cannot tell its root). The files tab and the editor say what recreating gives
- The WebDAV drive (`/dav/NAME/`) is the same `/`. The editor's API takes and answers absolute paths; the page shows the home as `~`
- Only the home is changed, from the drive and the editor: the rest is read-only (judged with links followed), as are the home itself and the folders above it. `/tmp` is for looking at what agents left; deleting or moving there (a folder that holds the daemon's socket, moves across filesystems) would need guards of its own

## Consequences

- A drive mounted before shows `/`: the home is at `home/dev` in it
- Existing sandboxes get `/` once recreated (the daemon is in the image)
- A leaked app password reaches what the home already gave: the home's files already let it run code as the sandbox user (`~/.bashrc`), and the sandbox holds no real credentials
- Files saved outside the home are lost when the sandbox is recreated (ADR 0005): the user docs say so
