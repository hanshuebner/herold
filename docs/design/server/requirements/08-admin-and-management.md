# 08 — Admin and management

How an operator creates accounts, inspects the queue, rotates keys, reads logs, etc. Three surfaces: REST API, CLI, Web UI. CLI and REST are v1; UI is phase 3.

## REST API

### Scope and shape

- **REQ-ADM-01** HTTP surface served from the same process, bound to a dedicated port (default 8080) *or* reusable on the JMAP vhost (path-prefixed). Default: dedicated port.
- **REQ-ADM-02** JSON in/out, `application/json`. No XML, no form encoding.
- **REQ-ADM-03** Authentication: bearer token (API key) or admin session cookie. API keys are scoped (`admin`, `readonly-admin`, per-domain).
- **REQ-ADM-04** Every mutating endpoint idempotent where possible (PUT over POST for set-state; POST for actions).
- **REQ-ADM-05** OpenAPI 3.1 spec published at `/api/openapi.json`. Spec is the source of truth, generated from code; no manual schemas.
- **REQ-ADM-06** Versioned: `/api/v1/…`. Backward-compatible changes within v1 allowed; breaking changes bump to v2.

### Minimum endpoints for v1

Grouped by resource. Every resource supports `GET list`, `GET /<id>`, `POST create`, `PUT /<id>`, `DELETE /<id>` unless noted.

