# Network drive (WebDAV over SFTP)

The **Network drive** view opens a sandbox's files from `/` as a network drive in Windows Explorer, the macOS Finder or a WebDAV app on a phone. Iwato serves WebDAV at `/dav/` and translates it to the sandbox's SFTP. Iwato keeps no files of its own.

## How it works

- SFTP: `termd` in the sandbox runs `iwato-init sftp` (`internal/rootsftp`, [ADR 0032](../adr/0032-files-from-the-root.md)) as the sandbox user for each channel, a stream of the sandbox's bridge (`native.Runtime.Files`, `internal/app/native_files.go`), and Iwato a `github.com/pkg/sftp` client over it
- Pool (`internal/dav/pool.go`): per sandbox at most 4 SFTP channels. The server handles a channel's requests in order, so a request takes an idle channel or opens another. Channels close after 5 minutes unused, on start, stop and delete (`endOp`), and when a credential is revoked. A broken channel is reopened
- Stalled channels: pkg/sftp requests have no timeout, so a request the server never answers waits forever, and so do the requests behind it on that channel; new requests keep piling onto it, so it never goes idle and never closes. The pool therefore counts the request and response packets of each channel (SFTP v3 answers every request once), and when requests are waiting and nothing has come from the server for 1 minute (`Pool.Stall`), it closes the whole connection. The waiting requests fail and the next one reconnects. Time spent writing a GET to a slow HTTP client does not count (no SFTP request is outstanding then). The log gets one line such as `files: NAME: SFTP channel N of M stalled: K requests unanswered, nothing from the server for 1m0s; in use by stat a.txt (1m5s), get b.png (2m3s); closing the connection`
- Opening a channel (SSH session, subsystem, SFTP version exchange) may take 30 seconds (`Pool.OpenTimeout`). After that Iwato logs `files: NAME: opening an SFTP channel took over 30s; closing the connection`, treats the connection as broken and reconnects once. No lock is held while opening, so other requests continue on the open channels
- WebDAV (`internal/dav/fs.go`, `golang.org/x/net/webdav`):
  - PUT writes to a sibling `.NAME.iwato-XXXXXXXXXXXX` and replaces the file only once the body is complete (an interrupted upload removes the temporary file and leaves the original alone). Up to 64 writes are in flight (`unsized`): pkg/sftp otherwise waits for each 32 KiB write of a body of unknown length, about 8 MB/s at a 4 ms round trip. SFTP v3's rename does not overwrite, so the original is first moved to `.NAME.iwato-old-…`, the new file put in place, and the old one removed (or restored on failure). Temporary files are hidden from listings
  - Listings (PROPFIND) take the Content-Type from the extension (no file is opened). Stat results are cached within a request, so a Depth 1 listing is one stat and one readdir
  - GET supports Range (`http.ServeContent`). Reads use a 1 MiB buffer and pkg/sftp's concurrent reads
  - LOCK is `webdav.NewMemLS()` (in Iwato only, lost on restart). The Finder mounts read-only when LOCK is unavailable
  - PROPPATCH (Windows' Win32 times and attributes) is kept in memory; only `Win32LastModifiedTime` also sets the file's modification time
  - PROPFIND with `Depth: infinity` is 403 (`propfind-finite-depth`); no Depth means 1
  - Delete does not follow symbolic links (it does not empty a linked directory)
  - The Finder's `._*` and `.DS_Store` are written as ordinary files. To stop them, run `defaults write com.apple.desktopservices DSDontWriteNetworkStores -bool true` on the Mac
- Stopped (also not yet created, or starting): an empty folder with only `停止中です.txt` is shown (so the drive stays mounted), and writes get 503. For 3 seconds after learning that a sandbox is stopped, Iwato does not ask again

## Root: /

- `/` leaves `/proc`, `/sys` and `/dev` out of its listing: Explorer, the Finder and indexers read what they list, and those files never end or have no size. They open by path (in the drive with no content: their size is 0; the files tab reads them)
- Served from `/`, the drive and the files tab change files only in the home (`FilesRoot.area`, `dav.Options.Area`): the rest is read-only, and so are the home itself and the folders above it. A path is judged with the links on the way followed (`dav.InArea`): a link in the home to `/tmp` leads out of it. WebDAV refuses PUT, MKCOL, DELETE and a MOVE's source before anything (403; webdav would remove a replaced destination first), and checks every write again; a change made through a last link (the files tab's save, a time set) is judged where the link leads. A path is converted against the root of the very transport that serves it (`Pool.DoAt`, `Options.CheckRoot`, `ErrRootChanged`): transports tell their root (`dav.WithRoot`). Writes are refused when the sandbox is stopped (503) or the root cannot be told (502, 501 without files). A replacing COPY removes its destination first
- The server opens only files and folders: a named pipe or a device would block its request

