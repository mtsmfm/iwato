# Files and the editor

[日本語](ja/files-and-editor.md)

Both show the sandbox's files from `/`: the home `/home/dev`, `/tmp` where agents leave files, the system's folders, as far as the sandbox user may read them (`/proc`, `/sys` and `/dev` are not listed). Only the home is kept when the sandbox is recreated (and the paths an older sandbox persists, read-only here): a file saved elsewhere is lost then. Outside the home everything is read-only, in the drive and in the editor: open and copy files from `/tmp`, change them in the home. A sandbox whose daemon serves only the home (made with an older standard image) shows only the home, and in one whose image does not follow Iwato's convention the drive opens OpenShell's working directory and the editor is not available; recreating it with the standard image gives `/` ([sandboxes](sandboxes.md#your-own-images-and-the-sandbox-convention)).

## Files: the sandbox as a network drive

Files (in the card's ⋯ menu) opens the sandbox's files as a network drive (WebDAV), with `/` at its top and the home at `home/dev`, in Windows Explorer, the macOS Finder or a WebDAV app on a phone. Changes reach the sandbox at once. Iwato keeps no files of its own: it translates WebDAV to the sandbox's SFTP.

Connect a device with the guide: **Start the guide** in the Files tab (or **Add another device** once one is connected, or **Add with the guide** under File keys in the settings). It asks where you will open the files, the device's name and whether it can write (all sandboxes by default; "Only NAME" under More), makes the key, shows the values to enter (once), and waits until the device first uses it. By device:

- **This PC, Windows Explorer**: a secret path `\\127.0.0.1@PORT\dav\…` to paste into "Map network drive". No password is asked (the path is the key), and it works only from this PC (127.0.0.1). Do not share it
- **This PC, Mac Finder**: Go → Connect to Server (⌘K) at `http://127.0.0.1:PORT/dav/`, with an app password (the user name is its ID)
- **A phone or another PC**: a WebDAV app (iPhone: Documents, FE File Explorer, …; Android: Material Files, Solid Explorer, …) at Iwato's tailnet address `https://…ts.net/dav/` with an app password, the device on the tailnet. It needs Tailscale ([phone access](publishing.md#use-iwato-from-your-phone)); without it, the guide opens the Tailscale guide first. The iPhone Files app's "Connect to Server" does not speak WebDAV

The Files tab lists the devices that see this sandbox. Every key, with **Revoke** for a lost device, is under **File keys** in the settings.

Notes:

- Windows' WebDAV client cannot handle files larger than about 48 MB by default. If the first connection takes about 20 seconds, turning off "Automatically detect settings" in Internet Options makes it faster
- To stop the Finder writing `._*` and `.DS_Store` files, run `defaults write com.apple.desktopservices DSDontWriteNetworkStores -bool true` on the Mac
- While the sandbox is stopped, the drive shows only `停止中です.txt` and refuses writes

## The editor

The **Editor** tab opens text files of the sandbox and saves them in place, for when opening the drive in VS Code would be too much.

- Open several files in tabs; unsaved files are marked
- Tab indents the selected lines (without a selection it inserts the indent), Shift+Tab unindents. Esc then Tab leaves the editor
- On a wide screen, the Side by side button in the tab row shows the editor on the left and the terminal on the right. Drag the line between them to change the widths; clicking a pane gives it the keyboard. The Policy and Ports tabs and the ⋯ views take their place until you go back to Terminal or Editor. This browser remembers the choice; a narrow window shows the tabs again
- Ctrl+P (⌘P on a Mac) finds a file or folder in the home, `/tmp` and `/sandbox` by part of its name or path. Words separated by spaces must all appear, in any case (`web app.js`); a name that is the word comes first, the home's before the rest, hidden paths last unless a word starts with `.`. With nothing typed it lists the files opened lately. ↑↓ and Enter opens a file; a folder becomes the Folder below. Esc closes. Ctrl+S (⌘S) saves. On a phone, use the buttons Open a file and Save
- Folder is the tree's folder (for example `~/work/iwato` or `/tmp`; `~` is the home, and a path without `/` or `~` is taken from the home; at first `~/work` when it exists), remembered per sandbox in this browser
- The folder's tree is on the left on a PC (**Tree** shows and hides it) and in a drawer on a phone. A folder is read when you open it (up to 2,000 entries; **Refresh** reads it again); open folders are remembered, and open files are marked. Hidden files are shown; heavy folders such as `node_modules` are not expanded by themselves. Symbolic links are marked, and only links to files open
- The search's list comes from `rg --files` (or `find` without rg) run in the sandbox as the sandbox user, as in VS Code: rg follows `.gitignore`, and both leave out heavy folders (`.git`, `node_modules`, `.cache`, `.local`, `.cargo`, `.rustup`, `.venv`, `target`, `go/pkg` and similar). Iwato reads it again when the editor shows and when the search opens, answering from the previous list meanwhile; Refresh the list reads it and waits. Up to 200,000 entries (160,000 in the home, 20,000 each in `/tmp` and `/sandbox`). The rest of `/` (the system) is in the tree, not the search
- Opens UTF-8 text up to 5 MB, and images the browser can show up to 20 MB (PNG, JPEG, GIF, WebP, AVIF, SVG, BMP, ICO, recognised by content). Images are view-only, with the name, the size in pixels and bytes, a click to switch between fit and 100 %, and **Reload**; an SVG can also be opened with **Open as text**. Audio (MP3, WAV, Ogg, Opus, M4A, AAC, FLAC) and video (MP4, WebM, Ogg, MOV, MKV), recognised by name, play in the browser's player with seeking, at any size; they are play-only, with **Download** and **Reload**. A file the browser cannot play (some MOV or MKV codecs) says so; download it to open it in another app. Other binary files do not open
- A Markdown file (`.md`, `.markdown`) can show a preview: **Text**, **Preview** or **Both** (side by side, PC only) at the end of the row of open files, remembered in this browser. It follows GitHub's Markdown (tables, task lists, code blocks, links, strikethrough) and updates as you type, scrolling back to the top. Raw HTML shows as text. Links to http(s) open in a new tab; other links do nothing. Images next to the file show (up to 30 per file, 5 MB each); images on other sites show only their alt text
- Saving writes a temporary file and then replaces the file, keeping its permissions. If the file changed elsewhere after you opened it, saving stops and offers **Reload** or **Overwrite**. A file without unsaved changes follows changes made elsewhere (an agent, a terminal) by itself, keeping the cursor (the change is not undone by Undo); the file shown is checked every 3 seconds and taken in once it has stopped changing (within about 6 seconds). Images are reloaded the same way
- Syntax highlighting by the file's name: JavaScript, TypeScript (JSX, TSX), JSON, HTML (also SVG and XML), CSS, Markdown, Python, Go, Rust, YAML, shell scripts, Dockerfile, SQL, Ruby and TOML; other files are plain text. Line numbers, bracket matching, folding, and an undo history per open file. Tab indents (a tab in Go files and Makefiles, two spaces elsewhere; selected lines as a block), Shift+Tab leaves the text, Enter keeps the indentation
- Ctrl+F (⌘F) searches and replaces in the file (case, regular expressions, whole words); Ctrl+G (⌘G) or F3 finds the next match, Ctrl+Alt+G (⌘⌥G) goes to a line. No completion
