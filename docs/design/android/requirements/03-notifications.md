# 03 — Notifications

Native push notifications for new mail (and, in later phases, chat / calls /
invites). The *what-gets-pushed*, rules, quiet hours, and payload contract are
the Suite's `docs/design/web/requirements/25-push-notifications.md`, evaluated
server-side; this file records the native delivery and rendering. Two
transports carry it: FCM (`../notes/server-prerequisites.md` #200) and
UnifiedPush (#236), which serves a device without Google Play Services.

## Registration

| ID | Requirement |
|----|-------------|
| REQ-AND-PUSH-01 | The client registers with FCM, obtains a device registration token, and registers it with herold as an FCM push subscription (`../notes/server-contract.md` § Push). The subscription carries the same `notificationRules` and `quietHours` extension properties the Suite sends (Suite `REQ-PUSH-32`, server-contract § Web Push subscription). Its `types` include `ExternalAccount`. A registration whose target, types, rules or quiet hours differ from the one held replaces it, so an updated app receives the kinds its predecessor did not ask for. |
| REQ-AND-PUSH-02 | On an FCM token rotation the client re-registers the new token and the server destroys the stale subscription (mirrors Suite `REQ-PUSH-34`). |
| REQ-AND-PUSH-04 | Where Google Play Services is absent the client registers over UnifiedPush (#229, server #236): it discovers the installed distributors through the connector, takes the user's pick when there is more than one, mints an RFC 8291 P-256 key pair and a 16-byte auth secret on the device, and registers the distributor's endpoint with `kind: "unifiedpush"` plus `keys.p256dh` / `keys.auth` and the same `types` the FCM registration sends. The private key and the auth secret live in Keystore-backed storage, never in the local database. An endpoint rotation re-registers; a distributor that is uninstalled or gives the endpoint back costs the subscription, and herold drops it on the 404/410 its next delivery gets. The delivered `aes128gcm` envelope (RFC 8188 + 8291) is decrypted on the device and the `StateChange` renders through the same path the FCM transport feeds. |
| REQ-AND-PUSH-05 | The transport is visible and overridable in settings: "Push transport: Automatic / FCM / UnifiedPush". Automatic prefers FCM where Play Services carries it and the build has a Firebase project, and falls back to UnifiedPush where a distributor is installed. Switching registers anew and destroys the subscription held over the previous transport, so herold never pushes to a target the device has stopped listening on. |
| REQ-AND-PUSH-03 | The Android 13+ runtime notification permission (`POST_NOTIFICATIONS`) is requested contextually, not on first launch — after the user has engaged, matching the Suite's deferred-prompt principle (Suite `REQ-PUSH-30`). A denial is remembered and re-offered from settings. |

## Rendering

| ID | Requirement |
|----|-------------|
| REQ-AND-PUSH-10 | Notifications are posted to per-kind notification channels (Mail, Chat, Calls, Calendar, Reactions, App updates, External accounts) so the user tunes importance, sound, and vibration per channel in system settings. |
| REQ-AND-PUSH-11 | Mail notifications carry the Suite payload fields (Suite `REQ-PUSH-41`): sender as title, subject as the body line with the ~80-char preview under it when expanded, sender avatar as the large icon, thread id as the grouping key. The sender is the display name: the payload's decoded name where the server sends one (`../notes/server-contract.md` Push), and otherwise the raw `From` header split and its RFC 2047 encoded words decoded on the client. Multiple messages on one thread coalesce into one notification via a shared group/tag, the body reflecting the latest state (Suite `REQ-PUSH-46`). Message bodies beyond the preview are never included (Suite `REQ-PUSH-92`). |
| REQ-AND-PUSH-11a | The avatar is the hosted principal's picture where herold serves one, resolved through `Principal/query` + `Principal/get` and the blob download endpoint with the bearer token, as the Suite resolves it (Suite `REQ-MAIL-44` tier 2) and cached with the other blobs. Otherwise it is the sender's initials on a colour derived from their address. |
| REQ-AND-PUSH-11b | A message with attachments shows them as chips - up to two by name, with a thumbnail where the part is an image, then a `+n` chip for the rest. The attachment list comes from the bounded reconcile the wake pass already runs, so it costs no extra round trip when the notification is opened. |
| REQ-AND-PUSH-12 | Notifications from the same account group under a summary notification (Android notification grouping), consistent with the platform's bundled-conversation UX. The summary is headed by the account's address, so two accounts' bundles are told apart. |
| REQ-AND-PUSH-13 | Tapping a notification body deep-links into the app at the referenced thread (`04-system-integration.md` deep links), fetching it from the local store or syncing it if absent. |
| REQ-AND-PUSH-14 | A notification is withdrawn once the message it stands for is read, out of the Inbox-role mailboxes, or destroyed, whichever client made the change (#481). Two paths reach it: the server's `mail-dismiss` push (`../notes/server-contract.md` Push; fields `emailId`, `threadId`, `reason` of `seen` / `left-inbox` / `destroyed`), which withdraws without showing anything and does nothing for a notification this device is not showing; and the sync fold, which measures every notified message against the local store after the `Email/changes` fold and after a full fill. A thread's notification stands for every message notified on it and goes when the last of them is resolved, taking the account summary with it once it has no child left. The notified set survives process death, since a push posts from a cold process and the fold that resolves it runs in another. |
| REQ-AND-PUSH-15 | An `external-account` push (#604, Suite `REQ-PUSH-110`) notifies that the sign-in of an external account is refused: what has stopped and for which account, composed on the device in English or German from `accountKind` and `account`. Each account has one notification, which a newer one replaces. A tap opens the account's page in the Suite's settings in the browser, at an address built from the client's own server origin, the kind and the id. The push first brings the list of refused accounts up to date (`05-navigation-shell.md` REQ-AND-NAV-61); an account the server no longer lists is not notified, and its notification leaves the shade with the next pass over the list: in the foreground, or at a later push while such a notification is showing. |
| REQ-AND-PUSH-16 | The settings carry a switch for that notification, on by default. Turned off, the subscription is registered with `notificationRules.perEventType.external_account = false` and the device shows none. |

## Actions

| ID | Requirement |
|----|-------------|
| REQ-AND-PUSH-20 | Mail notification actions match the Suite set (Suite `REQ-PUSH-41`, `REQ-PUSH-60..63`): Archive, Mark Read, Reply. Archive and Mark Read apply as optimistic actions through the outbox (`02-offline-and-sync.md` REQ-AND-SYNC-20) without opening the app; on no connectivity they queue and drain later. |
| REQ-AND-PUSH-21 | Reply uses the platform inline direct-reply (`RemoteInput`): the user types in the notification shade and the reply is submitted as an `EmailSubmission` through the outbox. Where a full compose is needed the action deep-links into compose with the quote prepared (Suite `REQ-PUSH-63`). |
| REQ-AND-PUSH-22 | Conversation shortcuts / Bubbles: mail threads (and later chat conversations) publish conversation shortcuts so notifications render in the conversation style and, where the user enables it, as Bubbles. |

## Later phases

| ID | Requirement |
|----|-------------|
| REQ-AND-PUSH-30 | Chat, calendar-invite, and incoming-call notifications follow the Suite's `REQ-PUSH-42..45` payloads and action sets when the sibling surfaces ship (`../implementation-plan.md` Phase 4+). Incoming-call notifications use a full-screen intent (ring-style), matching the Suite's `requireInteraction` high-priority treatment (Suite `REQ-PUSH-44`). |

## Out of scope

- Digest / summary-only notifications (Suite defers these; per-thread coalescing covers the dominant case).
- AI-summarised notification bodies (`../00-scope.md` NG5).
- The shortcut coach on phone (`../notes/server-contract.md` § Capabilities divergence).
