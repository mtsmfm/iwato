# Terminals

[日本語](ja/terminals.md)

## Terminals keep running

Iwato itself keeps each terminal's screen and scrollback, so you can close the browser or reopen it on a phone and continue where you were. The terminals' processes belong to `iwato-entrypoint`, Iwato's small daemon in the standard image (the sandbox's first process; it also serves the files' SFTP). So:

- Restarting or updating Iwato does not end the main terminal or the extra ones. When you open them again, the screen comes back from the last output (up to 1 MiB)
- Ending the main shell with `exit` ends only that terminal; the next time you open it, a new shell starts
<<<<<<< HEAD
- The sidebar lists every sandbox's terminals under its name; click one to show it. Open more with ＋ beside the sandbox's name, and end one with × on its row. A terminal shows the title its program set, or **Terminal N**. They are listed, and N counted, in the order they started; a new one comes last. On a phone the bar at the top names the terminal in view and counts what waits for you elsewhere (**Waiting: N**: terminals and agents' proposals); tap it to open the list
=======
- The sidebar lists every sandbox's terminals under its name; click one to show it. Open more with ＋ beside the sandbox's name (on a phone, after the shown sandbox's terminals), and end one with × on its row. A terminal shows what its agent says it works on ([topic](agents.md#topics)), else the title its program set, or **Terminal N**. They are listed, and N counted, in the order they started; a new one comes last
>>>>>>> a014826 (Agents name what they work on, shown as their terminal's name)
- The dot before a terminal says what its program reports of itself (Claude Code, Codex and others do): pulsing green while it works, amber while it waits for you, red after an error, a green ring when it is done, grey otherwise. Point at the row to read what it said
- In a sandbox whose image has no daemon, extra terminals end when Iwato exits
- When the image's daemon is older than Iwato, what it supports keeps working and the rest falls back (the Files tab and the network drive show the working directory); recreating the sandbox brings the new daemon

On a phone, the on-screen keyboard does not change the terminal's rows (so lines are not duplicated in the history). The key row adds Esc, Tab, ⇧Tab, Ctrl, the arrow keys, ^C, ^B, **Paste**, **Image**, `|`, `/`, `~` and `-`.

In a full-screen program that does not use the mouse (less, man), the wheel and swipes scroll it as the arrow keys.

## Keyboard shortcuts

- Ctrl+1 … Ctrl+9: show the Nth sandbox of the sidebar
- Alt+1 … Alt+9: show the Nth terminal of the shown sandbox, when the sandbox has several (with one terminal, the key goes to it)
- Ctrl+Tab: back to the previously shown sandbox; press it again to return. Hold Ctrl and press Tab more times to go further back through the recently shown sandboxes (Ctrl+Shift+Tab: the other way, Esc: cancel); releasing Ctrl shows the highlighted one

They use Ctrl on a Mac too, and the terminal of the sandbox they show gets the keyboard. In a regular browser tab the browser takes these keys for its own tabs; they are meant for Iwato installed as an app, in its own window.

## Links and text

- URLs and file paths printed in the terminal open with Ctrl+click (⌘+click on a Mac) or a tap on a phone. URLs are underlined; a path is underlined only while you hold Ctrl (⌘) over it, and only when it is a file or folder the Files tab can open. A URL opens in a new tab; a file path (`/home/dev/…`, `~/…`, or a relative one with a slash such as `web/app.js`, optionally with `:LINE` or `:LINE:COL`) opens in the Files tab at that line, beside the terminal when they are side by side. A folder's path (`~/work/app`, or `./web/` with a slash at the end) opens the Files tab's list at it. A relative path is taken from the working directory of the program running in the terminal (in a sandbox made before this, from the directory the shell reports with OSC 7, else `~/work`). Only paths in ASCII are found, and only files under the Files tab's folder (the home) open; any other path is plain text
- Links (in the ⋯ menu) lists the URLs and the paths of files that open printed in the terminal's history, newest first. They open only when you tap them: URLs in a new tab, paths in the Files tab
- Text (in the ⋯ menu) shows the history as plain text, to select with the OS (long-press on a phone) or **Copy all**
- Programs in the sandbox can open a URL in a new tab of your browser: the standard image sets `BROWSER=iwato-browser` in terminals. It works only for http(s) URLs, only in the sandbox you are looking at, and only within a few seconds of your own input
- Programs can also write your clipboard (OSC 52), only right after your own input

## Images in the terminal

Programs can show images in the terminal with kitty's graphics protocol, for example `kitten icat photo.png`, `timg -pk photo.png` or `chafa -f kitty photo.png`. Images scroll with the text and stay in the history.

- The image data must be sent in the terminal's output (kitty's "direct" transmission); programs that check fall back to it by themselves, as Iwato cannot read files in the sandbox
- `kitten icat` needs the terminal's size in pixels, which only sandboxes created after this feature report (recreate an older one)
- Not supported: Unicode placeholders (`icat --unicode-placeholder`, used inside tmux), animations, Sixel and iTerm2's image protocol
- Each terminal keeps up to 32 MB of images; past that the oldest ones no longer show

## Pasting images

Paste an image into a terminal (a screenshot, any paste without text) or drop one onto it. Iwato saves it in the sandbox's home under `.cache/iwato/paste/` and pastes its path. Claude Code reads a pasted image path as the image, as when you drop a file onto a local terminal. On a phone, choose it with the key row's Image.

- PNG, JPEG, GIF and WebP, up to 20 MB
- Only the newest 50 images (within 7 days) are kept
- When the clipboard also has text (for example spreadsheet cells), only the text is pasted

## Notifications

Turn on push notifications with **Turn on notifications** in the sidebar on each device. Iwato sends one:

- for an agent's network proposal (proposals within one minute are grouped)
- when an agent that reports its own state (Claude Code, Codex and others that send OSC 7501) has finished, waits for you (an approval, an answer, a sign-in) or failed, with its own line about it. While it reports that it works, nothing is sent, however long its screen stays still. In sandboxes created before this feature, and with Claude Code before 2.1.295, only their bells are sent (recreate the sandbox, update Claude Code)
- when a program that does not report its state rings the bell (BEL) or sends a desktop notification (OSC 9, OSC 777, OSC 99): at once, with its text (at most once a minute per terminal). A screen that stops changing sends nothing: to hear when a long command ends, make it ring (`make; printf '\a'`)

Like Slack, notifications are sent only when no device is using Iwato (a page that is shown, has the focus, and was used within the last 5 minutes; a page left on screen while you work in another window does not count). While you use it, pending approvals are counted on their sandbox in the sidebar and in the page title, and stopped terminals get a mark on their row in the sidebar.

On Windows, while you use the PC Iwato runs on (its keyboard or mouse within the last 5 minutes), notifications go only to the browser on that PC (at `http://127.0.0.1` or the page's tailnet address), not to phones or other devices, unless that browser has notifications off. After an update, open Iwato once on the PC.

Push notifications need a secure context: `http://127.0.0.1` on the PC, or the HTTPS address through Tailscale on a phone ([phone access](publishing.md#use-iwato-from-your-phone)).

## Terminal recordings

To investigate a broken screen later, add `"termTrace": true` to `iwato.json`. Each terminal then records its output from when it opens, inside the sandbox in `~/.local/state/iwato/term-trace/<sandbox>-<terminal>-<time>.jsonl` (mode 0600; the home persists). Nothing is stored on the host.

- One JSON object per line: `h` (the first line, with the size), `o` (output; `d` is base64), `r` (a resize), `e` (the end, with the reason); in a later part the header has `part` and is followed by `s`, the screen's state it starts from (base64 of Iwato's own encoding). `t` is milliseconds since the first line
- Only output and sizes are recorded, never input. But the output includes whatever was on screen (tokens, source code)
- At 64 MiB a recording goes on in `<...>-2.jsonl`, `-3.jsonl` and so on (the file ends with `e` and `why: next part`). Each part starts from the screen the one before ended with, so it replays alone, and `-at` counts from its own start. A terminal keeps its last 3 parts (a busy program such as agy fills one in about 20 minutes). Files older than 14 days are deleted when the next recording starts
- If writing into the sandbox falls behind, the recording stops and the terminal goes on. If the recording cannot start, the terminal still opens (the log says why)
- Problems from before the recording started cannot be seen. A resize may be a few outputs off from where the screen applied it
- To replay a recording, run `go run ./cmd/term-replay [-at MS] [-hist] FILE` in a checkout of this repository (also inside a sandbox). It feeds the recording through Iwato's own emulator (`internal/screen`) and prints when the alternate screen was entered and left, the resizes (and whether the screen came back with a size that came back), and the last screen. If the same breakage shows, the emulator is the cause; if not, the frames or the browser's drawing are
- `-find TEXT` follows the rows a text is on (a status line, for example): when it was on two rows, the rows it was on before, and how it got to the row it had then, with the screens and what the program wrote around that moment (`-before MS`). `-mask` replaces letters and digits of any script with `x` and `0` (wide ones with `＊`), keeping spaces, symbols and the `-find` text: the output shows the layout without the content, for when the recording's contents must not leave the sandbox