## Image paste (`paste.go`)

Pasting or dropping an image into a terminal (on a phone, the **Image** key in the key row) writes it into the sandbox through the same SFTP pool.

- Page (`web/term.js`, `web/app.js`): when the clipboard has text (`text/plain`), only the text is sent (spreadsheet cells come with a picture of themselves). Only when there is no text but a file (a screenshot, a copied image) and for dropped files, the image goes to `POST /api/sandboxes/NAME/paste-image` (body: the image bytes, Content-Type its type; CSRF etc. as for other changes). The returned path is pasted the way terminal pastes are (bracketed paste), followed by a space. The path is escaped with backslashes to be one shell word (as local terminals do on drop; Claude Code reads backslashes, not quotes)
- Accepted: PNG, JPEG, GIF and WebP (both the Content-Type and the content, `http.DetectContentType`; the extension follows the content), up to 20 MB. 409 while stopped
- Location: `.cache/iwato/paste/<UTC time>-<random>.<ext>` under the home (directory 0700, file 0600, owned by the workload's user). Each write removes files beyond the newest 50 and files older than 7 days (never the one just written)

## Authentication and entry (`files.go`)

- URLs: `/dav/` lists the visible sandboxes (read-only); `/dav/<name>/…` is `…` under that sandbox's files root (`/`); `/dav/<token>/<name>/…` is the secret URL for this PC
- `/dav/` branches off before the admin UI's Origin, cookie and CSRF checks (WebDAV clients send neither Origin nor cookies). It keeps the Host check against DNS rebinding (only `127.0.0.1:PORT`, `localhost:PORT` and the `-public-origin` host) and refuses requests from other pages (a different Origin, `Sec-Fetch-Site: cross-site`). Responses carry `Content-Security-Policy: … sandbox` so that a sandbox's HTML cannot act as an Iwato page
- App passwords: Basic authentication. The user name is the ID (`iwato-xxxxxx`), the password 32 random bytes (lowercase base32, 52 characters). They work over the tailnet's HTTPS (the page's node, or tailscale serve) and on this PC's http://127.0.0.1
- Secret URL: `http://127.0.0.1:PORT/dav/<token>/<name>/`. Windows' WebClient by default (`BasicAuthLevel=1`) sends no Basic credentials over plain http, so for Windows without a tailnet address the URL itself is the key (the registry is left alone). It is accepted only from 127.0.0.1 (loopback), with Host `127.0.0.1:PORT` or `localhost:PORT`, and without any proxy header (`X-Forwarded-For`, `X-Forwarded-Host`, `X-Forwarded-Proto`, `Forwarded`, `Tailscale-User-Login`, `Tailscale-Headers-Info`). tailscale serve also connects from 127.0.0.1 but adds `X-Forwarded-For` and the like, which tells them apart
- Both have a scope (one sandbox or all) and a permission (read-write or read-only). Read-only answers 403 to PUT, DELETE, MKCOL, MOVE, COPY, PROPPATCH, LOCK and UNLOCK
- Only SHA-256 hashes are stored (`dav-keys.json` in the config folder, 0600). The value is shown once, right after creation. Revoking takes effect at once and closes open connections. The last use time and user agent are recorded (the file is written at most once a minute)
- Answered without authentication: OPTIONS (`/dav/…` and `/`; Windows asks before authenticating) and PROPFIND of `/dav` from this PC (an empty folder; Windows first checks the first segment, `dav`, as a "share")
- Wrong credentials are refused after 0.5 seconds
- Authenticated requests lift the `http.Server` ReadTimeout (15 seconds) for large uploads