- **REQ-ADM-10** `/api/v1/principals` — CRUD for principals (individuals, groups). Subresources: `/passwords`, `/app-passwords`, `/2fa`, `/aliases`, `/quota`.
- **REQ-ADM-10a** `/api/v1/aliases` — list, create, delete, and `PATCH /api/v1/aliases/{id}` to change an alias's target (account or external address) and expiry in place. The alias keeps its id and address; input is checked as on create; `expires_at: null` clears the expiry. Alias objects carry `target_email` when the target is an account. A change is audit-logged as `alias.update` with target and expiry before and after.
- **REQ-ADM-11** `/api/v1/domains` — CRUD for hosted domains. Subresources: `/dkim`, `/mta-sts`, `/tls-rpt`, `/dmarc-records`.
- **REQ-ADM-12** `/api/v1/queue/messages` — queue inspection. Endpoints: list (with filters), get one, retry, hold, release, delete, bounce-now.
- **REQ-ADM-13** `/api/v1/mail/{principal}/messages/{id}` — inspect a specific mailbox message (admin read; rarely needed). Body not exposed by default.
- **REQ-ADM-14** `/api/v1/spam/train` — POST a message blob + label (ham/spam). `/api/v1/spam/rules` — read-only rule list with current weights.
- **REQ-ADM-15** No admin REST surface for Sieve scripts. Sieve is a per-user filter language; users edit their own scripts via ManageSieve (RFC 5804, port 4190) or the JMAP Sieve datatype (RFC 9007). Operators wanting site-wide policy use spam classification, the LLM categoriser, alias/transport rules, or DKIM/DMARC/Sieve-adjacent surfaces — not a global Sieve script. The originally-imagined `/api/v1/sieve/scripts` endpoint is intentionally not implemented.
- **REQ-ADM-16** `/api/v1/tls/certificates` — list, inspect, force-renew. `/api/v1/tls/acme/accounts`.
- **REQ-ADM-17** `/api/v1/reports/dmarc` — list received DMARC aggregate reports, per-domain + per-source.
- **REQ-ADM-18** `/api/v1/reports/tlsrpt` — TLS-RPT reports received.
- **REQ-ADM-19** `/api/v1/audit-log` — read audit log. Filters: since, actor, action, resource. Pagination by cursor.
- **REQ-ADM-20** `/api/v1/server/config` — effective config (redacted secrets). `/api/v1/server/reload` — POST triggers SIGHUP-equivalent reload.
- **REQ-ADM-21** `/api/v1/server/health` — liveness + readiness; unauthenticated.
- **REQ-ADM-22** `/api/v1/server/stats` — high-level stats. Prometheus metrics on separate `/metrics` endpoint.
- **REQ-ADM-22a** `/api/v1/import/jobs` — Gmail Takeout import jobs. `POST` creates a job (admin scope, can target any principal); `GET /{id}` returns state + counters; `GET /{id}/errors` paginates per-message errors; `POST /{id}/cancel` aborts. Full contract in `requirements/16-import.md` (REQ-IMPORT-60..65). The same endpoints are mirrored on the public listener under `user` scope, restricted to `principal == self`, for the Suite's self-service import flow (REQ-IMPORT-70..74).
- **REQ-ADM-23** Client-log surfaces (back the operator view of REQ-OPS-200..220):
  - **REQ-ADM-230** `GET /api/v1/admin/clientlog` — paginated read of the ring buffer. Filters: `slice` (`auth`|`public`, default `auth`), `app` (`suite`|`admin`), `kind`, `level`, `since`, `until`, `user`, `session_id`, `request_id`, `route`, `text` (substring match on `msg`/`stack`). Cursor pagination per REQ-ADM-40. Response carries the enriched record (client + server timestamps, computed `clock_skew_ms`, redacted fields visible as `***`).
  - **REQ-ADM-231** `GET /api/v1/admin/clientlog/timeline?request_id=<id>` — joined view of all server log records and client-log records carrying the same `X-Request-Id`, sorted by effective time. Implements the cross-source correlation surface (REQ-OPS-213).
  - **REQ-ADM-232** `POST /api/v1/admin/clientlog/livetail` — body `{session_id, duration?}`. Sets `clientlog.livetail_until` on the target session (REQ-OPS-211). `duration` defaults to and is clamped by `clientlog.livetail_default_duration` / `livetail_max_duration`. `DELETE /api/v1/admin/clientlog/livetail/{session_id}` cancels live-tail. Audit-logged (REQ-ADM-300).
  - **REQ-ADM-233** `GET /api/v1/admin/clientlog/stats` — high-level counters per endpoint and per app for the last hour / day, derived from the metrics in REQ-OPS-220. Used by the admin dashboard tile.
  - **REQ-ADM-234** The admin Client-logs view defaults to `kind=error` — the actionable crash-capture stream. `kind=log` (console output) and `kind=vital` (web-vitals performance telemetry: LCP, TTFB, FCP, CLS, INP) are reachable via the KIND filter (REQ-ADM-230) or a dedicated Performance sub-view, but do not populate the default incident-diagnosis view. Web vitals are trend telemetry, not per-incident signal.
  - All require admin scope (REQ-AUTH-SCOPE-*); none are exposed on the public listener.

### Errors

- **REQ-ADM-30** Errors return JSON with `{"error": "code", "message": "human readable", "details": {...}}`. Error codes stable.
- **REQ-ADM-31** HTTP status codes semantic: 400 (invalid input), 401 (auth), 403 (authz), 404 (missing), 409 (conflict), 422 (validation), 429 (rate-limited), 500 (bug), 503 (unavailable). No 200 wrappers around errors.

### Pagination

- **REQ-ADM-40** List endpoints paginate via cursor (`?cursor=…&limit=…`). Limit default 100, max 1000.
- **REQ-ADM-41** Cursors are opaque and stable across a paginated traversal (even under concurrent modification).

### Rate limiting

- **REQ-ADM-50** Admin API rate-limited per API key. Defaults generous (e.g. 100 req/s); configurable. Health endpoint exempt.

## CLI

The CLI is a thin wrapper around the REST API by default (via local UNIX socket when available, TCP + bearer token otherwise). Design goal: anything the UI can do, the CLI can do. Anything the CLI can do, one REST call can do.

### Invocation

