# CLAUDE.md (web/)

Working agreement for Claude Code agents touching anything under `web/`.

## What this directory is

`web/` is the herold web workspace: a pnpm monorepo containing the
SPAs herold serves at runtime.

- `web/apps/suite/` — end-user mail / calendar / contacts / chat
  SPA. Mounted at `/` on herold's public listener.
- `web/apps/admin/` — operator admin SPA (Phase 2 of the merge plan;
  does not exist yet). Mounted at `/admin/` on herold's admin
  listener once Phase 2 lands.
- `web/packages/design-system/` — shared design tokens (Carbon-derived
  colour / typography / spacing / motion) and base CSS, consumed by
  both apps.

The matching design docs live at `docs/design/web/`. The folded-in
ADR is `docs/design/web/notes/adr-0001-merge-tabard-and-rewrite-admin-ui.md`.
Pre-import history is preserved in git via the subtree merge; commits
authored before 2026-04-27 still use the historical "tabard" name in
their messages.

## Build, test, run

The repo-root `Makefile` is the source of truth:

- `make build-web` runs `pnpm -C web install --frozen-lockfile` then
  `pnpm -C web build`, producing `web/apps/{admin,suite}/dist/`. A
  follow-up step (`scripts/build-web.sh`) copies the dists into
  `internal/webspa/dist/{admin,suite}/`.
- `make build` runs `make build-web && make build-server`, producing
  the full single-binary release artifact with the SPAs embedded.
- `make build-server` runs `go build ./cmd/herold` (no `-tags
  nofrontend`). It depends on `prep-web`, which copies the tracked
  placeholders from `internal/webspa/placeholder/` into
  `internal/webspa/dist/` if and only if `dist/` is empty -- so a
  fresh checkout that has not run pnpm yet still compiles, and the
  resulting binary serves placeholder index.html shells.
- `make build-server -tags nofrontend` (or directly,
  `go build -tags nofrontend ./cmd/herold`) compiles the backend-
  only variant with no embedded web assets at all.
- `make test-web` runs vitest + Playwright. `make test-server` runs
  `go test -race ./...` (depends on `prep-web` for the same reason
  as `build-server`). `make test` runs both.

Dev loop, web-only:

```bash
pnpm -C web dev --filter @herold/suite   # or --filter @herold/admin
```

Manual dev loop (editing `docs/manual/*.mdoc`):

```bash
make manual                              # serves http://localhost:8000/
```

`make manual` (or `pnpm --filter @herold/manual dev`) builds the
manual to standalone SSR HTML, serves it, watches `docs/manual/`, and
live-reloads the browser on every `.mdoc` save. Pure Node -- no Vite,
no SPA build, no herold binary. See `web/packages/manual/README.md`.

## Admin SPA e2e tests

The admin SPA has a Playwright e2e suite under
`web/apps/admin/tests/e2e/`. It uses `page.route()` for browser-level
request interception (no stub server needed; no Vite proxy restarts
between tests).

Run the full suite (chromium, the default CI lane):

```bash
pnpm --filter @herold/admin test:e2e
```

Install browsers if not present:

```bash
pnpm --filter @herold/admin test:e2e:install
```

Run a single spec file during development:

```bash
pnpm --filter @herold/admin exec playwright test tests/e2e/auth.spec.ts
```

Firefox and WebKit are on-demand only (they are not installed by
`test:e2e:install`). To run them:

```bash
pnpm --filter @herold/admin exec playwright install firefox webkit
pnpm --filter @herold/admin test:e2e:all
```

The suite Vite config (`web/apps/suite/vite.config.ts`) proxies the
herold backend paths (`/api`, `/jmap`, `/.well-known/jmap`,
`/chat/ws`, `/login`, `/oidc`, `/proxy`) at `http://localhost:5173`
so cookies attach to JMAP / chat-WS / login requests as if served
from the same origin. Override `HEROLD_URL` to point at a herold
instance other than `http://localhost:8080`.

## UI changes require puppeteer verification

