#!/usr/bin/env bash
# scripts/dev-instance.sh
#
# Spin up a per-agent ephemeral herold instance on kernel-picked
# ports so subagent puppeteer flows do not collide with the user's
# manual session on 8080 / 5173.
#
# The instance lives in a fresh tempdir under $HEROLD_INSTANCES_DIR
# (default /tmp/herold-instances/), is seeded by re-running the
# bootstrap CLI and a small set of admin REST calls, and is torn
# down by `dev-instance.sh stop <id>` (or by the EXIT trap when the
# `start` invocation is killed).
#
# Subcommands:
#   start [--detach] [--external-images-passthrough]
#       Provision a fresh instance. Foreground mode (default) blocks
#       until SIGINT/SIGTERM, then tears down. --detach forks the
#       supervisor and prints a state file path before exiting.
#
#       --external-images-passthrough sets [external_images] mode =
#       "passthrough" for this instance instead of the default
#       "internalize" (issue #443).
#
#       WITHOUT THIS FLAG, NO REMOTE IMAGE URL EVER REACHES THE
#       CLIENT. internalize is the default in this script and in
#       production: the delivery-time fetcher already replaced every
#       remote <img src> with either an inline cid: attachment (fetch
#       succeeded) or the internalize placeholder data URI (fetch
#       failed) before Email/get ever runs, so a default instance's
#       client never sees a live http(s) image reference to gate.
#       Seeing a placeholder image on a default instance proves
#       NOTHING about the blocked-remote-images bar or its "show
#       images" accept path -- that surface only exists to gate a
#       passthrough-mode message, and only an instance started with
#       this flag has one. Every instance, with or without the flag,
#       seeds bob@example.local's INBOX with one message carrying a
#       remote image (via the fake origin below), so each mode
#       demonstrates its own behaviour: the default instance shows
#       the internalized image, the flagged instance shows the
#       blocked-images bar over the untouched remote URL.
#
#       On success, the foreground caller sees these lines on stdout
#       (one key=value per line, in this order, before any tail-style
#       log forwarding):
#
#           INSTANCE=<id>
#           STATE_DIR=<absolute path>
#           BACKEND_URL=http://127.0.0.1:<port>
#           ADMIN_URL=http://127.0.0.1:<port>
#           SUITE_URL=http://127.0.0.1:<port>
#           IMAP_ADDR=127.0.0.1:<port>
#           SMTP_ADDR=127.0.0.1:<port>
#           SMTP_SUBMISSION_ADDR=127.0.0.1:<port>
#           ADMIN_TOTP_SECRET=<base32>  (admin TOTP secret for step-up elevation)
#           FAKEGCAL_URL=http://127.0.0.1:<port>  (fake Google OAuth + Calendar
#               API, issue #574; GET <url>/_events lists the stored events;
#               the calendar-google plugin and the Google Calendar OAuth
#               client row already point at it. The account
#               user@gmail.example holds two calendars with events, recurring
#               ones among them: connect from the Suite (consent is
#               auto-approved) and the import runs at once; a switched
#               calendar and a disconnect take effect at once too.
#               HEROLD_DEV_NO_GCAL_CLIENT=1
#               omits the client row to exercise the unconfigured state)
#           FAKERELEASES_URL=http://127.0.0.1:<port>/herold/herold/releases
#               (fake releases API, issue #583; publishes android-v99.0.0
#               which GET /api/v1/android/update serves once [android_update]
#               has polled it)
#           OAUTH2_CLIENT_ID=<client_id>  (the native-client OAuth2 registration
#               the Android app signs in with; redirect
#               com.netzhansa.herold:/oauth2/callback)
#           FAKESMTP_HTTP_ADDR=127.0.0.1:<port>  (only with HEROLD_DEV_EXTERNAL_SUBMISSION=1;
#               the fake SMTP sink's GET /messages, GET /count, GET
#               /messages/{n}/raw, GET /messages?raw=1 status API)
#           FAKESMTP_SUBMITTING_IDENTITIES=<email>  (only with HEROLD_DEV_EXTERNAL_SUBMISSION=1;
#               the seeded identity whose external-submission config
#               points at the sink above)
#           FAKEFCM_HTTP_ADDR=127.0.0.1:<port>  (fake FCM's GET/DELETE /messages status API)
#           FAKE_UNSUBSCRIBE_URL=https://127.0.0.1:<port>  (fake RFC 8058
#               one-click origin, issue #412; append /ok or /fail to a
#               seeded message's List-Unsubscribe header to drive
#               Email/unsubscribe's success/failure paths, GET/DELETE
#               .../requests to inspect/clear recorded POSTs; the same
#               origin also serves the remote-image fixture below at
#               .../image.png)
#           FAKE_APP_ORIGIN=http://127.0.0.1:<port>  (fake herold app,
#               issue #522, REQ-APP-70/71; registered, approved and
#               enabled for alice@example.local, whose INBOX holds the
#               two-message thread "Old computers to give away"; its
#               thread actions are open-url, notice, reject, fail and
#               slow; GET/DELETE .../requests inspects/clears recorded
#               invocations)
#           FAKE_APP_ID=<id>  (the fake app's id in the apps table)
#           EXTERNAL_IMAGES_MODE=internalize|passthrough  (issue #443;
#               "internalize" unless --external-images-passthrough was
#               given -- see the flag's warning above before treating a
#               placeholder image as evidence of anything)
#
#       After that line block the script keeps running (so the EXIT
#       trap can clean up); kill the script to tear down.
#
#   stop <id>
#       Read the state file, SIGTERM both pids (vite, herold), wait
#       up to 5 s, then SIGKILL stragglers and rm -rf the tempdir.
#
#   list
#       One line per instance: <id>  <suite_url>  <backend_url>  <age>
#
#   gc
#       Sweep $HEROLD_INSTANCES_DIR for tempdirs whose pids are dead
#       and remove them.
#
# Reserved ports: 8080 and 5173 are reserved for the user's manual
# testing session. This script never binds them — it relies on
# herold's port=0 + port_report_file feature and Vite's --port 0
# kernel-picked allocation.
#
# Requires: bash 4+, jq, lsof, curl. Pure POSIX-friendly tooling
# otherwise. Assumes the herold binary at $HEROLD_BIN (default
# ./bin/herold relative to the repo root) is freshly built.

set -euo pipefail

# ── configuration knobs ──────────────────────────────────────────────
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
INSTANCES_DIR="${HEROLD_INSTANCES_DIR:-/tmp/herold-instances}"
HEROLD_BIN="${HEROLD_BIN:-$REPO_ROOT/bin/herold}"
SEED_PASSWORD="${HEROLD_SEED_PASSWORD:-testpass123...}"
SEED_DOMAIN="${HEROLD_SEED_DOMAIN:-example.local}"
# The native-client OAuth2 registration the Android app signs in with
# (issue #199 registry, REQ-AND-AUTH-01/02). Same client_id and redirect
# an operator registers on a production instance.
OAUTH2_CLIENT_ID="${HEROLD_OAUTH2_CLIENT_ID:-herold-android}"
OAUTH2_REDIRECT_URI="${HEROLD_OAUTH2_REDIRECT_URI:-com.netzhansa.herold:/oauth2/callback}"
# Principals to provision: "<localpart>:<flag>" where flag is "admin"
# or "user". The first listed admin is created via `bootstrap`; the
# rest go through `principal create`.
SEED_PRINCIPALS=(
    "admin:admin"
    "alice:user"
    "filip:user"
    "bob:user"
)
READY_TIMEOUT="${HEROLD_READY_TIMEOUT:-30}"

# ── small utilities ──────────────────────────────────────────────────
die() { echo "dev-instance: $*" >&2; exit 1; }
log() { echo "dev-instance: $*" >&2; }

require_cmd() {
    command -v "$1" >/dev/null 2>&1 || die "missing required command: $1"
}

new_instance_id() {
    # 12 hex chars of /dev/urandom — collision-resistant per host
    if command -v xxd >/dev/null 2>&1; then
        head -c 6 /dev/urandom | xxd -p
    else
        od -An -tx1 -N6 /dev/urandom | tr -d ' \n'
    fi
}

state_file_for() {
    printf '%s/%s/.state\n' "$INSTANCES_DIR" "$1"
}

# wait_for_file PATH TIMEOUT_SECONDS — polls until the file exists.
wait_for_file() {
    local path="$1" deadline=$(( $(date +%s) + ${2:-30} ))
    while [ ! -s "$path" ]; do
        [ "$(date +%s)" -ge "$deadline" ] && return 1
        sleep 0.1
    done
    return 0
}

# wait_for_http URL TIMEOUT_SECONDS — polls until URL responds with
# any HTTP status (i.e., the listener is accepting connections).
wait_for_http() {
    local url="$1" deadline=$(( $(date +%s) + ${2:-30} ))
    while ! curl -s -o /dev/null -w '%{http_code}' "$url" 2>/dev/null | grep -q '^[0-9][0-9][0-9]$'; do
        [ "$(date +%s)" -ge "$deadline" ] && return 1
        sleep 0.2
    done
    return 0
}

# read_report_key FILE KEY — extract a KEY=VALUE line from a flat
# key=value report file written by heroldfakeidp / heroldfakesmtp.
read_report_key() {
    local file="$1" key="$2"
    grep "^${key}=" "$file" | cut -d= -f2-
}