- **REQ-ADM-100** Single binary `herold` with subcommands. (Or separate `heroldctl` — decide in tech stack doc.)
- **REQ-ADM-101** Subcommands grouped: `admin <noun> <verb>`, `queue <verb>`, `spam <verb>`, `cert <verb>`, `server <verb>`, `diag <verb>`.
- **REQ-ADM-102** Output: table by default, `--json` for scripting, `--raw` for pipeable.
- **REQ-ADM-103** Exit codes: 0 success, 1 usage, 2 not-found, 3 conflict, 4 auth, 5 network/server, 64-78 sysexits-style for system failures.

### Minimum commands for v1

- `herold admin bootstrap` — first-run initialization.
- `herold admin principal {create,delete,list,show,rename,quota,disable,enable,set-password,add-alias,remove-alias}`
- `herold admin domain {create,delete,list,show,dkim rotate,dkim show,mta-sts show,tls-rpt show}`
- `herold admin group {create,delete,member add/remove,list}`
- `herold queue {list,show,retry,hold,release,delete,bounce}`
- `herold spam {train,status,rules,score <file>}` (score = dry-run scoring)
- `herold cert {list,show,renew,add-manual}`
- `herold server {reload,status,config-check,version}`
- `herold mail {import,export,inspect <msgid>}`
- `herold import gmail --principal <email> [--archive <path>|--directory <path>] [--locale <tag>] [--dry-run] [--resume <job-id>] [--no-settings] [--no-mail]` — Google Takeout import. Full requirements in `requirements/16-import.md` (REQ-IMPORT-60..65). The Gmail-specific subcommand sits under a generic `herold import <vendor>` namespace so future importers (Outlook PST, Apple Mail mbox, generic Maildir) can extend the same surface without name churn.
- `herold diag {backup,restore,fsck,collect}` (collect = support bundle)

### Ergonomics

- **REQ-ADM-110** CLI commands with side effects take `--yes` or prompt. `--dry-run` wherever meaningful.
- **REQ-ADM-111** `herold diag collect` produces a redacted support bundle (config with secrets masked, last N log lines, metrics snapshot, version info, queue stats). One command, zip output.
- **REQ-ADM-112** Shell completions for bash, zsh, fish generated from the command tree.

## Web UI

Phase 3. Design placeholders here so later work doesn't demand redesign.

- **REQ-ADM-200** Web UI served from the same process (embedded static assets) at `/admin`. Auth-gated.
- **REQ-ADM-201** UI is a SPA that consumes the REST API. No additional backend logic in the UI layer.
- **REQ-ADM-202** Features covered:
  - Principal list / edit / quota.
  - Domain list / add / DKIM rotate / DNS record help (copyable TXT record bodies).
  - Queue inspector (list, filter, retry, hold).
  - DMARC report viewer (aggregates per source; trend graphs).
  - Certificate status.
  - Spam rule list, global Sieve edit, spam training corpus size.
  - Server config (read-only with "edit in file" hint and reload button).
  - Audit log viewer.
  - Stats dashboard (queued, accepted, rejected, rate of delivery).
  - Recent client errors / logs (ring-buffer view per REQ-ADM-230..233; per-request timeline; live-tail toggle).
- **REQ-ADM-203** Self-service panel for users (separate URL `/settings`): change password, set up 2FA, app passwords, forwarding, Sieve vacation, identity management.
- **REQ-ADM-204** UI framework: Svelte 5 + Vite + pnpm, sharing the design system imported from the former tabard repo (Bits UI + Carbon-inspired tokens + IBM Plex). See `docs/design/web/notes/adr-0001-merge-tabard-and-rewrite-admin-ui.md`. Built via the workspace under `web/`; embedded into the herold binary via `internal/webspa/` with a `-tags nofrontend` opt-out for backend-only builds.

## Audit log

The audit log is the security/compliance record of *actor-initiated* actions. It answers "who did what". Routine *system-initiated* mail-flow telemetry (SMTP acceptance, recipient resolution, inbound receipt, webhook dispatch outcomes) is not an audit concern and lives in the System events stream (REQ-ADM-304). The distinguishing axis is the nature of the event — a deliberate or security-relevant action by an identifiable actor — not the `ActorKind` alone.