## Checking on real hardware

Setup: give the page a tailnet address: Tailscale publishing in the settings (the page's node, [ADR 0023](../adr/0023-admin-ui-on-its-own-tailnet-node.md)), or `tailscale serve` in front with `-public-origin https://<host>.ts.net`. Start a sandbox and open **Network drive** (the ⋯ menu).

### Windows (tailnet HTTPS)

1. In the view, **Create** with a name (e.g. a work PC), app password, scope and permission. Note the ID and password
2. In Explorer, right-click "This PC" → "Map network drive". Folder `https://<host>.ts.net/dav/<name>/` (or `\\<host>.ts.net@SSL\dav\<name>`), tick "Connect using different credentials"
3. User name: the ID; password: the value. The drive opens and shows `/`, the home at `home/dev`
4. Check: open and save files (Notepad, Office), copy in and out, create, rename and delete folders, and see the changes with `ls -la` in the sandbox's terminal
5. Files over 48 MB fail with error 0x800700DF by default (Windows' `FileSizeLimitInBytes`), not an Iwato bug
6. Stopping the sandbox leaves only `停止中です.txt` visible and writes fail; after a start the contents are back
7. After **Revoke**, the next operation fails

### Windows (this PC, no tailnet address)

1. **Create** with "URL for this PC"
2. Paste the shown `\\127.0.0.1@17600\dav\<token>\<name>` into Explorer's address bar or the "Map network drive" folder. No credentials are asked
3. Check 4, 6 and 7 above, and that the WebClient service starts if it was stopped (manual, trigger start)
4. The same URL opened from another tailnet device as `https://<host>.ts.net/dav/<token>/…` is refused (403)

### Mac (Finder)

1. Create an app password
2. In the Finder, ⌘K, `https://<host>.ts.net/dav/<name>/`, "Connect". Enter the ID and password and save them in the keychain
3. It connects read-write (a read-only credential connects read-only). Copy, rename, delete, Quick Look; `._*` and `.DS_Store` appear in the sandbox as ordinary files

### Phones

- iPhone: the Files app's "Connect to Server" is SMB only. Add a WebDAV server in Documents (Readdle), FE File Explorer, Owlfiles or similar, with the URL, ID and password. The phone must be on the tailnet
- Android: likewise with Material Files, Solid Explorer, CX File Explorer or similar
- Check listing, viewing images and videos (seeking uses Range), upload and delete

## Tests

- `go test ./internal/dav/`: against pkg/sftp's in-memory server (rename does not overwrite) and a real-directory server: PROPFIND, Range, PUT replacement and interruption, MKCOL, MOVE/COPY, DELETE, LOCK, read-only, stopped, PROPPATCH, idle close, reconnecting a broken connection, a server that stops answering (fails on the timeout, reconnects next time)
- `go test -tags uitest -run Paste .`: image paste (the fake backend's in-memory SFTP: types, size, CSRF, stopped, removing old files)
- `go test -tags uitest -run Files .`: app passwords, the secret URL (loopback only, proxy headers, Host), scope, read-only, revoke, DNS rebinding, other pages, CSP, stopped, slow uploads
- `node scripts/ui-behavior-tests.cjs`: URL building, the tab, creation (shown once), revoke, stopped
- `scripts/files-check.cjs [--phone]`: drives the tab of `serve -fake` in Chromium and uses WebDAV with the created credential