# read_port_from_report STATE_DIR LISTENER_NAME — extract a single
# `address` field from the herold port_report_file by listener name.
read_port_from_report() {
    local report="$1/ports.toml" name="$2"
    [ -s "$report" ] || die "port report file missing: $report"
    awk -v name="$name" '
        /^\[\[listener\]\]/ { in_block=1; cur_name=""; cur_addr=""; next }
        in_block && /^name *= */ { sub(/^name *= */, ""); gsub(/"/, ""); cur_name=$0 }
        in_block && /^address *= */ {
            sub(/^address *= */, ""); gsub(/"/, ""); cur_addr=$0
            if (cur_name == name) { print cur_addr; exit 0 }
        }
    ' "$report"
}

addr_to_url() {
    # Convert "127.0.0.1:34521" → "http://127.0.0.1:34521"
    printf 'http://%s\n' "$1"
}

# ── seeding ──────────────────────────────────────────────────────────

# Render system.toml into TARGET_DIR, with all listener ports = 0 and
# port_report_file pointing at TARGET_DIR/ports.toml.
write_system_toml() {
    local dir="$1"
    # external_images_mode: "" (default, sysconfig's own zero value is
    # "internalize") or "passthrough" -- see cmd_start's
    # --external-images-passthrough flag (issue #443).
    local external_images_mode="${2:-}"
    local cert="$dir/data/admin.crt"
    local key="$dir/data/admin.key"
    cat > "$dir/system.toml" <<EOF
# Generated by scripts/dev-instance.sh — DO NOT EDIT BY HAND.
# Per-instance ephemeral config; tempdir is rm -rf'd on teardown.

[server]
hostname = "mail.example.local"
data_dir = "$dir/data"
shutdown_grace = "1s"
port_report_file = "$dir/ports.toml"
${PUBLIC_BASE_URL_LINE}

[server.admin_tls]
source = "file"
cert_file = "$cert"
key_file  = "$key"

[server.storage]
backend = "sqlite"

[server.storage.sqlite]
path = "$dir/data/herold.sqlite"

[[listener]]
name = "smtp-relay"
address = "127.0.0.1:0"
protocol = "smtp"
tls = "none"

[[listener]]
name = "smtp-submission"
address = "127.0.0.1:0"
protocol = "smtp-submission"
tls = "starttls"
auth_required = true
cert_file = "$cert"
key_file  = "$key"

[[listener]]
name = "imap"
address = "127.0.0.1:0"
protocol = "imap"
tls = "starttls"
cert_file = "$cert"
key_file  = "$key"

[[listener]]
name = "public"
address = "127.0.0.1:0"
protocol = "http"
kind = "public"
tls = "none"

[[listener]]
name = "admin"
address = "127.0.0.1:0"
protocol = "http"
kind = "admin"
tls = "none"

# Herold serves only API surfaces in dev-instance mode; the SPA is
# served by the Vite dev server on \$SUITE_URL. We leave asset_dir
# unset so herold falls back to the binary's embedded SPA — agents
# never load BACKEND_URL/ in the browser, so the placeholder is fine.
[server.suite]
enabled = true

# The instance answers over plain HTTP. A browser treats
# http://localhost as a secure origin and returns Secure cookies there,
# but the Android emulator reaches the host as 10.0.2.2, which is not a
# localhost origin: Chrome drops a Secure cookie set over that
# connection, and the /oauth2/authorize login form's double-submit CSRF
# cookie never comes back. Clearing the flag here keeps the
# authorization-code flow drivable from the emulator; production serves
# over TLS and keeps the secure-by-default policy.
[server.ui]
secure_cookies = false
# HEROLD_DEV_OIDC_AUTO_REDIRECT=1: the sign-in page goes straight to the
# only OIDC provider (with HEROLD_DEV_OIDC_AUTOPROVISION=1 that is
# fakeoidc); the password form is at /?signin=password.
oidc_auto_redirect = $([ -n "${HEROLD_DEV_OIDC_AUTO_REDIRECT:-}" ] && echo true || echo false)

# The Android client's OAuth2 refresh path (re #358) is exercised by
# real token expiry rather than deleting the access token's API-key row
# through the self-service API: a two-minute access-token lifetime
# forces a refresh grant within one verification session.
[server.auth]
oauth2_access_token_ttl = "2m"

# Snooze wakes are swept every 5 s (the configuration floor) so a snooze
# flow completes inside one verification session. HEROLD_DEV_SNOOZE_POLL
# overrides it.
[server.snooze]
poll_interval = "${HEROLD_DEV_SNOOZE_POLL:-5s}"

[observability]
metrics_bind = "127.0.0.1:0"

# Two-sink dev logging: human-readable console on stderr for the
# terminal that holds the dev-instance, and an append-only debug
# JSON file under <datadir>/herold.jsonl for retroactive triage.
# Relative paths resolve against [server] data_dir, so the JSON log
# follows the tempdir lifetime of this instance automatically.
[[log.sink]]
target = "stderr"
format = "console"
level  = "info"
activities = { deny = ["poll", "access"] }

[[log.sink]]
target = "herold.jsonl"
format = "json"
level  = "debug"
EOF

    # Always generate an ephemeral 32-byte AES data key. It is never
    # persisted across restarts and enables credential-sealing features
    # (IMAP-import passwords, external-submission SMTP credentials) in
    # every dev instance without extra flags.
    local data_key_file="$dir/data/data_key.hex"
    openssl rand -hex 32 > "$data_key_file"
    cat >> "$dir/system.toml" <<EOF

[server.secrets]
data_key_ref = "file:$data_key_file"
EOF

    # [external_images] mode (issue #443). Written only when the caller
    # asked for passthrough; omitting the key otherwise leaves
    # sysconfig's own default ("internalize") in force, so a plain
    # `dev-instance.sh start` keeps exercising the mode production
    # runs in. [external_images.network] (allow_private, allowed_ports,
    # extra_ca_file) is appended separately below once the fake origin
    # is running.
    if [ -n "$external_images_mode" ]; then
        cat >> "$dir/system.toml" <<EOF

[external_images]
mode = "$external_images_mode"
EOF
        log "appended [external_images] mode=$external_images_mode to system.toml"
    fi

    # Optional: enable the attachment-share offload feature for puppeteer
    # verification. public_base_url must be https to pass config
    # validation; a placeholder host is fine for UI flows (the suite only
    # embeds the returned URL as a string). HEROLD_DEV_SHARE_BASE_URL
    # overrides the placeholder.
    if [ -n "${HEROLD_DEV_ATTACHMENT_SHARES:-}" ]; then
        cat >> "$dir/system.toml" <<EOF

[server.attachment_shares]
enabled = true
public_base_url = "${HEROLD_DEV_SHARE_BASE_URL:-https://mail.example.local}"
EOF
    fi

    # Optional: enable external-submission (SMTP relay for external-domain
    # identities) for puppeteer verification. The data key is always
    # generated above; this block just enables the submission feature.
    if [ -n "${HEROLD_DEV_EXTERNAL_SUBMISSION:-}" ]; then
        cat >> "$dir/system.toml" <<EOF

[server.external_submission]
enabled = true
EOF
    fi
}

# start_fake_servers DIR — build heroldfakeidp and heroldfakesmtp into
# DIR/bin/, start them, and wait for their report files. Sets these
# globals for the caller:
#   FAKEIDP_PID  FAKESMTP_PID
#   FAKEIDP_AUTH_URL  FAKEIDP_TOKEN_URL
#   FAKEIDP_CLIENT_ID  FAKEIDP_CLIENT_SECRET
#   FAKESMTP_SMTP_ADDR  FAKESMTP_HTTP_ADDR
#
# Called only when HEROLD_DEV_EXTERNAL_SUBMISSION is set.
FAKEIDP_PID=""
FAKESMTP_PID=""
FAKEIDP_AUTH_URL=""
FAKEIDP_TOKEN_URL=""
FAKEIDP_CLIENT_ID=""
FAKEIDP_CLIENT_SECRET=""
FAKESMTP_SMTP_ADDR=""
FAKESMTP_HTTP_ADDR=""

start_fake_servers() {
    local dir="$1"
    local fakeidp_bin="$dir/bin/heroldfakeidp"
    local fakesmtp_bin="$dir/bin/heroldfakesmtp"
    mkdir -p "$dir/bin"

    log "building heroldfakeidp"
    ( cd "$REPO_ROOT" && go build -o "$fakeidp_bin" ./cmd/heroldfakeidp ) \
        >"$dir/logs/build-fakeidp.log" 2>&1 \
        || { cat "$dir/logs/build-fakeidp.log" >&2; die "go build ./cmd/heroldfakeidp failed"; }

    log "building heroldfakesmtp"
    ( cd "$REPO_ROOT" && go build -o "$fakesmtp_bin" ./cmd/heroldfakesmtp ) \
        >"$dir/logs/build-fakesmtp.log" 2>&1 \
        || { cat "$dir/logs/build-fakesmtp.log" >&2; die "go build ./cmd/heroldfakesmtp failed"; }

    local fakeidp_report="$dir/fakeidp.report"
    log "starting heroldfakeidp"
    "$fakeidp_bin" --report-file "$fakeidp_report" \
        >>"$dir/logs/fakeidp.log" 2>&1 &
    FAKEIDP_PID=$!

    if ! wait_for_file "$fakeidp_report" 10; then
        kill "$FAKEIDP_PID" 2>/dev/null || true
        die "fake IdP did not write report within 10s; see $dir/logs/fakeidp.log"
    fi
    FAKEIDP_AUTH_URL=$(read_report_key "$fakeidp_report" auth_url)
    FAKEIDP_TOKEN_URL=$(read_report_key "$fakeidp_report" token_url)
    FAKEIDP_CLIENT_ID=$(read_report_key "$fakeidp_report" client_id)
    FAKEIDP_CLIENT_SECRET=$(read_report_key "$fakeidp_report" client_secret)

    local fakesmtp_report="$dir/fakesmtp.report"
    log "starting heroldfakesmtp"
    "$fakesmtp_bin" --report-file "$fakesmtp_report" \
        >>"$dir/logs/fakesmtp.log" 2>&1 &
    FAKESMTP_PID=$!

    if ! wait_for_file "$fakesmtp_report" 10; then
        kill "$FAKESMTP_PID" "$FAKEIDP_PID" 2>/dev/null || true
        die "fake SMTP did not write report within 10s; see $dir/logs/fakesmtp.log"
    fi
    FAKESMTP_SMTP_ADDR=$(read_report_key "$fakesmtp_report" smtp_addr)
    FAKESMTP_HTTP_ADDR=$(read_report_key "$fakesmtp_report" http_addr)

    log "fake IdP running: auth_url=$FAKEIDP_AUTH_URL client_id=$FAKEIDP_CLIENT_ID"
    log "fake SMTP running: smtp=$FAKESMTP_SMTP_ADDR status=http://$FAKESMTP_HTTP_ADDR"
}

# start_fake_app DIR — build heroldfakeapp into DIR/bin/, start it, and
# wait for its report file. Sets these globals for the caller:
#   FAKEAPP_PID  FAKE_APP_ORIGIN
#
# Started unconditionally (issue #522, REQ-APP-71) so every dev instance
# has an app whose thread actions the Suite can invoke. The fake answers
# over plain HTTP on 127.0.0.1, which [server.apps]
# allowed_insecure_origins admits; the slow extension waits past the
# instance's invoke_timeout so the appUnavailable path is reachable.
FAKEAPP_PID=""
FAKE_APP_ORIGIN=""
FAKE_APP_ID=""

start_fake_app() {
    local dir="$1"
    local bin="$dir/bin/heroldfakeapp"
    mkdir -p "$dir/bin"
    log "building heroldfakeapp"
    ( cd "$REPO_ROOT" && go build -o "$bin" ./cmd/heroldfakeapp ) \
        >"$dir/logs/build-fakeapp.log" 2>&1 \
        || { cat "$dir/logs/build-fakeapp.log" >&2; die "go build ./cmd/heroldfakeapp failed"; }

    local report="$dir/fakeapp.report"
    log "starting heroldfakeapp"
    "$bin" --report-file "$report" --slow-delay 20s \
        >>"$dir/logs/fakeapp.log" 2>&1 &
    FAKEAPP_PID=$!
    if ! wait_for_file "$report" 10; then
        kill "$FAKEAPP_PID" 2>/dev/null || true
        die "fake app did not write report within 10s; see $dir/logs/fakeapp.log"
    fi
    FAKE_APP_ORIGIN=$(read_report_key "$report" origin)
    log "fake app running: $FAKE_APP_ORIGIN"
}

# register_fake_app DIR ADMIN_URL API_KEY — register the fake app through
# the admin CLI, hand the fake the signing secret herold generated,
# approve the reviewed manifest digest, enable the app for
# alice@$SEED_DOMAIN and seed her app-action thread (REQ-APP-71). Sets
# FAKE_APP_ID.
register_fake_app() {
    local dir="$1" admin_url="$2" api_key="$3"
    local out
    out=$(HEROLD_API_KEY="$api_key" "$HEROLD_BIN" app add "$FAKE_APP_ORIGIN" \
        --server-url "$admin_url" --system-config "$dir/system.toml" --json \
        2>"$dir/logs/app-add.err") \
        || { cat "$dir/logs/app-add.err" >&2; die "herold app add failed"; }
    local secret digest
    FAKE_APP_ID=$(jq -r '.id' <<<"$out")
    secret=$(jq -r '.secret' <<<"$out")
    digest=$(jq -r '.pending_manifest_digest' <<<"$out")
    { [ -n "$FAKE_APP_ID" ] && [ -n "$secret" ] && [ -n "$digest" ]; } \
        || die "herold app add returned no id/secret/digest"
    curl -fsS -X PUT --data "$secret" "$FAKE_APP_ORIGIN/secret" >/dev/null \
        || die "could not hand the signing secret to the fake app"
    HEROLD_API_KEY="$api_key" "$HEROLD_BIN" app approve "$FAKE_APP_ID" --digest "$digest" \
        --server-url "$admin_url" --system-config "$dir/system.toml" --json \
        >/dev/null 2>"$dir/logs/app-approve.err" \
        || { cat "$dir/logs/app-approve.err" >&2; die "herold app approve failed"; }
    HEROLD_API_KEY="$api_key" "$HEROLD_BIN" app set "$FAKE_APP_ID" --principal "alice@$SEED_DOMAIN" \
        --server-url "$admin_url" --system-config "$dir/system.toml" --json \
        >/dev/null 2>"$dir/logs/app-set.err" \
        || { cat "$dir/logs/app-set.err" >&2; die "herold app set failed"; }
    log "fake app registered (id $FAKE_APP_ID), approved and enabled for alice@$SEED_DOMAIN"

    "$HEROLD_BIN" dev seed-app-thread \
        --system-config "$dir/system.toml" \
        --principal "alice@$SEED_DOMAIN" \
        >"$dir/logs/dev-seed-app-thread.log" 2>&1 \
        || { cat "$dir/logs/dev-seed-app-thread.log" >&2; die "dev seed-app-thread failed"; }
    cat "$dir/logs/dev-seed-app-thread.log" >&2
}

# start_fake_fcm DIR — build heroldfakefcm into DIR/bin/, start it, and wait
# for its report file. Sets these globals for the caller:
#   FAKEFCM_PID  FAKEFCM_HTTP_ADDR  FAKEFCM_SEND_URL
#
# Started unconditionally (re #334) — the fake is cheap to run and
# gives every dev instance a working FCM transport for the Android
# client's push milestone (#328) without a real Firebase project.
FAKEFCM_PID=""
FAKEFCM_HTTP_ADDR=""
FAKEFCM_SEND_URL=""

start_fake_fcm() {
    local dir="$1"
    local fakefcm_bin="$dir/bin/heroldfakefcm"
    mkdir -p "$dir/bin"

    log "building heroldfakefcm"
    ( cd "$REPO_ROOT" && go build -o "$fakefcm_bin" ./cmd/heroldfakefcm ) \
        >"$dir/logs/build-fakefcm.log" 2>&1 \
        || { cat "$dir/logs/build-fakefcm.log" >&2; die "go build ./cmd/heroldfakefcm failed"; }

    local fakefcm_report="$dir/fakefcm.report"
    log "starting heroldfakefcm"
    "$fakefcm_bin" --report-file "$fakefcm_report" \
        >>"$dir/logs/fakefcm.log" 2>&1 &
    FAKEFCM_PID=$!

    if ! wait_for_file "$fakefcm_report" 10; then
        kill "$FAKEFCM_PID" 2>/dev/null || true
        die "fake FCM did not write report within 10s; see $dir/logs/fakefcm.log"
    fi
    FAKEFCM_HTTP_ADDR=$(read_report_key "$fakefcm_report" http_addr)
    FAKEFCM_SEND_URL=$(read_report_key "$fakefcm_report" send_url)

    log "fake FCM running: http=$FAKEFCM_HTTP_ADDR send_url=$FAKEFCM_SEND_URL"
}

# start_fake_imap DIR — build heroldfakeimap into DIR/bin/, start it, and
# wait for its report file (re #607). An IMAP import with host 127.0.0.1,
# the printed port, implicit TLS and the printed user signs in to it. Sets:
#   FAKEIMAP_PID  FAKEIMAP_PORT  FAKEIMAP_CONTROL_URL  FAKEIMAP_USER
#   FAKEIMAP_PASSWORD
FAKEIMAP_PID=""
FAKEIMAP_PORT=""
FAKEIMAP_CONTROL_URL=""
FAKEIMAP_USER=""
FAKEIMAP_PASSWORD=""

start_fake_imap() {
    local dir="$1"
    local bin="$dir/bin/heroldfakeimap"
    mkdir -p "$dir/bin"

    log "building heroldfakeimap"
    ( cd "$REPO_ROOT" && go build -o "$bin" ./cmd/heroldfakeimap ) \
        >"$dir/logs/build-fakeimap.log" 2>&1 \
        || { cat "$dir/logs/build-fakeimap.log" >&2; die "go build ./cmd/heroldfakeimap failed"; }

    local report="$dir/fakeimap.report"
    log "starting heroldfakeimap"
    "$bin" --report-file "$report" >>"$dir/logs/fakeimap.log" 2>&1 &
    FAKEIMAP_PID=$!

    if ! wait_for_file "$report" 10; then
        kill "$FAKEIMAP_PID" 2>/dev/null || true
        die "fake IMAP did not write report within 10s; see $dir/logs/fakeimap.log"
    fi
    FAKEIMAP_PORT=$(read_report_key "$report" imap_port)
    FAKEIMAP_CONTROL_URL=$(read_report_key "$report" control_url)
    FAKEIMAP_USER=$(read_report_key "$report" user)
    FAKEIMAP_PASSWORD=$(read_report_key "$report" password)
    log "fake IMAP running: 127.0.0.1:$FAKEIMAP_PORT control=$FAKEIMAP_CONTROL_URL"
}

# start_fake_releases DIR — build heroldfakereleases into DIR/bin/, start it,
# and wait for its report file (re #583). The fake serves a releases list
# with one android-v99.0.0 release (APK + .sha256) behind a read token; the
# herold instance's [android_update] section points at it.
# Sets these globals for the caller:
#   FAKERELEASES_PID  FAKERELEASES_URL (the releases list endpoint)
FAKERELEASES_PID=""
FAKERELEASES_URL=""
FAKERELEASES_TOKEN="dev-releases-read-token"

start_fake_releases() {
    local dir="$1"
    local bin="$dir/bin/heroldfakereleases"
    mkdir -p "$dir/bin"

    log "building heroldfakereleases"
    ( cd "$REPO_ROOT" && go build -o "$bin" ./cmd/heroldfakereleases ) \
        >"$dir/logs/build-fakereleases.log" 2>&1 \
        || { cat "$dir/logs/build-fakereleases.log" >&2; die "go build ./cmd/heroldfakereleases failed"; }

    local report="$dir/fakereleases.report"
    log "starting heroldfakereleases"
    "$bin" --version 99.0.0 --token "$FAKERELEASES_TOKEN" --report-file "$report" \
        >>"$dir/logs/fakereleases.log" 2>&1 &
    FAKERELEASES_PID=$!

    if ! wait_for_file "$report" 10; then
        kill "$FAKERELEASES_PID" 2>/dev/null || true
        die "fake releases API did not write report within 10s; see $dir/logs/fakereleases.log"
    fi
    FAKERELEASES_URL=$(read_report_key "$report" releases_url)
    log "fake releases API running: releases=$FAKERELEASES_URL (android-v99.0.0)"
}

# start_fake_unsubscribe DIR — build heroldfakeunsubscribe into
# DIR/bin/, start it, and wait for its report file. Sets these globals
# for the caller:
#   FAKEUNSUBSCRIBE_PID  FAKE_UNSUBSCRIBE_URL  FAKE_UNSUBSCRIBE_SUCCESS_URL
#   FAKE_UNSUBSCRIBE_FAILURE_URL  FAKE_UNSUBSCRIBE_IMAGE_URL
#   FAKE_UNSUBSCRIBE_PORT  FAKE_UNSUBSCRIBE_CERT_FILE
#
# Started unconditionally (re #412) — cheap to run, and gives every dev
# instance a real RFC 8058 one-click origin the Suite / CI can seed a
# message's List-Unsubscribe header against to drive
# Email/unsubscribe's success and failure paths deterministically.
# REQ-UNS-04 requires the URL Email/unsubscribe acts on to be genuine
# HTTPS, so the fake terminates real TLS with a self-signed
# certificate; the caller appends the fake's port to
# [external_images.network] allowed_ports (the guard Email/unsubscribe
# shares with the external-image fetcher — same Config, issue #412)
# and points SSL_CERT_FILE at FAKE_UNSUBSCRIBE_CERT_FILE when starting
# the herold server process so the guarded outbound POST trusts it.
#
# The same origin also serves a static PNG at FAKE_UNSUBSCRIBE_IMAGE_URL
# (issue #443): the remote-image fixture `herold dev seed-remote-image`
# seeds into every instance points there, so it clears the identical
# SSRF guard the unsubscribe endpoints already clear rather than
# needing a second fake origin, port, and certificate.
FAKEUNSUBSCRIBE_PID=""
FAKE_UNSUBSCRIBE_URL=""
FAKE_UNSUBSCRIBE_SUCCESS_URL=""
FAKE_UNSUBSCRIBE_FAILURE_URL=""
FAKE_UNSUBSCRIBE_IMAGE_URL=""
FAKE_UNSUBSCRIBE_PORT=""
FAKE_UNSUBSCRIBE_CERT_FILE=""

start_fake_unsubscribe() {
    local dir="$1"
    local bin="$dir/bin/heroldfakeunsubscribe"
    mkdir -p "$dir/bin" "$dir/data"

    log "building heroldfakeunsubscribe"
    ( cd "$REPO_ROOT" && go build -o "$bin" ./cmd/heroldfakeunsubscribe ) \
        >"$dir/logs/build-fakeunsubscribe.log" 2>&1 \
        || { cat "$dir/logs/build-fakeunsubscribe.log" >&2; die "go build ./cmd/heroldfakeunsubscribe failed"; }

    local report="$dir/fakeunsubscribe.report"
    local cert_file="$dir/data/fakeunsubscribe-cert.pem"
    log "starting heroldfakeunsubscribe"
    "$bin" --report-file "$report" --cert-file "$cert_file" \
        >>"$dir/logs/fakeunsubscribe.log" 2>&1 &
    FAKEUNSUBSCRIBE_PID=$!

    if ! wait_for_file "$report" 10; then
        kill "$FAKEUNSUBSCRIBE_PID" 2>/dev/null || true
        die "fake unsubscribe origin did not write report within 10s; see $dir/logs/fakeunsubscribe.log"
    fi
    FAKE_UNSUBSCRIBE_URL=$(read_report_key "$report" base_url)
    FAKE_UNSUBSCRIBE_SUCCESS_URL=$(read_report_key "$report" success_url)
    FAKE_UNSUBSCRIBE_FAILURE_URL=$(read_report_key "$report" failure_url)
    FAKE_UNSUBSCRIBE_IMAGE_URL=$(read_report_key "$report" image_url)
    FAKE_UNSUBSCRIBE_PORT=$(read_report_key "$report" port)
    FAKE_UNSUBSCRIBE_CERT_FILE=$(read_report_key "$report" cert_file)

    log "fake unsubscribe origin running: $FAKE_UNSUBSCRIBE_URL (ok=$FAKE_UNSUBSCRIBE_SUCCESS_URL fail=$FAKE_UNSUBSCRIBE_FAILURE_URL image=$FAKE_UNSUBSCRIBE_IMAGE_URL)"
}

# build_fake_classifier DIR — build heroldfakeclassify into DIR/bin/ and
# append a [[plugin]] block of type "classifier" to DIR/system.toml
# pointing at it (re #364). Unlike the network-server fakes above, this
# binary is not started by dev-instance.sh: the herold server itself
# spawns it over stdio JSON-RPC once [[plugin]] names it, exactly like a
# real first-party plugin (internal/plugin.Manager.Start). Built and
# wired unconditionally so every dev instance writes classification
# records without a real LLM endpoint -- see
# internal/testfakes/fakeclassify for the deterministic subject-substring
# rules ("+spam" / "+promo" / "+updates", default "primary").
build_fake_classifier() {
    local dir="$1"
    local bin="$dir/bin/heroldfakeclassify"
    mkdir -p "$dir/bin"

    log "building heroldfakeclassify"
    ( cd "$REPO_ROOT" && go build -o "$bin" ./cmd/heroldfakeclassify ) \
        >"$dir/logs/build-fakeclassify.log" 2>&1 \
        || { cat "$dir/logs/build-fakeclassify.log" >&2; die "go build ./cmd/heroldfakeclassify failed"; }

    cat >> "$dir/system.toml" <<EOF

[[plugin]]
name = "fakeclassify"
path = "$bin"
type = "classifier"
lifecycle = "long-running"
EOF
    log "appended [[plugin]] fakeclassify (type=classifier) to system.toml"
}

# ── Google Calendar target (issue #574) ──
#
# heroldfakegcal (internal/testfakes/fakegcal) is one HTTP server that
# stands in for Google's OAuth authorize/token/revoke endpoints and the
# Calendar v3 events subset the plugin uses. It auto-approves consent and
# lists every stored event at GET <FAKEGCAL_URL>/_events (DELETE clears
# them; POST /_inject queues failures). start_fake_gcal builds and starts
# it; build_calendar_plugin builds plugins/herold-calendar-google and
# appends a [[plugin]] block of type "calendar" whose api_base_url points
# at the fake; register_fake_gcal_client stores the OAuth client row
# (DB state, reached through the running admin REST API) so Settings can
# connect Google Calendar and the invitation card can add events.
FAKEGCAL_PID=""
FAKEGCAL_URL=""
FAKEGCAL_AUTH_URL=""
FAKEGCAL_TOKEN_URL=""
FAKEGCAL_REVOKE_URL=""
FAKEGCAL_CLIENT_ID="herold-dev-gcal"
FAKEGCAL_CLIENT_SECRET="herold-dev-gcal-secret"

start_fake_gcal() {
    local dir="$1"
    local bin="$dir/bin/heroldfakegcal"
    mkdir -p "$dir/bin"
    log "building heroldfakegcal"
    ( cd "$REPO_ROOT" && go build -o "$bin" ./cmd/heroldfakegcal ) \
        >"$dir/logs/build-fakegcal.log" 2>&1 \
        || { cat "$dir/logs/build-fakegcal.log" >&2; die "go build ./cmd/heroldfakegcal failed"; }

    local report="$dir/fakegcal.report"
    log "starting heroldfakegcal"
    "$bin" --client-id "$FAKEGCAL_CLIENT_ID" --client-secret "$FAKEGCAL_CLIENT_SECRET" \
        --demo --report-file "$report" >>"$dir/logs/fakegcal.log" 2>&1 &
    FAKEGCAL_PID=$!
    if ! wait_for_file "$report" 10; then
        kill "$FAKEGCAL_PID" 2>/dev/null || true
        die "fake Google Calendar did not write report within 10s; see $dir/logs/fakegcal.log"
    fi
    FAKEGCAL_URL=$(read_report_key "$report" base_url)
    FAKEGCAL_AUTH_URL=$(read_report_key "$report" auth_url)
    FAKEGCAL_TOKEN_URL=$(read_report_key "$report" token_url)
    FAKEGCAL_REVOKE_URL=$(read_report_key "$report" revoke_url)
    log "fake Google Calendar running: $FAKEGCAL_URL (events: $FAKEGCAL_URL/_events)"
}

build_calendar_plugin() {
    local dir="$1"
    local bin="$dir/bin/herold-calendar-google"
    mkdir -p "$dir/bin"
    log "building herold-calendar-google"
    ( cd "$REPO_ROOT" && go build -o "$bin" ./plugins/herold-calendar-google ) \
        >"$dir/logs/build-calendar-google.log" 2>&1 \
        || { cat "$dir/logs/build-calendar-google.log" >&2; die "go build ./plugins/herold-calendar-google failed"; }

    cat >> "$dir/system.toml" <<EOF

[[plugin]]
name = "calendar-google"
path = "$bin"
type = "calendar"
lifecycle = "long-running"
options.api_base_url = "$FAKEGCAL_URL"
EOF
    log "appended [[plugin]] calendar-google (type=calendar, api_base_url=$FAKEGCAL_URL) to system.toml"
}

# register_fake_gcal_client DIR ADMIN_URL API_KEY — store the Google
# Calendar OAuth client row pointing at heroldfakegcal.
register_fake_gcal_client() {
    local dir="$1" admin_url="$2" api_key="$3"
    log "registering the fake Google Calendar OAuth client"
    local body
    body=$(jq -n \
        --arg cid "$FAKEGCAL_CLIENT_ID" \
        --arg secret "$FAKEGCAL_CLIENT_SECRET" \
        --arg auth "$FAKEGCAL_AUTH_URL" \
        --arg token "$FAKEGCAL_TOKEN_URL" \
        --arg revoke "$FAKEGCAL_REVOKE_URL" \
        '{provider: "google", client_id: $cid, client_secret: $secret,
          auth_url: $auth, token_url: $token, revoke_url: $revoke}')
    local status
    status=$(curl -sS -o "$dir/logs/calendar-oauth-client.json" -w '%{http_code}' \
        -X POST "$admin_url/api/v1/calendar/oauth-clients" \
        -H "Authorization: Bearer $api_key" \
        -H "Content-Type: application/json" \
        -d "$body") \
        || die "register calendar OAuth client: curl failed"
    [ "$status" = "201" ] \
        || { cat "$dir/logs/calendar-oauth-client.json" >&2; die "register calendar OAuth client: HTTP $status"; }
}

# ── OIDC first-login auto-provisioning fake IdP (REQ-AUTH-56, issue #230) ──
#
# Gated by HEROLD_DEV_OIDC_AUTOPROVISION so the default dev-instance
# startup stays fast for flows that do not touch OIDC federation.
# heroldfakeoidc is a full OIDC provider (discovery + JWKS + signed ID
# token, internal/testfakes/fakeoidc) -- distinct from heroldfakeidp
# above, which is a plain OAuth2 token endpoint for the external-
# submission-credential surface and cannot issue a verifiable ID token.
# start_fake_oidc builds and starts the process; register_fake_oidc_provider
# (called once the herold backend answers) registers it as an
# oidc_providers row with auto_provision enabled for $SEED_DOMAIN via the
# admin REST API -- oidc_providers is DB state reached only through the
# running server, unlike system.toml's [server.oauth_providers.*] blocks,
# so this cannot happen before bootstrap the way heroldfakeidp's block does.
#
# The Suite sign-in page then offers "Sign in with fakeoidc", and
# Settings > Security offers linking it; both redirect through
# heroldfakeoidc's /authorize (which approves immediately, asserting its
# default identity or the ?sub=&email= overrides) back to
# <public_base_url>/api/v1/oidc/callback. cmd_start sets public_base_url
# to the Vite origin when this flag is on so that callback is reachable.
# web/apps/suite/tests/e2e-live/oidc-signin-link.spec.ts drives the flow.
FAKEOIDC_PID=""
FAKEOIDC_ISSUER_URL=""
FAKEOIDC_CLIENT_ID=""
FAKEOIDC_CLIENT_SECRET=""

start_fake_oidc() {
    local dir="$1"
    local fakeoidc_bin="$dir/bin/heroldfakeoidc"
    mkdir -p "$dir/bin"

    log "building heroldfakeoidc"
    ( cd "$REPO_ROOT" && go build -o "$fakeoidc_bin" ./cmd/heroldfakeoidc ) \
        >"$dir/logs/build-fakeoidc.log" 2>&1 \
        || { cat "$dir/logs/build-fakeoidc.log" >&2; die "go build ./cmd/heroldfakeoidc failed"; }

    local fakeoidc_report="$dir/fakeoidc.report"
    log "starting heroldfakeoidc"
    "$fakeoidc_bin" --report-file "$fakeoidc_report" \
        >>"$dir/logs/fakeoidc.log" 2>&1 &
    FAKEOIDC_PID=$!

    if ! wait_for_file "$fakeoidc_report" 10; then
        kill "$FAKEOIDC_PID" 2>/dev/null || true
        die "fake OIDC provider did not write report within 10s; see $dir/logs/fakeoidc.log"
    fi
    FAKEOIDC_ISSUER_URL=$(read_report_key "$fakeoidc_report" issuer_url)
    FAKEOIDC_CLIENT_ID=$(read_report_key "$fakeoidc_report" client_id)
    FAKEOIDC_CLIENT_SECRET=$(read_report_key "$fakeoidc_report" client_secret)
    log "fake OIDC provider running: issuer=$FAKEOIDC_ISSUER_URL client_id=$FAKEOIDC_CLIENT_ID"
}

# register_fake_oidc_provider DIR ADMIN_URL API_KEY — registers the
# running heroldfakeoidc as an oidc_providers row named "fakeoidc" with
# auto_provision enabled for $SEED_DOMAIN.
register_fake_oidc_provider() {
    local dir="$1" admin_url="$2" api_key="$3"
    log "registering fakeoidc as an OIDC provider (auto_provision domain=$SEED_DOMAIN)"
    local body
    body=$(jq -n \
        --arg issuer "$FAKEOIDC_ISSUER_URL" \
        --arg cid "$FAKEOIDC_CLIENT_ID" \
        --arg secret "$FAKEOIDC_CLIENT_SECRET" \
        --arg redirect "$admin_url/api/v1/oidc/callback" \
        --arg domain "$SEED_DOMAIN" \
        '{name: "fakeoidc", issuer: $issuer, client_id: $cid, client_secret: $secret,
          redirect_url: $redirect, scopes: ["email", "profile"],
          auto_provision: true, auto_provision_domain: $domain}')
    local status
    status=$(curl -sS -o "$dir/logs/oidc-provider-register.json" -w '%{http_code}' \
        -X POST "$admin_url/api/v1/oidc/providers" \
        -H "Authorization: Bearer $api_key" \
        -H "Content-Type: application/json" \
        -d "$body") \
        || die "register fakeoidc provider: curl failed"
    [ "$status" = "201" ] \
        || { cat "$dir/logs/oidc-provider-register.json" >&2; die "register fakeoidc provider: HTTP $status"; }
    log "fakeoidc provider registered with auto_provision=true (see $dir/logs/oidc-provider-register.json)"
}

# register_oauth2_client DIR ADMIN_URL API_KEY — registers the native
# Android client in the DB-backed OAuth2 client registry (issue #199) so
# the app's authorization-code + PKCE sign-in works against this
# instance. Public client: no secret, PKCE is what secures it (RFC
# 8252). The redirect URI is the app's private-use scheme, matched
# byte-for-byte by the server, and is the same string an operator
# registers on production
# (docs/design/android/notes/server-contract.md).
register_oauth2_client() {
    local dir="$1" admin_url="$2" api_key="$3"
    log "registering OAuth2 native client $OAUTH2_CLIENT_ID"
    local body
    body=$(jq -n \
        --arg cid "$OAUTH2_CLIENT_ID" \
        --arg redirect "$OAUTH2_REDIRECT_URI" \
        '{client_id: $cid, name: "herold Android", redirect_uris: [$redirect]}')
    local status
    status=$(curl -sS -o "$dir/logs/oauth2-client-register.json" -w '%{http_code}' \
        -X POST "$admin_url/api/v1/oauth2/clients" \
        -H "Authorization: Bearer $api_key" \
        -H "Content-Type: application/json" \
        -d "$body") \
        || die "register oauth2 client: curl failed"
    [ "$status" = "201" ] \
        || { cat "$dir/logs/oauth2-client-register.json" >&2; die "register oauth2 client: HTTP $status"; }
}

# Seed the domain + non-admin principals via the admin REST surface.
# Caller bootstrapped the admin principal beforehand and passes the
# resulting API key.
seed_instance() {
    local dir="$1" backend_url="$2" api_key="$3" sink_addr="${4:-}" image_url="${5:-}"

    # `herold bootstrap` already created admin@$SEED_DOMAIN, which
    # implicitly registered $SEED_DOMAIN itself. Calling `domain add`
    # afterwards races against the auto-create and surfaces a leaky
    # 409 with the raw SQLite "UNIQUE constraint failed: domains.name
    # (1555)" string, so we just skip it.

    for spec in "${SEED_PRINCIPALS[@]}"; do
        local local_part="${spec%%:*}" flag="${spec##*:}"
        # admin was already created via bootstrap.
        [ "$local_part" = "admin" ] && continue
        log "creating principal $local_part@$SEED_DOMAIN ($flag)"
        HEROLD_API_KEY="$api_key" "$HEROLD_BIN" principal create \
            "$local_part@$SEED_DOMAIN" \
            --password "$SEED_PASSWORD" \
            --server-url "$admin_url" \
            --system-config "$dir/system.toml" \
            --quiet \
            >/dev/null 2>"$dir/logs/principal-$local_part.err" \
            || { cat "$dir/logs/principal-$local_part.err" >&2; die "principal create $local_part failed"; }
    done

    # The queue signs what it delivers, the identity verification mail
    # included, so the seeded domain needs an active DKIM key.
    HEROLD_API_KEY="$api_key" "$HEROLD_BIN" dkim generate "$SEED_DOMAIN" \
        --server-url "$admin_url" \
        --system-config "$dir/system.toml" \
        >"$dir/logs/dkim-generate.log" 2>&1 \
        || { cat "$dir/logs/dkim-generate.log" >&2; die "dkim generate failed"; }

    # A second local address of filip, for a further identity next to the
    # synthesised default one (identity-submission-revert.spec.ts).
    HEROLD_API_KEY="$api_key" "$HEROLD_BIN" alias add \
        "filip-route@$SEED_DOMAIN" "filip@$SEED_DOMAIN" \
        --server-url "$admin_url" \
        --system-config "$dir/system.toml" \
        >"$dir/logs/alias-add.log" 2>&1 \
        || { cat "$dir/logs/alias-add.log" >&2; die "alias add failed"; }

    # Optional: seed a separable identity (issue #212, REQ-MAIL-SUB-01/07)
    # for alice -- a verified JMAP identity with an attached IMAP-import
    # account, a provenance mailbox, and a few already-imported messages
    # in alice's INBOX, mirroring internal/protojmap/subaccount_test.go's
    # TestIdentitySeparation_EndToEnd fixture. This gives puppeteer flows
    # a real identity to drive through the Suite's "Separate this
    # identity" action (message count before confirm, migrating ->
    # separated) without hand-editing the DB. The sub-accounts capability
    # itself is always advertised (no sysconfig gate); this flag only
    # controls whether the seed data exists.
    if [ -n "${HEROLD_DEV_SUB_ACCOUNTS:-}" ]; then
        log "seeding separable identity for alice@$SEED_DOMAIN (sink=$sink_addr)"
        # When external-submission is also enabled (HEROLD_DEV_EXTERNAL_
        # SUBMISSION=1, sink_addr non-empty here), --sink-addr points the
        # separable identity's own external SMTP submission config at the
        # live fake SMTP sink, so separating it and composing from its
        # scoped view (issue #212 acceptance bullet 4: "A separated
        # identity configured for external SMTP submission sends through
        # that endpoint from within its sub-account scope") can be
        # exercised end-to-end without a real external mail server.
        local subaccount_sink_flag=()
        [ -n "$sink_addr" ] && subaccount_sink_flag=(--sink-addr "$sink_addr")
        "$HEROLD_BIN" dev seed-separable-identity \
            --system-config "$dir/system.toml" \
            --principal "alice@$SEED_DOMAIN" \
            "${subaccount_sink_flag[@]}" \
            >"$dir/logs/dev-seed-subaccount.log" 2>&1 \
            || { cat "$dir/logs/dev-seed-subaccount.log" >&2; die "dev seed-separable-identity failed"; }
        cat "$dir/logs/dev-seed-subaccount.log" >&2
    fi

    # When external-submission is enabled, seed four foreign-domain JMAP
    # identities for alice covering the four UI rendering states:
    #   800001 = setup-needed    (no submission row)
    #   800002 = working-external (state: ok, pointed at the live fake SMTP sink)
    #   800003 = broken-external  (state: auth-failed, password auth)
    #   800004 = oauth-broken    (state: auth-failed, oauth2 via gmail/fakeidp,
    #                             pointed at the live fake SMTP sink; lets the
    #                             "Verbindung testen" popup re-auth flow be
    #                             exercised in the dev instance, re #131)
    #
    # --sink-addr points the working-external and oauth-broken identities at
    # the live fake SMTP sink so the connection-test endpoint and real relay
    # can reach them.
    #
    # The command opens the store directly while the server is running; the
    # SQLite WAL mode + 30 s busy timeout serialises it safely against the
    # server's own writes.
    if [ -n "${HEROLD_DEV_EXTERNAL_SUBMISSION:-}" ]; then
        log "seeding external-identity shapes for alice@$SEED_DOMAIN (sink=$sink_addr)"
        local sink_flag=()
        [ -n "$sink_addr" ] && sink_flag=(--sink-addr "$sink_addr")
        "$HEROLD_BIN" dev seed-external-identities \
            --system-config "$dir/system.toml" \
            --principal "alice@$SEED_DOMAIN" \
            "${sink_flag[@]}" \
            >"$dir/logs/dev-seed.log" 2>&1 \
            || { cat "$dir/logs/dev-seed.log" >&2; die "dev seed-external-identities failed"; }
        cat "$dir/logs/dev-seed.log" >&2
    fi

    # Remote-image fixture (issue #443): seeded unconditionally, in
    # every mode, into bob@$SEED_DOMAIN's INBOX. The command runs the
    # message through extimg.Internalize against this instance's own
    # [external_images] config, so which behaviour it demonstrates
    # depends entirely on whether --external-images-passthrough was
    # given to `start` -- internalize mode fetches image_url for real
    # and stores the result as an inline attachment; passthrough mode
    # leaves image_url untouched in the stored HTML for the client's
    # blocked-remote-images gate to act on.
    log "seeding remote-image message for bob@$SEED_DOMAIN (image=$image_url)"
    "$HEROLD_BIN" dev seed-remote-image \
        --system-config "$dir/system.toml" \
        --principal "bob@$SEED_DOMAIN" \
        --image-url "$image_url" \
        >"$dir/logs/dev-seed-remote-image.log" 2>&1 \
        || { cat "$dir/logs/dev-seed-remote-image.log" >&2; die "dev seed-remote-image failed"; }
    cat "$dir/logs/dev-seed-remote-image.log" >&2
}

# ── start subcommand ─────────────────────────────────────────────────

cmd_start() {
    local detach=0
    # external_images_mode selects [external_images] mode written by
    # write_system_toml. Empty (the default) means "internalize" --
    # sysconfig's own zero value -- so every instance started without
    # --external-images-passthrough keeps exercising the mode
    # production runs in (issue #443).
    local external_images_mode=""
    while [ $# -gt 0 ]; do
        case "$1" in
            --detach) detach=1 ;;
            --external-images-passthrough) external_images_mode="passthrough" ;;
            -h|--help) sed -n '/^# Subcommands:/,/^# Reserved ports:/p' "$0" >&2; exit 0 ;;
            *) die "start: unknown flag: $1" ;;
        esac
        shift
    done

    require_cmd jq
    require_cmd curl
    require_cmd lsof
    [ -x "$HEROLD_BIN" ] || die "herold binary not found at $HEROLD_BIN — run 'make build-server' first"

    mkdir -p "$INSTANCES_DIR"
    local id; id=$(new_instance_id)
    local dir="$INSTANCES_DIR/$id"
    mkdir -p "$dir/data" "$dir/logs"

    # Self-signed cert for the listeners that demand one.
    "$REPO_ROOT/scripts/make-self-signed-cert.sh" "$dir/data" "mail.example.local" \
        >>"$dir/logs/cert.log" 2>&1 \
        || die "make-self-signed-cert.sh failed; see $dir/logs/cert.log"

    # The browser flows' redirect_uri (the fake OIDC provider's
    # <public_base_url>/api/v1/oidc/callback, the Google Calendar consent
    # callback) is built from public_base_url, so it must be the origin
    # the browser actually uses: the Vite dev server, whose port is
    # therefore chosen here, before the config is written.
    PUBLIC_BASE_URL_LINE=""
    DEV_VITE_PORT=$(python3 -c "import socket; s=socket.socket(); s.bind(('127.0.0.1',0)); print(s.getsockname()[1]); s.close()") \
        || die "failed to pick a free port for vite"
    PUBLIC_BASE_URL_LINE="public_base_url = \"http://localhost:$DEV_VITE_PORT\""
    write_system_toml "$dir" "$external_images_mode"

    # Deterministic classifier plugin (re #364): built and configured
    # unconditionally, before bootstrap, so system.toml already names it
    # when the server starts.
    build_fake_classifier "$dir"

    # Fake Google Calendar and the calendar plugin (re #574): started
    # unconditionally so every dev instance offers the Google target; the
    # plugin block must be in system.toml before the server starts.
    start_fake_gcal "$dir"
    build_calendar_plugin "$dir"

    # Fake FCM endpoint (re #334, re #200): started unconditionally so
    # every dev instance advertises FCM as configured, for the Android
    # client's push milestone (#328). fcm_base_url points the real FCM
    # transport at the fake's messages:send endpoint; the placeholder
    # service-account credential below only needs to satisfy the
    # "is FCM configured" gate — its content is never parsed once
    # fcm_base_url is set (internal/admin/server.go substitutes a
    # static bearer token instead of running the service-account
    # JWT/OAuth flow).
    start_fake_fcm "$dir"
    printf '{"type":"service_account","project_id":"devfake"}' \
        > "$dir/data/fakefcm-service-account.json"
    chmod 600 "$dir/data/fakefcm-service-account.json"
    # The dispatcher's outbound HTTP client is behind a netguard SSRF
    # guard that refuses loopback destinations and non-{80,443} ports by
    # default; [server.push.network] allowlists the fake's own
    # 127.0.0.1:<port> the same way a self-hosted UnifiedPush distributor
    # would be allowlisted in production.
    local fakefcm_port="${FAKEFCM_HTTP_ADDR##*:}"
    # The UnifiedPush acceptance run (re #229) publishes the emulator's
    # fake distributor on this fixed host port with `adb forward`, so the
    # port is known before the instance starts and is allowlisted the same
    # way. Override with HEROLD_DEV_UNIFIEDPUSH_PORT.
    local unifiedpush_port="${HEROLD_DEV_UNIFIEDPUSH_PORT:-19280}"
    cat >> "$dir/system.toml" <<EOF

[server.push]
fcm_service_account_json_file = "$dir/data/fakefcm-service-account.json"
fcm_base_url = "$FAKEFCM_SEND_URL"

[server.push.network]
allow_insecure = true
allowed_hosts = ["127.0.0.1"]
allowed_ports = [$fakefcm_port, $unifiedpush_port]
EOF
    log "appended [server.push] (fake FCM, UnifiedPush distributor port $unifiedpush_port) to system.toml"

    # Fake releases API (re #583): started unconditionally so
    # every dev instance serves an android-v99.0.0 build through
    # GET /api/v1/android/update (an emulator acceptance test sees the
    # update bar for it). The token is read through the same secret-file
    # reference production uses.
    start_fake_releases "$dir"
    printf '%s\n' "$FAKERELEASES_TOKEN" > "$dir/data/fakereleases-token"
    chmod 600 "$dir/data/fakereleases-token"
    cat >> "$dir/system.toml" <<EOF

[android_update]
releases_api_url = "$FAKERELEASES_URL"
token_ref = "file:$dir/data/fakereleases-token"
poll_interval = "1m"
EOF
    log "appended [android_update] (fake releases API, android-v99.0.0) to system.toml"

    # Fake RFC 8058 one-click unsubscribe origin (re #412): started
    # unconditionally, before bootstrap, so system.toml already
    # allowlists its port and trusts its certificate when the server
    # starts. Email/unsubscribe's outbound POST shares the extimg SSRF
    # guard with the external-image fetcher; [external_images.network]
    # allow_private + allowed_ports admits the fake's 127.0.0.1:<port>
    # destination the same way [server.push.network] does for the fake
    # FCM endpoint above. REQ-UNS-04 requires a genuine HTTPS
    # List-Unsubscribe URL, so the fake terminates real TLS with a
    # self-signed certificate; extra_ca_file makes the guarded client
    # trust it (in addition to, not instead of, the system root pool)
    # without touching process-wide TLS verification.
    start_fake_unsubscribe "$dir"
    cat >> "$dir/system.toml" <<EOF

[external_images.network]
allow_private = true
allowed_ports = [$FAKE_UNSUBSCRIBE_PORT]
extra_ca_file = "$FAKE_UNSUBSCRIBE_CERT_FILE"
EOF
    log "appended [external_images.network] (fake unsubscribe origin port $FAKE_UNSUBSCRIBE_PORT) to system.toml"

    # Fake herold app (issue #522, REQ-APP-71): started before the server
    # so [server.apps] already admits its plain-HTTP loopback origin. A
    # short invoke_timeout keeps the slow extension's appUnavailable path
    # quick to observe.
    start_fake_app "$dir"
    cat >> "$dir/system.toml" <<EOF

[server.apps]
invoke_timeout = "5s"
allowed_insecure_origins = ["$FAKE_APP_ORIGIN"]
EOF
    log "appended [server.apps] (fake app origin $FAKE_APP_ORIGIN) to system.toml"

    # OIDC first-login auto-provisioning fake IdP (REQ-AUTH-56, issue #230):
    # build and start heroldfakeoidc now (no system.toml dependency, unlike
    # the external-submission fakes below); it is registered as an
    # oidc_providers row further down, once the backend is answering.
    if [ -n "${HEROLD_DEV_OIDC_AUTOPROVISION:-}" ]; then
        start_fake_oidc "$dir"
    fi

    # When external-submission is enabled: build and start the fake OAuth IdP
    # and SMTP sink, then append the [server.oauth_providers.fakeidp] block to
    # system.toml. The fakes must start BEFORE bootstrap so herold validates the
    # config at bootstrap time against the now-real URLs.
    if [ -n "${HEROLD_DEV_EXTERNAL_SUBMISSION:-}" ]; then
        start_fake_servers "$dir"

        # Write the fake IdP client secret to a file so the TOML block can
        # reference it as file:/path (inline secrets are rejected at Validate).
        printf '%s' "$FAKEIDP_CLIENT_SECRET" > "$dir/data/fakeidp-secret.txt"
        chmod 600 "$dir/data/fakeidp-secret.txt"

        cat >> "$dir/system.toml" <<EOF

[server.oauth_providers.fakeidp]
client_id = "$FAKEIDP_CLIENT_ID"
client_secret_ref = "file:$dir/data/fakeidp-secret.txt"
auth_url = "$FAKEIDP_AUTH_URL"
token_url = "$FAKEIDP_TOKEN_URL"
scopes = ["https://mail.google.com/"]

# Aliases for the fake IdP using the production provider ids so the Suite
# renders the real Gmail / Microsoft 365 hint text during local development
# and puppeteer verification (re #125). The same fake backend handles all
# three ids; only the id (the TOML key) changes.
[server.oauth_providers.gmail]
client_id = "$FAKEIDP_CLIENT_ID"
client_secret_ref = "file:$dir/data/fakeidp-secret.txt"
auth_url = "$FAKEIDP_AUTH_URL"
token_url = "$FAKEIDP_TOKEN_URL"
scopes = ["https://mail.google.com/"]

[server.oauth_providers.m365]
client_id = "$FAKEIDP_CLIENT_ID"
client_secret_ref = "file:$dir/data/fakeidp-secret.txt"
auth_url = "$FAKEIDP_AUTH_URL"
token_url = "$FAKEIDP_TOKEN_URL"
scopes = ["https://outlook.office365.com/IMAP.AccessAsUser.All", "https://outlook.office365.com/SMTP.Send", "offline_access"]
EOF
        log "appended [server.oauth_providers.fakeidp,gmail,m365] to system.toml"
    fi

    # Fake IMAP server for IMAP import (re #607). Its certificate is
    # self-signed, so the dev instance skips upstream TLS verification.
    start_fake_imap "$dir"
    cat >> "$dir/system.toml" <<EOF

[imap_import]
insecure_skip_tls_verify = true
EOF
    # With a fake IdP, imports have a consent client (re #602): the fakeimap
    # account, set to XOAUTH2, reconnects through fakeidp and fakeimap accepts
    # the token it issues.
    if [ -n "${HEROLD_DEV_EXTERNAL_SUBMISSION:-}" ]; then
        cat >> "$dir/system.toml" <<EOF

[imap_import.oauth.fakeidp]
client_id = "$FAKEIDP_CLIENT_ID"
client_secret_ref = "file:$dir/data/fakeidp-secret.txt"
token_endpoint = "$FAKEIDP_TOKEN_URL"
auth_url = "$FAKEIDP_AUTH_URL"
scopes = ["https://mail.google.com/"]
EOF
    fi

    # Bootstrap the admin BEFORE starting the server, since
    # `herold bootstrap` opens the store directly and a running
    # server would race on the SQLite write lock. bootstrap also
    # runs migrations on first open, so the data dir is fully
    # initialised by the time we start the server.
    log "bootstrapping admin@$SEED_DOMAIN"
    "$HEROLD_BIN" bootstrap \
        --system-config "$dir/system.toml" \
        --email "admin@$SEED_DOMAIN" \
        --password "$SEED_PASSWORD" \
        --save-credentials=false \
        >"$dir/bootstrap.out" 2>"$dir/bootstrap.err" \
        || die "bootstrap failed; see $dir/bootstrap.err"
    # Bootstrap prints a human-readable block; the api_key line looks
    # like "  api_key: hk_<token>" (two-space indent, single colon).
    local api_key
    api_key=$(awk -F': ' '/^[[:space:]]*api_key:/ { print $2; exit }' "$dir/bootstrap.out")
    [ -n "$api_key" ] || die "bootstrap output did not include api_key (see $dir/bootstrap.out)"
    printf '%s\n' "$api_key" > "$dir/api-key.txt"
    chmod 600 "$dir/api-key.txt"

    # Enroll TOTP for the admin principal directly via the store while the
    # server is not yet running (no lock contention). Prints the base32 secret;
    # we persist it so subagents can derive live codes for step-up elevation.
    log "enrolling TOTP for admin@$SEED_DOMAIN"
    local admin_totp_secret
    admin_totp_secret=$("$HEROLD_BIN" dev enroll-admin-totp \
        --system-config "$dir/system.toml" \
        --principal "admin@$SEED_DOMAIN" \
        2>"$dir/logs/enroll-totp.err") \
        || { cat "$dir/logs/enroll-totp.err" >&2; die "dev enroll-admin-totp failed"; }
    [ -n "$admin_totp_secret" ] || die "dev enroll-admin-totp produced no output"
    printf '%s\n' "$admin_totp_secret" > "$dir/admin-totp-secret.txt"
    chmod 600 "$dir/admin-totp-secret.txt"

    # Start the herold backend in the background. Its port_report_file
    # tells us which ports the kernel picked.
    log "starting herold backend (instance $id)"
    "$HEROLD_BIN" server start \
        --system-config "$dir/system.toml" \
        >"$dir/logs/herold.log" 2>&1 &
    local herold_pid=$!
    echo "$herold_pid" > "$dir/.herold.pid"

    if ! wait_for_file "$dir/ports.toml" "$READY_TIMEOUT"; then
        kill "$herold_pid" 2>/dev/null || true
        die "herold did not produce ports.toml within ${READY_TIMEOUT}s; see $dir/logs/herold.log"
    fi

    local public_addr admin_addr imap_addr smtp_addr smtp_sub_addr
    public_addr=$(read_port_from_report "$dir" "public")
    admin_addr=$(read_port_from_report "$dir" "admin")
    imap_addr=$(read_port_from_report "$dir" "imap")
    smtp_addr=$(read_port_from_report "$dir" "smtp-relay")
    smtp_sub_addr=$(read_port_from_report "$dir" "smtp-submission")
    [ -n "$public_addr" ] || die "ports.toml missing public listener"
    [ -n "$admin_addr" ]  || die "ports.toml missing admin listener"

    local backend_url admin_url
    backend_url=$(addr_to_url "$public_addr")
    admin_url=$(addr_to_url "$admin_addr")

    # Server is up — wait for the public listener to actually answer.
    if ! wait_for_http "$backend_url/" 5; then
        kill "$herold_pid" 2>/dev/null || true
        die "public listener at $backend_url did not respond"
    fi

    # Seed: domain + principals (admin already created via bootstrap).
    # Pass the fake SMTP sink address when external submission is enabled so the
    # working-external identity's submission row points at the live fake sink.
    seed_instance "$dir" "$backend_url" "$api_key" "${FAKESMTP_SMTP_ADDR:-}" "$FAKE_UNSUBSCRIBE_IMAGE_URL"

    # Register the Android client in the OAuth2 client registry: the
    # registry is DB state, only writable through the running server.
    register_oauth2_client "$dir" "$admin_url" "$api_key"

    # Register the fake app and seed alice's app-action thread: the apps
    # table is DB state, only writable through the running server.
    register_fake_app "$dir" "$admin_url" "$api_key"

    # Google Calendar OAuth client row pointing at the fake (re #574).
    # HEROLD_DEV_NO_GCAL_CLIENT=1 leaves the row out, the state of a
    # deployment where Google Calendar is not set up.
    if [ -z "${HEROLD_DEV_NO_GCAL_CLIENT:-}" ]; then
        register_fake_gcal_client "$dir" "$admin_url" "$api_key"
    fi

    # Register the OIDC first-login auto-provisioning fake IdP now that
    # the admin REST API is reachable (oidc_providers is DB state, only
    # writable through the running server).
    if [ -n "${HEROLD_DEV_OIDC_AUTOPROVISION:-}" ]; then
        register_fake_oidc_provider "$dir" "$admin_url" "$api_key"
    fi

    # Make sure the workspace has node_modules installed (a no-op
    # for the user's main checkout; mandatory for fresh agent
    # worktrees).
    if [ ! -d "$REPO_ROOT/web/node_modules" ]; then
        log "running pnpm install (no node_modules found in $REPO_ROOT/web)"
        ( cd "$REPO_ROOT/web" && pnpm install --frozen-lockfile ) \
            >"$dir/logs/pnpm-install.log" 2>&1 \
            || die "pnpm install failed; see $dir/logs/pnpm-install.log"
    fi

    # Pick a free port for Vite by asking the kernel for one (small
    # TOCTOU window; vite --strictPort makes the bind fail fast if
    # somebody snipes it before we connect).
    local vite_port="$DEV_VITE_PORT"
    if [ -z "$vite_port" ]; then
        vite_port=$(python3 -c "import socket; s=socket.socket(); s.bind(('127.0.0.1',0)); print(s.getsockname()[1]); s.close()") \
            || die "failed to pick a free port for vite"
    fi

    # Start Vite for the suite SPA, pointed at the per-instance backend.
    # Bypass the `dev` script wrapper (which prepends `pnpm run
    # bundle-manual` and swallows trailing args) and invoke the vite
    # binary directly via `pnpm --dir ... exec`. We exec in the
    # background without a subshell so $! captures the actual node
    # pid, and we have a single process to SIGTERM later.
    log "starting vite on port $vite_port (HEROLD_URL=$backend_url)"
    HEROLD_URL="$backend_url" \
        pnpm --dir "$REPO_ROOT/web/apps/suite" exec vite --port "$vite_port" --strictPort \
        >"$dir/logs/vite.log" 2>&1 &
    local vite_pid=$!
    echo "$vite_pid" > "$dir/.vite.pid"

    local vite_url="http://localhost:$vite_port"
    if ! wait_for_http "$vite_url/" "$READY_TIMEOUT"; then
        kill "$vite_pid" "$herold_pid" 2>/dev/null || true
        die "vite did not respond on $vite_url within ${READY_TIMEOUT}s; see $dir/logs/vite.log"
    fi

    # Persist state for stop/list/gc.
    cat > "$dir/.state" <<EOF
INSTANCE_ID=$id
HEROLD_PID=$herold_pid
VITE_PID=$vite_pid
FAKEIDP_PID=${FAKEIDP_PID:-}
FAKESMTP_PID=${FAKESMTP_PID:-}
FAKESMTP_HTTP_ADDR=${FAKESMTP_HTTP_ADDR:-}
FAKEFCM_PID=${FAKEFCM_PID:-}
FAKEFCM_HTTP_ADDR=${FAKEFCM_HTTP_ADDR:-}
FAKEUNSUBSCRIBE_PID=${FAKEUNSUBSCRIBE_PID:-}
FAKE_UNSUBSCRIBE_URL=${FAKE_UNSUBSCRIBE_URL:-}
FAKEOIDC_PID=${FAKEOIDC_PID:-}
FAKEAPP_PID=${FAKEAPP_PID:-}
FAKE_APP_ORIGIN=${FAKE_APP_ORIGIN:-}
FAKEGCAL_PID=${FAKEGCAL_PID:-}
FAKERELEASES_PID=${FAKERELEASES_PID:-}
FAKEIMAP_PID=${FAKEIMAP_PID:-}
FAKEIMAP_CONTROL_URL=${FAKEIMAP_CONTROL_URL:-}
FAKEGCAL_URL=${FAKEGCAL_URL:-}
FAKERELEASES_URL=${FAKERELEASES_URL:-}
STATE_DIR=$dir
BACKEND_URL=$backend_url
ADMIN_URL=$admin_url
SUITE_URL=$vite_url
IMAP_ADDR=$imap_addr
SMTP_ADDR=$smtp_addr
SMTP_SUBMISSION_ADDR=$smtp_sub_addr
ADMIN_TOTP_SECRET=$admin_totp_secret
OAUTH2_CLIENT_ID=$OAUTH2_CLIENT_ID
STARTED_AT=$(date +%s)
EOF

    # Print machine-readable URLs to stdout (the contract the
    # subagent reads).
    cat <<EOF
INSTANCE=$id
STATE_DIR=$dir
BACKEND_URL=$backend_url
ADMIN_URL=$admin_url
SUITE_URL=$vite_url
IMAP_ADDR=$imap_addr
SMTP_ADDR=$smtp_addr
SMTP_SUBMISSION_ADDR=$smtp_sub_addr
ADMIN_TOTP_SECRET=$admin_totp_secret
OAUTH2_CLIENT_ID=$OAUTH2_CLIENT_ID
EOF
    # Only present when HEROLD_DEV_EXTERNAL_SUBMISSION=1 started the fake
    # SMTP sink: its HTTP status API (GET /messages, GET /count, GET
    # /messages/{n}/raw, GET /messages?raw=1) is how a caller confirms a
    # message actually arrived there and inspects its raw bytes (re #336).
    # FAKESMTP_SUBMITTING_IDENTITIES names the seeded identity whose
    # external-submission config points at that sink -- see `herold dev
    # seed-external-identities` (internal/admin/cmd_dev.go), invoked above
    # with --sink-addr -- so a caller knows which From address to drive
    # EmailSubmission/set with.
    if [ -n "${FAKESMTP_HTTP_ADDR:-}" ]; then
        echo "FAKESMTP_HTTP_ADDR=$FAKESMTP_HTTP_ADDR"
        echo "FAKESMTP_SUBMITTING_IDENTITIES=alice-work@foreign.example"
    fi
    # Fake FCM endpoint's status API (GET/DELETE /messages) — how a
    # caller confirms a push reached the fake for a given registration
    # token (re #334).
    echo "FAKEFCM_HTTP_ADDR=$FAKEFCM_HTTP_ADDR"
    # Fake RFC 8058 one-click unsubscribe origin's base URL (re #412).
    # Append /ok or /fail to drive Email/unsubscribe's success/failure
    # paths from a seeded message's List-Unsubscribe header; GET/DELETE
    # <FAKE_UNSUBSCRIBE_URL>/requests inspects/clears recorded POSTs.
    echo "FAKE_UNSUBSCRIBE_URL=$FAKE_UNSUBSCRIBE_URL"
    # Fake herold app (issue #522): origin and app id. Its thread actions
    # are offered to alice@$SEED_DOMAIN on the seeded thread "Old
    # computers to give away"; GET/DELETE <FAKE_APP_ORIGIN>/requests
    # inspects/clears the invocations it received.
    echo "FAKE_APP_ORIGIN=$FAKE_APP_ORIGIN"
    echo "FAKE_APP_ID=$FAKE_APP_ID"
    # Fake Google (issue #574): OAuth + Calendar API origin. GET
    # <FAKEGCAL_URL>/_events lists the events stored in the fake Google
    # calendar, DELETE clears them; the Google Calendar OAuth client row
    # and the calendar-google plugin already point at it.
    echo "FAKEGCAL_URL=$FAKEGCAL_URL"
    # Fake releases API (issue #583): FAKERELEASES_URL is the releases
    # list endpoint [android_update] polls; it publishes android-v99.0.0
    # (versionCode 990000), served by herold at GET /api/v1/android/update.
    echo "FAKERELEASES_URL=$FAKERELEASES_URL"
    # Fake IMAP server and the ways to have an external account's sign-in
    # refused (re #607); GET /api/v1/me/external-accounts reports them.
    echo "FAKEIMAP_ADDR=127.0.0.1:$FAKEIMAP_PORT"
    echo "FAKEIMAP_USER=$FAKEIMAP_USER"
    echo "FAKEIMAP_PASSWORD=$FAKEIMAP_PASSWORD"
    echo "FAKEIMAP_CONTROL_URL=$FAKEIMAP_CONTROL_URL"
    echo "REFUSE_IMAP=curl -X POST '$FAKEIMAP_CONTROL_URL/mode?set=refused'   (set=ok to recover)"
    echo "REFUSE_CALENDAR=curl -X POST '$FAKEGCAL_URL/_revoke'   (reconnect to recover)"
    if [ -n "${FAKESMTP_HTTP_ADDR:-}" ]; then
        echo "REFUSE_SMTP_PASSWORD=curl -X POST 'http://$FAKESMTP_HTTP_ADDR/_reject?on=true'   (on=false to recover)"
        echo "REVOKE_OAUTH=curl -X POST '${FAKEIDP_TOKEN_URL%/token}/_revoke'   (SMTP and IMAP OAuth)"
    fi
    # issue #443: which [external_images] mode this instance is
    # actually running -- "internalize" unless --external-images-
    # passthrough was given. bob@$SEED_DOMAIN's INBOX carries one
    # seeded message with a remote image in either case; WITHOUT the
    # flag no remote image URL reaches the client, so a placeholder
    # there proves nothing (see the flag's warning in --help).
    echo "EXTERNAL_IMAGES_MODE=${external_images_mode:-internalize}"

    if [ "$detach" = "1" ]; then
        log "instance $id detached; supervisor pid $$ exiting"
        # Disown the children so they survive after this script exits.
        local disown_pids="$herold_pid $vite_pid"
        [ -n "${FAKEIDP_PID:-}" ] && disown_pids="$disown_pids $FAKEIDP_PID"
        [ -n "${FAKESMTP_PID:-}" ] && disown_pids="$disown_pids $FAKESMTP_PID"
        [ -n "${FAKEFCM_PID:-}" ] && disown_pids="$disown_pids $FAKEFCM_PID"
        [ -n "${FAKEUNSUBSCRIBE_PID:-}" ] && disown_pids="$disown_pids $FAKEUNSUBSCRIBE_PID"
        [ -n "${FAKEOIDC_PID:-}" ] && disown_pids="$disown_pids $FAKEOIDC_PID"
        [ -n "${FAKEAPP_PID:-}" ] && disown_pids="$disown_pids $FAKEAPP_PID"
        [ -n "${FAKEGCAL_PID:-}" ] && disown_pids="$disown_pids $FAKEGCAL_PID"
        [ -n "${FAKERELEASES_PID:-}" ] && disown_pids="$disown_pids $FAKERELEASES_PID"
        [ -n "${FAKEIMAP_PID:-}" ] && disown_pids="$disown_pids $FAKEIMAP_PID"
        # shellcheck disable=SC2086
        disown $disown_pids 2>/dev/null || true
        exit 0
    fi

    # Foreground mode: register cleanup, then block.
    # Capture fake PIDs into local vars so the cleanup closure sees them.
    local _fakeidp_pid="${FAKEIDP_PID:-}" _fakesmtp_pid="${FAKESMTP_PID:-}" _fakefcm_pid="${FAKEFCM_PID:-}" _fakeunsubscribe_pid="${FAKEUNSUBSCRIBE_PID:-}" _fakeoidc_pid="${FAKEOIDC_PID:-}" _fakeapp_pid="${FAKEAPP_PID:-}" _fakegcal_pid="${FAKEGCAL_PID:-}" _fakereleases_pid="${FAKERELEASES_PID:-}" _fakeimap_pid="${FAKEIMAP_PID:-}"
    cleanup() {
        log "tearing down instance $id"
        kill_tree "$vite_pid" TERM
        kill_tree "$herold_pid" TERM
        [ -n "$_fakeidp_pid" ] && kill_tree "$_fakeidp_pid" TERM
        [ -n "$_fakesmtp_pid" ] && kill_tree "$_fakesmtp_pid" TERM
        [ -n "$_fakefcm_pid" ] && kill_tree "$_fakefcm_pid" TERM
        [ -n "$_fakeunsubscribe_pid" ] && kill_tree "$_fakeunsubscribe_pid" TERM
        [ -n "$_fakeoidc_pid" ] && kill_tree "$_fakeoidc_pid" TERM
        [ -n "$_fakeapp_pid" ] && kill_tree "$_fakeapp_pid" TERM
        [ -n "$_fakegcal_pid" ] && kill_tree "$_fakegcal_pid" TERM
        [ -n "$_fakereleases_pid" ] && kill_tree "$_fakereleases_pid" TERM
        [ -n "$_fakeimap_pid" ] && kill_tree "$_fakeimap_pid" TERM
        sleep 1
        kill_tree "$vite_pid" KILL
        kill_tree "$herold_pid" KILL
        [ -n "$_fakeidp_pid" ] && kill_tree "$_fakeidp_pid" KILL
        [ -n "$_fakesmtp_pid" ] && kill_tree "$_fakesmtp_pid" KILL
        [ -n "$_fakefcm_pid" ] && kill_tree "$_fakefcm_pid" KILL
        [ -n "$_fakeunsubscribe_pid" ] && kill_tree "$_fakeunsubscribe_pid" KILL
        [ -n "$_fakeoidc_pid" ] && kill_tree "$_fakeoidc_pid" KILL
        [ -n "$_fakeapp_pid" ] && kill_tree "$_fakeapp_pid" KILL
        [ -n "$_fakegcal_pid" ] && kill_tree "$_fakegcal_pid" KILL
        [ -n "$_fakereleases_pid" ] && kill_tree "$_fakereleases_pid" KILL
        [ -n "$_fakeimap_pid" ] && kill_tree "$_fakeimap_pid" KILL
        rm -rf "$dir"
    }
    trap cleanup EXIT INT TERM

    log "instance $id ready; SIGINT/SIGTERM to tear down"
    # Keep the script alive without busy-waiting. Include fake PIDs so the
    # script exits if either fake process dies unexpectedly.
    local wait_pids="$herold_pid $vite_pid"
    [ -n "$_fakeidp_pid" ] && wait_pids="$wait_pids $_fakeidp_pid"
    [ -n "$_fakesmtp_pid" ] && wait_pids="$wait_pids $_fakesmtp_pid"
    [ -n "$_fakefcm_pid" ] && wait_pids="$wait_pids $_fakefcm_pid"
    [ -n "$_fakeunsubscribe_pid" ] && wait_pids="$wait_pids $_fakeunsubscribe_pid"
    [ -n "$_fakeoidc_pid" ] && wait_pids="$wait_pids $_fakeoidc_pid"
    [ -n "$_fakeapp_pid" ] && wait_pids="$wait_pids $_fakeapp_pid"
    [ -n "$_fakegcal_pid" ] && wait_pids="$wait_pids $_fakegcal_pid"
    [ -n "$_fakereleases_pid" ] && wait_pids="$wait_pids $_fakereleases_pid"
    [ -n "$_fakeimap_pid" ] && wait_pids="$wait_pids $_fakeimap_pid"
    # shellcheck disable=SC2086
    wait $wait_pids
}