- **REQ-ADM-300** Every admin action (auth + non-trivial write) MUST produce an audit record: `{timestamp, actor, actor_ip, action, resource, outcome, before, after}` for state changes; `{timestamp, actor, actor_ip, action, resource, outcome}` for reads. The audit stream carries actor-initiated actions — `ActorPrincipal` and `ActorAPIKey` writes and admin operations — plus a bounded allowlist of security-relevant `ActorSystem` events (configuration import, send-policy denial such as `mail.send.forbidden_from`, spam refusal for external-target aliases `smtp.spam_refused`, and recipient-leak detection such as `smtp.phase1_rcpt_leak`). Routine `ActorSystem` mail-flow events MUST NOT be written to the audit log; they belong to REQ-ADM-304.
- **REQ-ADM-301** Audit log is append-only in the metadata store, retention per REQ-STORE-82.
- **REQ-ADM-302** Audit log readable via REST/CLI; exportable to JSON lines for ingestion into external SIEM.
- **REQ-ADM-303** Failed auth attempts MUST be logged separately in an "auth events" stream (for SIEM/fail2ban integration). Auth events are security events: they belong with the audit/security trail, distinct from the operational System events stream (REQ-ADM-304).

## System events

- **REQ-ADM-304** System-initiated operational events — SMTP acceptance (`*.accept`), recipient resolution (`smtp.rcpt.resolve`), inbound receipt (`ses_inbound_received`), webhook dispatch outcomes (`hook.dispatch.*`), and IMAP-import worker lifecycle including the per-account debug stream (REQ-IMAP-IMP-65) — are recorded in a dedicated bounded ring-buffer table, separate from the audit log. Bounded by row-count and age, both configurable; oldest rows evicted as new ones arrive, mirroring the client-log ring (REQ-OPS-206). Read-only via REST/CLI. Excluded from the audit SIEM export (REQ-ADM-302) and from `herold diag backup` by default. This is operational telemetry for diagnosing mail flow, not a security trail.
- **REQ-ADM-305** The admin SPA presents each observability concern as one nav surface with one stated purpose: **Audit** (actor-initiated actions, REQ-ADM-300), **Events** (system-initiated operational telemetry, REQ-ADM-304), **Queue** (live delivery state with management actions — retry/hold/release/delete/flush), and **Message research** (retrospective per-message tracing, REQ-ADM-306 — the surface previously labelled "Research"/"Email research"). Live per-account state (e.g. IMAP-import worker status, REQ-IMAP-IMP-65) is presented as an account-scoped diagnostics panel, not a log surface.
- **REQ-ADM-306** Message research is the retrospective, operator-facing tool that answers "what happened to a given message" end-to-end, for non-technical mail operators. It offers flexible, combinable search filters — sender address, recipient address, date range, and Message-ID. There is no subject filter: the Subject header is message content, not envelope metadata, and never appears in the filters, the timeline, or the API response. A submitted message (EmailSubmission) is one `sent` entry: sender, route (this server, or the external server recorded when the message was sent), and per envelope recipient, Bcc included, a status of `waiting`, `accepted`, `refused`, `canceled` or `unknown` with, where known, the remote server's answer (`reply`) or, where no remote server answered, this server's own explanation (`reason`); its domain scope (REQ-ADM-307) is the sender domain; for a caller who sees it, the copy in Sent and the queue rows of the submission appear in that entry only, while a message that arrived by delivery or mailbox import also keeps its `received` entry. Pages are cut between instants: a page carries every entry sharing its oldest timestamp and may exceed `limit`, and following `next` yields every entry once. Address headers are decoded (RFC 2047) in every entry. Beside these, the endpoint joins three sources into a per-message timeline: (1) received mail from the messages store, carrying the ingest source (`ingest_source`: `smtp`, `imap-import`, `jmap-import`, `imap-append`, `imap-copy`, `mailing-list-archive`, `gmail-import`, empty = not recorded, with `ingest_source_ref` naming the import account or mailing list for the paths that have one), the delivery disposition recorded once at ingest (immutable regardless of later moves; empty means not recorded — a row that predates disposition recording or a write path that does not decide one), every mailbox the message currently sits in (`mailboxes`, each with its Junk attribute), and the spam verdict; (2) the inbound accept / reject / defer trail from the System events stream (REQ-ADM-304), which is the only record of mail rejected or deferred at SMTP time that never became a stored message — the `smtp.accept` entry carries the envelope's `mail_from` and `rcpt_to`; (3) outbound send outcomes from queue history. This is distinct from **Queue**, which is the live operational management view of the outbound pipeline. Message research is admin-scoped and its access is audit-logged (REQ-ADM-300); the surface exposes envelope metadata and disposition only — never message bodies, attachment content, or subject lines. It is subject to the operator domain scope of REQ-ADM-307.
- **REQ-ADM-307** An operator sees only data for the domains they manage. Every observability surface that exposes per-domain mail-flow data — **System events** (REQ-ADM-304), **Queue**, **Message research** (REQ-ADM-306), and the per-domain slice of the **Audit log** (REQ-ADM-300) — filters its results to the caller's managed-domain set, enforced server-side. The authorization model has two roles: a global **super-admin**, who sees all domains and performs server-wide administration (server config, DKIM keys, creating operators), and **domain-scoped operators**, each linked through a principal-to-domain association to the set of domains they manage. A surface MUST fail closed (show nothing) rather than leak cross-domain data if the caller's managed-domain set cannot be resolved. Existing all-or-nothing admins are super-admins. This model is a prerequisite for the domain-scoped surfaces. **[Generalised by `07-access-control.md` (REQ-AC-30/31/12): super-admin becomes `server:superadmin`, domain-scoped operator becomes a `domain:operator` grant, and the principal-to-domain association becomes a grant row. Fail-closed filtering preserved and extended to all resource kinds.]**

