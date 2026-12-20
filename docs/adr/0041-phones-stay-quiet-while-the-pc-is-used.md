# 0041. Phones stay quiet while the PC is used

- Status: Accepted
- Date: 2026-12-20

## Context

A push goes to every subscribed device at once whenever no Iwato page is in use (`presence.go`). The owner at the PC, working in another window (an editor, another tab), gets it on the PC and on the phone. Slack and Discord hold mobile pushes while the desktop is active. A page's presence cannot tell that the owner is at the PC: it counts only Iwato's own page.

Not chosen: the browser's Idle Detection API (Chromium only, a permission prompt, and only while a page is open); a fixed delay before phones (late when the owner is away); a setting per device (more for the owner to manage).

## Decision

- Each subscription records whether its browser has a touch screen as its main pointer (`(pointer: coarse)`: phones, tablets). The page sends it each time it saves the subscription, at every load
- Iwato on Windows reads when the PC's keyboard or mouse was last used (`GetLastInputInfo`, in the session it runs in). Used within 5 minutes, the owner is at the PC: a push goes only to the other subscriptions (PCs) when there is one. With none, phones get it as before
- Iwato on Linux and macOS knows no such time: every subscription gets every push, as before
- The rest stays: no push while a page is in use, and the one-minute batch

## Consequences

- At the PC, only the PCs' browsers notify
- A push the owner missed at the PC does not go to the phone later when they leave
- Only the PC Iwato runs on counts: a laptop used over the tailnet does not keep phones quiet
- A subscription saved before this counts as a PC until its page is opened again