# ── stop subcommand ──────────────────────────────────────────────────

# kill_tree PID SIG — send SIG to PID and every transitive descendant.
# pnpm execs node which forks Vite which forks esbuild — without a
# tree walk, SIGTERM to the root just orphans the children.
kill_tree() {
    local pid="$1" sig="${2:-TERM}"
    [ -n "$pid" ] || return 0
    local children
    children=$(pgrep -P "$pid" 2>/dev/null || true)
    for child in $children; do
        kill_tree "$child" "$sig"
    done
    kill -"$sig" "$pid" 2>/dev/null || true
}

cmd_stop() {
    local id="${1:-}"
    [ -n "$id" ] || die "stop: missing instance id"
    local dir="$INSTANCES_DIR/$id"
    local state="$dir/.state"
    [ -s "$state" ] || die "stop: no state file at $state"
    # shellcheck disable=SC1090
    source "$state"

    log "stopping instance $INSTANCE_ID"
    kill_tree "$VITE_PID" TERM
    kill_tree "$HEROLD_PID" TERM
    [ -n "${FAKEIDP_PID:-}" ] && kill_tree "$FAKEIDP_PID" TERM
    [ -n "${FAKESMTP_PID:-}" ] && kill_tree "$FAKESMTP_PID" TERM
    [ -n "${FAKEFCM_PID:-}" ] && kill_tree "$FAKEFCM_PID" TERM
    [ -n "${FAKEUNSUBSCRIBE_PID:-}" ] && kill_tree "$FAKEUNSUBSCRIBE_PID" TERM
    [ -n "${FAKEOIDC_PID:-}" ] && kill_tree "$FAKEOIDC_PID" TERM
    [ -n "${FAKEAPP_PID:-}" ] && kill_tree "$FAKEAPP_PID" TERM
    [ -n "${FAKEGCAL_PID:-}" ] && kill_tree "$FAKEGCAL_PID" TERM
    [ -n "${FAKERELEASES_PID:-}" ] && kill_tree "$FAKERELEASES_PID" TERM
    [ -n "${FAKEIMAP_PID:-}" ] && kill_tree "$FAKEIMAP_PID" TERM
    local deadline=$(( $(date +%s) + 5 ))
    while [ "$(date +%s)" -lt "$deadline" ]; do
        local all_dead=1
        kill -0 "$VITE_PID" 2>/dev/null && all_dead=0
        kill -0 "$HEROLD_PID" 2>/dev/null && all_dead=0
        [ -n "${FAKEIDP_PID:-}" ] && kill -0 "$FAKEIDP_PID" 2>/dev/null && all_dead=0
        [ -n "${FAKESMTP_PID:-}" ] && kill -0 "$FAKESMTP_PID" 2>/dev/null && all_dead=0
        [ -n "${FAKEFCM_PID:-}" ] && kill -0 "$FAKEFCM_PID" 2>/dev/null && all_dead=0
        [ -n "${FAKEUNSUBSCRIBE_PID:-}" ] && kill -0 "$FAKEUNSUBSCRIBE_PID" 2>/dev/null && all_dead=0
        [ -n "${FAKEOIDC_PID:-}" ] && kill -0 "$FAKEOIDC_PID" 2>/dev/null && all_dead=0
        [ -n "${FAKEAPP_PID:-}" ] && kill -0 "$FAKEAPP_PID" 2>/dev/null && all_dead=0
        [ -n "${FAKEGCAL_PID:-}" ] && kill -0 "$FAKEGCAL_PID" 2>/dev/null && all_dead=0
        [ -n "${FAKERELEASES_PID:-}" ] && kill -0 "$FAKERELEASES_PID" 2>/dev/null && all_dead=0
        [ -n "${FAKEIMAP_PID:-}" ] && kill -0 "$FAKEIMAP_PID" 2>/dev/null && all_dead=0
        [ "$all_dead" = "1" ] && break
        sleep 0.2
    done
    kill_tree "$VITE_PID" KILL
    kill_tree "$HEROLD_PID" KILL
    [ -n "${FAKEIDP_PID:-}" ] && kill_tree "$FAKEIDP_PID" KILL
    [ -n "${FAKESMTP_PID:-}" ] && kill_tree "$FAKESMTP_PID" KILL
    [ -n "${FAKEFCM_PID:-}" ] && kill_tree "$FAKEFCM_PID" KILL
    [ -n "${FAKEUNSUBSCRIBE_PID:-}" ] && kill_tree "$FAKEUNSUBSCRIBE_PID" KILL
    [ -n "${FAKEOIDC_PID:-}" ] && kill_tree "$FAKEOIDC_PID" KILL
    [ -n "${FAKEAPP_PID:-}" ] && kill_tree "$FAKEAPP_PID" KILL
    [ -n "${FAKEGCAL_PID:-}" ] && kill_tree "$FAKEGCAL_PID" KILL
    [ -n "${FAKERELEASES_PID:-}" ] && kill_tree "$FAKERELEASES_PID" KILL
    [ -n "${FAKEIMAP_PID:-}" ] && kill_tree "$FAKEIMAP_PID" KILL
    rm -rf "$dir"
}