## Spam statistics and log

- **REQ-ADM-330** `GET /api/v1/admin/spam-log/stats?days=7|30&tz=<IANA zone>` returns, over the spam log (REQ-FILT-150): totals per outcome and the refused share, counts per day, the ten most frequent sender domains and recipients of messages with a spam verdict, and the distribution of their scores in hundredths. Days are calendar days of `tz` (UTC without it); a window of N days is today and the N-1 days before it. Default 30 days. `recording_since` is the time of the oldest record, whatever the window (null without one).
- **REQ-ADM-331** `GET /api/v1/admin/spam-log` lists the records newest first, filtered by `outcome`, `verdict`, `sender_domain`, `recipient` (address or `@domain`) and optionally the `days`/`tz` window, paged by `limit` (default 50, max 500) and `cursor`.
- **REQ-ADM-332** Both need an administrator. A log read that returns subject lines is audit-logged (REQ-ADM-300) as `admin.spam_log.read`; the dashboard's recent activity leaves these entries out (`GET /api/v1/audit?exclude_action=`), and the audit log lists them. A domain-scoped operator (REQ-ADM-307) sees the records with a recipient in a managed domain, only those recipients, figures computed over those records, and no subject lines (as in REQ-ADM-306). Only a super-admin sees subjects.

## Bug reports

Bug-report bundles (the Android in-app reporter, issue #407; a future browser
reporter) reach the maintainer through the server instead of a mailbox. Four
endpoints on the public listener, all audit-logged (REQ-ADM-300):