Vitest + svelte-check are necessary but not sufficient. They cannot
catch CSS layout bugs, drag-event browser quirks, focus traps,
animation glitches, or visual regressions that only surface against
a live ProseMirror / WebSocket / IndexedDB stack. **Any change to a
`.svelte` file or to `src/**/*.{ts,css}` that affects what the user
sees or interacts with MUST be exercised end-to-end via the
puppeteer MCP server** (`mcp__puppeteer__puppeteer_navigate`,
`_click`, `_fill`, `_screenshot`, `_evaluate`) against a running
suite or admin dev server. Capture at least one screenshot of the
new behaviour in the post-fix issue comment so the maintainer can
compare without re-reproducing.

**If the puppeteer MCP server is not in your tool list at the start
of a UI task, pause the implementation, report the missing MCP, and
wait for it to be restored.** Do not ship a UI change with test-only
verification when puppeteer is the documented requirement. Pre-commit
and CI catch type errors and snapshot drift; only the live browser
catches the bugs the maintainer actually files.

#### The `beforeunload` dirty-form dialog stalls the session

When a form holds unsaved changes AND the page has a `beforeunload`
guard registered (e.g. the contacts edit form's dirty-form guard), a
**full-page** unload — `puppeteer_navigate` to a new URL, a reload, or
a tab close — makes Chrome raise the native "Leave site? Changes you
made may not be saved" dialog. The headful MCP browser has nothing to
auto-accept it, so the dialog blocks and the next puppeteer command
hangs (looks like the session froze). Prevent it, in this order:

1. **Navigate within the SPA, not the browser.** Click the app's own
   sidebar / router links instead of `puppeteer_navigate`-to-URL or a
   reload. SPA route changes go through the app's *in-app* unsaved-
   changes guard, never the native dialog.
2. **Clear the dirty state before leaving.** In an autosaving edit view,
   wait for the save indicator to settle to idle; in a create / genuinely
   dirty form, click the app's Save or Cancel so the guard releases.
3. **Neutralize the guard before an unavoidable reload:**
   `mcp__puppeteer__puppeteer_evaluate` with
   `() => { window.onbeforeunload = null }` immediately before the
   navigate/reload. (Reliable when the guard is set via `onbeforeunload`;
   an `addEventListener('beforeunload', … preventDefault)` guard needs a
   capture-phase `stopImmediatePropagation` shim or an app test hook.)

If a native dialog does appear and the session hangs, that is a
"cannot-verify" stall, not a passing run — recover and re-drive rather
than reporting the truncated flow as verified.

Manual loop (the user, on the reserved 8080 / 5173):
`pnpm -C web dev --filter @herold/suite` (or `--filter
@herold/admin`) starts Vite at `http://localhost:5173/` (suite) or
`http://localhost:5174/` (admin). The Vite proxy forwards JMAP /
chat-WS / login to a herold backend at `http://localhost:8080/` —
the user starts that backend manually with their own quickstart
config. Subagents must NOT use this loop; they spin up their own
ephemeral instance via `scripts/dev-instance.sh` (see below).

### Subagent ephemeral instances (REQUIRED)

The user's manual herold instance owns ports `8080` (backend) and
`5173` (Vite). **Subagents MUST NEVER bind those ports.** Every
agent-driven puppeteer flow runs against its own ephemeral instance
spun up by `scripts/dev-instance.sh`, which seeds a fresh tempdir
and lets the kernel pick free ports for both the backend and Vite.

Standard agent flow:

```bash
# Start a fresh instance in the foreground; capture its URLs.
scripts/dev-instance.sh start | tee /tmp/instance.env
# tee'd stdout shape:
#   INSTANCE=<hex>
#   STATE_DIR=/tmp/herold-instances/<hex>
#   BACKEND_URL=http://127.0.0.1:<port>
#   ADMIN_URL=http://127.0.0.1:<port>
#   SUITE_URL=http://127.0.0.1:<port>
#   IMAP_ADDR=127.0.0.1:<port>
#   SMTP_ADDR=127.0.0.1:<port>
#   SMTP_SUBMISSION_ADDR=127.0.0.1:<port>
#   ADMIN_TOTP_SECRET=<base32>

# Drive the puppeteer flow against $SUITE_URL above.
# When done, kill the start invocation — the EXIT trap tears down.
```

### Admin SPA login recipe (cookie/browser sessions)

Admin-gated views require a live `session_elevations` record. The seeded
admin principal has TOTP enrolled by `dev enroll-admin-totp` during
`scripts/dev-instance.sh start`; the base32 secret is in `ADMIN_TOTP_SECRET`
from the start output (and in `$STATE_DIR/admin-totp-secret.txt`).

Complete puppeteer sequence:

1. Navigate to `$ADMIN_URL` — the admin SPA login page.
2. Sign in as `admin@example.local` with password `testpass123...` (the
   three trailing dots are part of the password, not an ellipsis).
3. Compute a live TOTP code:
   ```bash
   TOTP_CODE=$($HEROLD_BIN dev gen-totp-code --secret "$ADMIN_TOTP_SECRET")
   # or, if oathtool is available:
   TOTP_CODE=$(oathtool --totp --base32 "$ADMIN_TOTP_SECRET")
   ```
4. POST the code to complete step-up (sets the `session_elevations` record):
   ```bash
   curl -s -X POST "$ADMIN_URL/api/v1/auth/step-up" \
     -H "Content-Type: application/json" \
     -b cookies.txt -c cookies.txt \
     -d "{\"totp_code\":\"$TOTP_CODE\"}"
   ```
   The puppeteer flow can also click the TOTP prompt in the SPA and fill the
   code field rather than using curl — either approach works once the session
   cookie is established.
5. Navigate to an admin-gated view (e.g. Audit at `$ADMIN_URL/#/audit`).

The `herold dev gen-totp-code --secret <base32>` subcommand is always
available via `$HEROLD_BIN` and does not require `oathtool`.

When invoked from a Claude `Bash run_in_background` task, the agent
captures the task's stdout (URLs appear as the first eight lines)
and tears the instance down by calling `TaskStop` on the same task,
or by running `scripts/dev-instance.sh stop <id>` explicitly.

The seed always provisions:

- domain `example.local`
- principals `admin@example.local`, `alice@example.local`,
  `filip@example.local`, `bob@example.local`
- an active DKIM key for `example.local`, so the queue delivers local
  mail such as the identity verification code
- the alias `filip-route@example.local` for filip, for a second identity
  next to the synthesised default one
- password (all four): `testpass123...` — the three trailing dots
  are part of the password, not an ellipsis
- a two-minute `[server.auth] oauth2_access_token_ttl` (re #358), so the
  Android OAuth2 client's refresh path is exercised by real token
  expiry within one verification session instead of only by deleting
  the access token's API-key row through the self-service API

These are dev-only credentials in an ephemeral SQLite store; not
secrets, not deployed, never persisted between runs.

### Deterministic classifier fake (categorisation, LLM transparency)

Every dev instance builds `heroldfakeclassify`
(`internal/testfakes/fakeclassify`) and wires it into the generated
`system.toml` as a `[[plugin]]` of type `classifier` — no LLM endpoint,
no Ollama, no operator opt-in needed. The herold server spawns it over
stdio JSON-RPC like any real plugin. It answers `mail.classify` from
fixed, case-insensitive subject-substring rules, first match wins:

- `+spam` — verdict spam, confidence 0.97, no category.
- `+promo` — verdict ham, category `promotions`.
- `+updates` — verdict ham, category `updates`.
- anything else — verdict ham, category `primary`.

A delivered mail with `+promo` in the subject therefore lands with the
`$category-promotions` keyword, and `Email/llmInspect` (see
`internal/protojmap/llmtransparency`) returns a non-empty record for it —
enough to exercise the Suite/Android "why is this here" transparency view
against a fresh instance without a real LLM.

### Optional flags: external submission and sub-accounts

Two environment variables, set before `scripts/dev-instance.sh start`,
gate additional seeding for flows that need an external SMTP smart
host or a separated identity:

- **`HEROLD_DEV_EXTERNAL_SUBMISSION=1`** builds and starts
  `heroldfakesmtp` (a fake SMTP submission sink,
  `internal/testfakes/fakesmtp`) and `heroldfakeidp` (a fake OAuth2
  token endpoint), enables `[server.external_submission]`, registers
  `gmail`/`m365`/`fakeidp` OAuth providers pointed at the fake IdP, and
  seeds four foreign-domain (`foreign.example`) JMAP identities for
  alice via `herold dev seed-external-identities --sink-addr`
  (`internal/admin/cmd_dev.go`). Of those, **`alice-work@foreign.example`**
  (identity id `800002`) carries external-submission configuration
  pointing at the live sink, so `EmailSubmission/set` from that
  identity — as plain non-admin alice, no separation needed — relays
  through the sink. The start output prints:
  - `FAKESMTP_HTTP_ADDR=127.0.0.1:<port>` — the sink's status API:
    - `GET /messages` — JSON array of envelope records (`mail_from`,
      `rcpt_to`, `auth_mechanism`, `auth_identity`, `over_tls`); add
      `?raw=1` for a base64 `raw` field per record.
    - `GET /messages/{n}/raw` — the nth recorded message's raw RFC 5322
      bytes verbatim (`n` is 1-based, in recording order; 404 out of
      range), for asserting on headers, MIME structure and attachments
      rather than just the envelope.
    - `GET /count` — `{"count": N}`.
  - `FAKESMTP_SUBMITTING_IDENTITIES=alice-work@foreign.example` — the
    identity to drive `EmailSubmission/set` with.
- **`HEROLD_DEV_SUB_ACCOUNTS=1`** additionally seeds a separable
  identity for alice (`vorsitz@classic-computing.example`, id `800101`)
  ready to exercise the Suite's "Separate this identity" action via
  `herold dev seed-separable-identity`. Combined with
  `HEROLD_DEV_EXTERNAL_SUBMISSION=1` (so `--sink-addr` is passed), the
  separated identity's own external-submission config also points at
  the live sink — see
  `web/apps/suite/tests/e2e-live/sub-account-external-submission.spec.ts`.

On an instance started without `HEROLD_DEV_EXTERNAL_SUBMISSION=1`,
`EmailSubmission/set` from any foreign-domain identity is refused
(`forbiddenFrom`) — no submission path is configured, which is the
expected default.

### Remote images: internalize vs passthrough (issue #443)

Every instance seeds one message into `bob@example.local`'s INBOX
carrying a remote `<img src>` (served by the same fake origin as the
RFC 8058 unsubscribe endpoint above). By default the instance runs in
`internalize` mode — the same default production uses — so the
delivery-time fetcher replaces that `<img src>` with a fetched,
inline `cid:` attachment before the client ever sees it. **Without
`--external-images-passthrough`, no remote image URL ever reaches
the client: a placeholder or an already-internalized image proves
nothing about the blocked-remote-images bar or its "show images"
accept path, because that surface only gates a live http(s)
reference the client never receives in the default mode.**

Pass `--external-images-passthrough` to `scripts/dev-instance.sh
start` to run the instance with `[external_images] mode =
"passthrough"` instead: the fetcher leaves the seeded message's
`<img src>` untouched, so `bob@example.local`'s INBOX message is the
one place in a dev instance where the blocked-remote-images bar and
its accept path are actually reachable and drivable end to end. The
`start` output's `EXTERNAL_IMAGES_MODE` line reports which mode the
running instance is in.

**How far the accept path goes locally.** With the flag, the bar
appears and "Load images" sets the right proxied URL
(`/proxy/image?url=...`). The fetch that follows is then refused: the
image proxy installs its SSRF guard with no options
(`netguard.ControlContext()` in `internal/protoimg`), unlike the
external-image fetcher's guard, which takes `AllowPrivate` — so a
loopback-hosted fake origin is blocked and the server logs
`protoimg.fetch_failed ... netguard: target address is in a blocked
range (loopback 127.0.0.1)`. The image does not render. **That
refusal is the documented local limit, not a defect**: the proxy is
reached with mail-supplied URLs, so it stays closed to private
addresses. Verify the bar, the blocked attribute and the proxied URL
locally; the rendering half of the accept path is exercisable only
against a real remote origin.

Cleanup discipline:

- `scripts/dev-instance.sh list` shows every live instance.
- `scripts/dev-instance.sh gc` removes tempdirs whose pids are dead
  — agents should run it once at the start of a session if they
  suspect stale state.
- The script also accepts `--detach` for cases where the agent must
  exit before the instance dies; in that mode the agent owns the
  teardown contract via `stop <id>`.

These are dev-only credentials in a local SQLite store; they are
not secrets and are not deployed anywhere. Use them to drive the
SPA past the sign-in screen during UI verification.

## House rules

- No build pipeline state checked in to `web/apps/*/dist/` or
  `internal/webspa/dist/{admin,suite}/`. Both trees are gitignored
  build output. The Vite-produced artefacts live in
  `web/apps/*/dist/`; `scripts/build-web.sh` mirrors them to
  `internal/webspa/dist/` for the `//go:embed` directive. Placeholder
  source (used by `make prep-web` when no real build has run) lives
  under `internal/webspa/placeholder/`.
- The `nofrontend` build tag must keep working. Anything that imports
  `internal/webspa` must compile against either `embed_default.go` or
  `embed_stub.go` (`go test -tags nofrontend ./...` is a CI lane).
- npm package namespace is `@herold/*`. Workspace packages must use
  the `workspace:*` protocol, never floating versions.
- The suite is content-blind on the wire — it never sends or stores
  message bodies, addresses, or search queries unencrypted to anything
  other than the same-origin herold backend.
- Same-origin deployment is the production posture
  (`docs/design/web/00-scope.md` defaults,
  `docs/design/web/architecture/01-system-overview.md` § Bootstrap).
  Cross-origin deployment is not supported.

## Patterns to avoid

- **`$effect` reading and writing the same `$state` cell loops.** A
  Svelte 5 `$effect` registers everything it reads as a dependency.
  If the body then writes one of those reads — directly or transitively
  via a store action that mutates `$state` — the effect re-runs, writes
  again, re-runs, ad infinitum. We hit this three times this session
  (`MailView` inbox load, `ThreadReader` thread load, `App.svelte`
  mailbox prime). The fix is `untrack(() => ...)` around the side-effect:

  ```ts
  $effect(() => {
    if (auth.status === 'ready') {
      untrack(() => {
        if (mail.mailboxes.size === 0) void mail.loadMailboxes();
      });
    }
  });
  ```

  Whenever a route or auth-state effect kicks off async work that
  eventually writes back into the store, wrap the write in `untrack`.
  The effect's intended deps (`auth.status`, the route prop) stay
  tracked; the side-effect's reads do not.

- **Idempotent `loadFoo` cells must serve fresh state when stale.**
  Caching by status (`'ready'`) is fine for the original load, but
  pair it with a refresh path that bypasses the cache (e.g.
  `refreshThread`). Sync handlers should call the refresh, not the
  load, so cached views update without a route remount.

## Suite test stack

`web/apps/suite/` ships vitest + happy-dom + `@testing-library/svelte`
+ `@testing-library/jest-dom`. New code must land with tests:

- Pure helpers (formatters, parsers, validators): plain vitest.
- State stores (`*.svelte.ts`): test their public surface, mock
  singleton dependencies with `vi.mock`. Prefer extracting pure
  helpers and exporting a small `_internals_forTest` namespace over
  driving the full singleton.
- Components: render via `@testing-library/svelte`, assert with the
  jest-dom matchers (`toBeInTheDocument`, `toHaveAttribute`, ...).
- The `test` script is `vitest run`; `test:watch` for development;
  `test:coverage` for v8 coverage. CI runs `test` automatically on
  every PR via the existing `pnpm --dir web run test` lane.

## Brand

The product is "herold". User-facing strings (HTML titles, page
headers, web manifest `name`) say "Herold". The directory
`web/apps/suite/` is named for content (the suite of consumer
apps), not a brand. The pre-import "tabard" name survives only in
git history, in the merge plan filename, and in the ADR filename;
new code does not introduce it.

## German strings use real umlauts

German user-facing text must use the actual characters ä/ö/ü/Ä/Ö/Ü
and ß — never the ASCII transliterations ae/oe/ue/Ae/Oe/Ue/ss. The
repo is UTF-8 throughout, so type the umlaut. This applies to the
i18n catalogue (`web/apps/suite/src/lib/i18n/de.ts`), any future
German catalogue, and German content in `.svelte` literals, error
messages, comments shown to users, READMEs, and docs.

This regression has shipped to the UI more than once (`Aendern` for
`Ändern`; a privacy-confirm body full of
`angehaengt`/`Empfaenger`/`unterstuetzen`/`Identitaet`), so verify
deliberately rather than trusting that it was done right:

- After editing German strings, grep the file for
  `(ae|oe|ue|Ae|Oe|Ue|ss)` inside any reader-visible value and
  replace each transliteration with the proper character before
  committing.
- `ss` is legitimate in many words (*Wasser*, *muss*, *dass*) — use
  grammar judgement, not blanket replacement. The test is "would
  Duden write `ß` here?"; if yes, write `ß`.
