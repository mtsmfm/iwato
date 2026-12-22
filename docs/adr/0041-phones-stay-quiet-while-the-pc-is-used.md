# 0041. Phones stay quiet while the PC is used

- Status: Accepted; which browsers count as this PC's superseded by 0043
- Date: 2026-12-20

## Context

A push goes to every subscribed device at once whenever no Iwato page is in use (`presence.go`). The owner at the PC, working in another window (an editor, another tab), gets it on the PC and on the phone. Slack and Discord hold mobile pushes while the desktop is active. A page's presence cannot tell that the owner is at the PC: it counts only Iwato's own page.

Not chosen: the browser's Idle Detection API (Chromium only, a permission prompt, and only while a page is open); a fixed delay before phones (late when the owner is away); a setting per device (more for the owner to manage); telling phones from PCs by the browser (a touch screen): a PC elsewhere, such as a laptop in a bag, would then take the push meant for the owner at this PC.

## Decision

- A subscription made in a browser on the PC Iwato runs on (a direct loopback request, `loopbackDirect`) is marked as this PC's. The page saves its subscription at every load
- Iwato on Windows reads when the PC's keyboard or mouse was last used (`GetLastInputInfo`, in the session it runs in). Used within 5 minutes, the owner is at the PC: a push goes only to this PC's subscriptions when there is one. With none, every device gets it as before
- Iwato on Linux and macOS knows no such time: every subscription gets every push, as before
- The rest stays: no push while a page is in use, and the one-minute batch

## Consequences

- At the PC, only its browser notifies; phones and other PCs stay quiet
- A push the owner missed at the PC does not go to the phone later when they leave
- The PC's browser counts only on `http://127.0.0.1` (the address the tray opens), not through the tailnet address
- While the PC's browser is not running, its pushes wait at the push service and phones stay quiet
- A push to this PC's subscription that the push service refuses (the browser's data was cleared) reaches no device; the subscription is removed, so only that one is lost
- The PC's subscription saved before this counts once its page is opened again
