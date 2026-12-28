# 04 — System integration

Android platform surfaces the client integrates with. These are net-native
(`REQ-AND-SYS-*`) with no Suite counterpart, though several parallel the Suite's
web-platform integrations in `docs/design/web/requirements/24-mobile-and-touch.md`
§ System integrations. Perfect platform feature support is `../00-scope.md` G5.

## Share and intents

| ID | Requirement |
|----|-------------|
| REQ-AND-SYS-01 | The client registers as a share target for text and files (`ACTION_SEND` / `ACTION_SEND_MULTIPLE`): sharing to the app opens compose with the shared text in the body and shared files as attachments, honouring the inline-vs-attach distinction (`../00-scope.md` G8 / Suite `17-attachments`). |
| REQ-AND-SYS-02 | The client exposes a share action from a message (parallels Suite `REQ-MOB-50/51`): sharing a message invokes the system share sheet with the subject and a deep link to the thread. |
| REQ-AND-SYS-03 | `mailto:` links open the client's compose with the address prefilled; the client registers as a `mailto:` handler. |
| REQ-AND-SYS-04 | A link in a message body acts outside the reading pane and never navigates it: the body's WebView refuses every navigation after the message document is up, including the window a `target="_blank"` anchor asks for, and routes the URL by scheme. `http`/`https` opens in a Custom Tab, with the system browser as the fallback; `mailto:` opens the composer on the address and subject (REQ-AND-SYS-03); `tel:`, `sms:` and other schemes go to `ACTION_VIEW` when a handler exists; `javascript:`, `data:`, `file:`, `content:` and `intent:` are ignored. An unhandled link does nothing and the message stays displayed. Long-press keeps the platform's link menu, so the address can still be copied (issue #425; mirrors the Suite, which opens a body link in a new tab). |

## Deep links

| ID | Requirement |
|----|-------------|
| REQ-AND-SYS-10 | The client handles deep links to a thread, to compose, and to a settings section, so notifications (`03-notifications.md` REQ-AND-PUSH-13), share targets, and home-screen shortcuts route into the right destination. Deep-link routes align with the Suite's URL shapes where meaningful (thread / compose). |
| REQ-AND-SYS-11 | App Links (verified https deep links to the deployment origin) are supported so a herold thread URL opened on the device offers the app. |

## Widgets and tiles

| ID | Requirement |
|----|-------------|
| REQ-AND-SYS-20 | A home-screen widget (Glance) shows unread inbox count and the top recent threads, tapping through to the thread or compose. It renders from the local store so it is populated without a live connection. |
| REQ-AND-SYS-21 | A Quick Settings tile toggles a fast action (compose, or mute-notifications), per the user's choice. |
| REQ-AND-SYS-22 | Dynamic app shortcuts (long-press launcher icon) expose Compose and the most-recent conversations as conversation shortcuts (shared with `03-notifications.md` REQ-AND-PUSH-22). |

## Files and media

| ID | Requirement |
|----|-------------|
| REQ-AND-SYS-30 | Attachments are picked via the Storage Access Framework (document picker) and, for images, the photo picker; camera capture uses the platform capture intent. This parallels Suite `REQ-MOB-52`. |
| REQ-AND-SYS-31 | Saving an attachment or an inline image writes through SAF (`ACTION_CREATE_DOCUMENT`) to a user-chosen location, and the bytes are written to the URI the picker returns. The reading pane offers the save from each attachment row's overflow and by long-press, and from inside the image viewer; "Download all attachments" includes inline images by default (`../00-scope.md`, Suite G16). |
| REQ-AND-SYS-32 | Pasting an image into compose inlines it in the body; the document/photo picker attaches (Suite G15 / `REQ-MOB-52/53`). |
| REQ-AND-SYS-33 | An image attached to a compose that is larger than 1 MB is offered at four sizes - Small (1024 px), Medium (1600 px), Large (2048 px) and Original - bounding the longer edge. Large is the default and the last choice is remembered. The client downscales and re-encodes on the device before the upload, so the message carries the chosen size and not the camera's original (issue #341). |
| REQ-AND-SYS-34 | An image in a received message is decoded at the size it is drawn: an attachment gets a bounded thumbnail from a sampled decode of the cached blob and opens full-screen on tap, and an inline `cid:` image is handed to the reading pane's WebView re-encoded at the display width. A full-resolution decode is never used to paint a phone-sized view (Suite `REQ-ATT-20/21`, issue #341). |
| REQ-AND-SYS-35 | The app ships its own launcher icon: an adaptive icon with a monochrome layer, so the launcher can theme it, and a matching status-bar icon for notifications. |
| REQ-AND-SYS-36 | Every attachment row in the reading pane is a tap target whatever the part's content type. A tap downloads the blob with the app's bearer token, writes it to an app-private cache directory, and hands it to another app with `ACTION_VIEW` on a `FileProvider` content URI carrying a per-intent read grant; the row shows the download while it runs, and says so on the snackbar when the part cannot be fetched or no installed app handles the type. The part is offered as the sender's content type, or as the type its filename's extension implies where the sender's says nothing. An image opens in the in-app viewer, which offers the same hand-off and the save of `REQ-AND-SYS-31`. The provider exposes that cache directory and nothing else of the app's storage. Parity target is the Suite's per-attachment View and Download affordances (issue #500). |
| REQ-AND-SYS-37 | The Attachments section lists every part the sender attached: a part is the body's own, and so left out of the section, only when its `Content-Disposition` is `inline` or the HTML body draws its `Content-ID` as `cid:`. A Content-ID alone decides nothing - Gmail stamps one on every file it sends - so an attached file carrying one is listed and reachable through REQ-AND-SYS-36 (issue #503). The rule reads the body as fetched, which stops at the client's 512 KB body-value cap: a `cid:` reference further into the document than that is not seen, so its part is listed in the section while the pane still draws it in the body - the cap costs a duplicate row rather than a hidden file. |

## Platform conventions

| ID | Requirement |
|----|-------------|
| REQ-AND-SYS-40 | Material 3 dynamic colour (Material You) is applied; light and dark follow the system setting with a fixed-theme override (`../00-scope.md` Defaults, Suite `REQ-SET-01`). |
| REQ-AND-SYS-41 | System font scaling and display size are respected; layouts reflow at scaled sizes without fixed-pixel widths (parallels Suite `REQ-MOB-100`). |
| REQ-AND-SYS-42 | Per-app language preference (Android 13+) is supported over the client's localisation set (`../00-scope.md` Defaults). |
| REQ-AND-SYS-43 | TalkBack navigates every surface, including swipe actions and bottom sheets, with appropriate announcements (parallels Suite `REQ-MOB-101`). No action is gesture-only; each has a reachable button/menu equivalent (Suite `REQ-MOB-102`). |

## Diagnostics and bug reporting

The phone-side counterpart of the herold-triage browser panel (issue #407).
Transport is the existing outbox, which posts the bundle to the server's
bug-reports endpoint (issue #416), so a report queued with no connection
leaves when there is one.

| ID | Requirement |
|----|-------------|
| REQ-AND-SYS-50 | "Report a problem" is reachable from the navigation drawer, from every screen's overflow menu and from settings. It opens one sheet, whichever entry point raised it. |
| REQ-AND-SYS-51 | Shaking the device opens the same sheet. Detection runs only while the shell is resumed, counts a sample as accelerating past 13 m/s^2, declares a shake when at least four of the last 500 ms are accelerating and three quarters of that window is, and holds a cooldown so one shake is one report. A settings toggle "Shake to report" controls it, default on and remembered when turned off. |
| REQ-AND-SYS-52 | The app keeps a bounded in-memory ring of a few hundred lines fed by its own loggers (shell, sync, outbox, push, auth, the reporter). It holds no credential and no message content: every line is redacted on the way in, and a subject carried by an outbox label is dropped. The ring is never written to disk and does not outlive the process, with one exception: an uncaught exception writes a crash record to the app's private storage before the process goes, holding the trace, the thread, the build, the route the shell was on and the tail of the ring. A settings toggle "Keep diagnostic log" controls the ring, default on; turning it off empties it. After an abnormal exit the shell opens the inbox rather than restoring the screen the app died on, so a screen that crashes is not re-entered unattended. |
| REQ-AND-SYS-53 | A report captures, before the sheet opens, the window as a PNG, the route and its arguments, the account in scope and the thread, the app version and commit, the Android version and device, the reconciler's state and last error, the outbox by state with subjects dropped, the push transport and registration, and the log ring. The sheet shows the capture and sends it with no typing required: the title and the note are optional and the description is added on the desktop (herold-triage panel, issue #408). The bundle goes to the account server's `POST /api/v1/bug-reports` (REQ-ADM-320) on the account's bearer token, through the outbox with no undo window over it - a report has nothing to take back, so the entry is due the moment it is written and the drain is prompted on the tap - as one multipart request whose parts are the drop the triage tooling expands (`report.json` carrying the report's `title`, `report.md`, `logs.txt`, `screenshot-N.png`, and `private.json` only when the maintainer asks for the session details). The sheet's confirmation says the report is on its way and offers no Undo; with no connection it says the report goes out when the connection is back, and the entry waits in the queue until it does. A queued report reads "Bug report: <title>" in the outbox, and a refusal leaves it failed there with the server's reason, to be retried or discarded by hand. Nothing of a report is written to the user's mailboxes. A report stays open across screens: "Add another capture" leaves the sheet with the report pending - its screenshots, each capture's route and arguments and the text typed so far - and a persistent marker names it with its capture count and takes a capture: tapping the marker captures the current window and puts it on the open report without asking, and dragging it moves it within the window - past the touch slop it is a drag rather than a tap - so it can be pulled off whatever the report is about, where it stays for as long as the report is open. A shake or a "Report a problem" entry captures the window and offers to add it to the open report or to start a new one, which drops the open one after a confirmation; the sheet shows the captures as a strip, each removable. `report.json` carries `captures[]` (`{index, route, routeArguments, threadId, capturedAt}`) beside `context`, with the report's `route` and `page` staying the first capture's, `report.md` lists the captures with their routes, `screenshot-N.png` is the picture of capture N, and the log ring is the one held at send time. A pending report is kept in the app's private storage - the ring and the session details are not - so it survives process death, and it is dropped 24 hours after it was started or when the account signs out. A held crash record (REQ-AND-SYS-52) travels with the next report as `crash.txt`, as a `## Crash` section of `report.md` and as `crash` in `report.json`, and is dropped once that report is queued, so one crash is reported once. |
| REQ-AND-SYS-54 | A diagnostics screen, reachable from Settings and from the status indicator (`02-offline-and-sync.md` REQ-AND-SYNC-30), shows what the app knows about itself: the connection and the server it is against, the reconciler's state and its last error, the outbox by state with the last reason a drain gave, the push transport and whether it is registered, the build, and the log ring newest first in a monospace column. One button copies the ring to the clipboard and one opens the report sheet. It is a read-only surface: it shows what is already held and changes nothing. |
| REQ-AND-SYS-55 | A session against `mail.netzhansa.com`, whose operator keeps usage statistics, reports to that server (`/_stats/use`) that the app was opened and for how many seconds it was on the screen: when it comes up, every minute while it stays, and when it leaves. A report holds a random id for the one use, the app version and the Android version, and nothing about the user, the account or the mail. The app sends no reports for a session against any other server, without a session, or from a debug build. A report that fails is dropped. |

## Out of scope

- Wear OS / watch companions, Android Auto (`../00-scope.md` mobile out-of-scope; revisit post-v1).
- Home-screen widget write actions beyond navigation (widgets navigate; the app acts).