# ── list subcommand ──────────────────────────────────────────────────

cmd_list() {
    [ -d "$INSTANCES_DIR" ] || return 0
    local d age now=$(date +%s)
    for d in "$INSTANCES_DIR"/*/; do
        [ -d "$d" ] || continue
        local state="$d.state"
        [ -s "$state" ] || continue
        # shellcheck disable=SC1090
        ( source "$state"
          age=$(( now - STARTED_AT ))
          local alive="dead"
          if kill -0 "$HEROLD_PID" 2>/dev/null && kill -0 "$VITE_PID" 2>/dev/null; then
              alive="up"
          fi
          printf '%s\t%s\t%s\t%s\t%ss\n' "$INSTANCE_ID" "$alive" "$SUITE_URL" "$BACKEND_URL" "$age"
        )
    done
}

# ── gc subcommand ────────────────────────────────────────────────────

cmd_gc() {
    [ -d "$INSTANCES_DIR" ] || return 0
    local d
    for d in "$INSTANCES_DIR"/*/; do
        [ -d "$d" ] || continue
        local state="$d.state"
        if [ ! -s "$state" ]; then
            log "gc: removing $d (no state file)"
            rm -rf "$d"
            continue
        fi
        # shellcheck disable=SC1090
        ( source "$state"
          if ! kill -0 "$HEROLD_PID" 2>/dev/null && ! kill -0 "$VITE_PID" 2>/dev/null; then
              log "gc: removing dead instance $INSTANCE_ID ($d)"
              rm -rf "$d"
          fi
        )
    done
}

# ── dispatch ─────────────────────────────────────────────────────────

case "${1:-}" in
    start) shift; cmd_start "$@" ;;
    stop)  shift; cmd_stop "$@" ;;
    list)  shift; cmd_list "$@" ;;
    gc)    shift; cmd_gc "$@" ;;
    -h|--help|"")
        sed -n '2,/^set -euo/p' "$0" | sed -e 's/^# \{0,1\}//' -e '$d' >&2
        exit 0
        ;;
    *) die "unknown subcommand: $1 (try start|stop|list|gc)" ;;
esac