- **REQ-ADM-320** `POST /api/v1/bug-reports` accepts a bundle from an
  authenticated end-user credential (session cookie or bearer device token
  carrying `end-user` scope, REQ-AUTH-SCOPE-01) — the same credential kind
  the Suite's self-service surfaces accept. The body is either
  `multipart/form-data` with one part per drop file (`report.json`,
  `report.md`, `logs.txt`, `crash.txt`, `screenshot-N.png`, optional
  `private.json`) or a single `zip` part holding the same entries.
  `report.json` is required; every other part is optional. The server writes
  `<data_dir>/bug-reports/<id>/` holding the submitted files verbatim plus a
  server-written `meta.json` (`principal_id`, `email`, `received_at`, and
  each part's size), and answers `201 {"id": "<id>"}`. Size caps: 8 MiB per
  screenshot, 4 MiB per other part, 20 screenshots, 40 MiB total request
  body; a request over any cap is rejected (413), and a request missing
  `report.json` is rejected (400), before anything is written to disk. A
  part whose name is none of the above is not rejected and does not cause
  the report to be dropped: it is stored under `unknown/<name>` in the drop
  alongside the recognised parts, and a warning is logged, so a client and
  server that have drifted on the part set (issue #420: the Android
  reporter shipped `crash.txt` before the server's allow-list knew it,
  and every report carrying a crash was refused whole) still deliver
  the rest of the report. The recognised-name/screenshot-pattern check and
  the size caps stay: an unrecognised part carries the same 4 MiB cap as
  any other non-screenshot part.
- **REQ-ADM-321** `GET /api/v1/bug-reports` lists every stored report,
  newest first: `id`, `received_at`, `principal_id`, `email` (from
  `meta.json`), and `title` (the first non-blank line of `report.json`'s
  `sketch`), `route` (`report.json`'s `context.route`), `description_entered`,
  and `screenshot_count` (`report.json`'s `descriptionEntered` /
  `screenshotCount`) so a triage tool can render a work list without
  downloading every drop.
- **REQ-ADM-322** `GET /api/v1/bug-reports/{id}` returns the drop as a zip
  archive (the stored files plus `meta.json`), ready for the herold-triage panel
  to extract verbatim into a local drop directory.
- **REQ-ADM-323** `DELETE /api/v1/bug-reports/{id}` removes the drop.
- **REQ-ADM-324** GET (list, by id) and DELETE require the `bug-reports` or
  `admin` scope (REQ-AUTH-SCOPE-01, REQ-AUTH-SCOPE-04); a credential with
  neither is refused with 403. This is the surface the herold-triage panel drives
  with an operator-minted `bug-reports`-scoped API key
  (`herold api-key create --scope bug-reports`), which the maintainer's
  machine uses to list, download, and delete reports without any other
  privilege on the server.

## Bootstrap and DNS assistance

Setting up a mail server correctly has many DNS touch-points (MX, SPF, DKIM TXT, DMARC TXT, MTA-STS record and HTTPS vhost, TLS-RPT, DANE TLSA). The admin tooling reduces the pain:

- **REQ-ADM-310** On domain creation, emit the *exact* DNS records the operator must publish. Copy-paste format for common providers.
- **REQ-ADM-311** `herold diag dns-check <domain>` verifies published DNS against expected values and reports mismatches.
- **REQ-ADM-312** `herold cert status` shows live cert + expiry + ACME account status per hostname.

## Configuration surface

See `09-operations.md` for config file structure; admin API exposes read + live reload but not arbitrary mutation of the config file. Operators edit the file, then trigger reload.

## Out of scope

- Multi-admin concurrency controls (optimistic concurrency via ETag on REST mutate is enough).
- Custom role definitions (the 3 roles from REQ-AUTH-60 are the fixed set). **[Superseded by `07-access-control.md`: authorization is resource grants, not custom global roles; the fixed-3-roles framing no longer holds.]**
- Web-based config file editor in v1.
- Delegated admin with scoped permissions (phase 3). **[Lifted by `07-access-control.md`: delegated scoped admin is now in scope and is exactly the grant model; REQ-ADM-307 was already an instance of it.]**
