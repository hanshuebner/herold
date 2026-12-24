#!/usr/bin/env bash
# train.sh -- the batch train.
#
# Agent commits land on the `train` branch. The pipeline ci/ci.ts runs the
# full suite (static checks, tests on both backends, web, browser, fuzz,
# conformance) on every push to `train`. `train.sh verify` rebases the
# train onto origin/main, pushes, and watches that run to its end;
# `train.sh ship` then fast-forwards `main` to the verified tip. The
# pipeline ci/deploy.ts on `main` takes over the outcome of every step
# that passed on the train for the same files, builds the binaries and the
# image, publishes the release and deploys it.
#
# Commands:
#   open              reset `train` to origin/main (refuses while unshipped
#                     commits sit on the train)
#   status            what is on the train, whether main moved, verify
#                     stamp, and the CI run for the tip when one exists
#   land <sha>...     cherry-pick commits onto the train and push them
#   verify            rebase the train onto origin/main, push, wait until
#                     the ci run on the train tip has passed, record the
#                     tip
#   verify --local    run `make verify-batch` in the train worktree and
#                     record the tip
#   ship              fast-forward main to the verified commit (the train
#                     may already carry newer, unverified commits)
#   abort             drop the train's unshipped commits (needs --yes)
#   hotfix            the maintainer's hotfix button from a terminal:
#                     start ci/hotfix.ts on the train tip, which moves main
#                     to it after fast gates only, releases and deploys it;
#                     the full suite runs on main meanwhile. Watches the run
#                     until the tip is live. Interactive terminals only;
#                     agents never run it (CLAUDE.md, train rules).
#
# Environment:
#   TRAIN_BRANCH      branch name (default: train)
#   TRAIN_WORKTREE    worktree used by verify/land
#                     (default: <repo>/.claude/worktrees/train)
#   TRAIN_API_BASE    address of the server (default:
#                     https://code.netzhansa.com); override to point
#                     `verify`'s polling at a stub for testing
#   TRAIN_CI_POLL_INTERVAL
#                     seconds between CI status polls (default: 30)
#   SCHAUFENSTER_TOKEN
#                     access token for reading runs, and for starting one
#                     with `hotfix`; falls back to
#                     ~/.config/schaufenster/token when unset
#   HEROLD_PG_DSN     Postgres DSN for `verify --local`'s batch gate; when
#                     unset, that path creates the throwaway database
#                     herold_train through `psql -U <user> -d postgres`
#   TRAIN_PG_ADMIN_USER
#                     psql superuser for creating the throwaway database
#                     used by `verify --local` (default: the current user)
#
# Contributors push with:
#   git fetch origin && git rebase origin/train && git push origin HEAD:train

set -euo pipefail

TRAIN=${TRAIN_BRANCH:-train}
REMOTE=origin

repo_root=$(git rev-parse --show-toplevel)
common_dir=$(git rev-parse --git-common-dir)
case "$common_dir" in
    /*) ;;
    *) common_dir="$repo_root/$common_dir" ;;
esac
stamp_file="$common_dir/train-verified"
worktree=${TRAIN_WORKTREE:-$repo_root/.claude/worktrees/train}

api_base=${TRAIN_API_BASE:-https://code.netzhansa.com}
poll_interval=${TRAIN_CI_POLL_INTERVAL:-30}
# How many consecutive run-status fetches may fail before the watch gives
# up. At the default interval that rides out six minutes of a server or
# resolver outage while a run continues.
ci_fetch_attempts=${TRAIN_CI_FETCH_ATTEMPTS:-12}
ci_project=herold/herold
ci_pipeline=ci

usage() {
    sed -n '2,56p' "$0" | sed 's/^# \{0,1\}//'
    exit 2
}

die() {
    echo "train: $*" >&2
    exit 1
}

fetch() {
    git fetch -q "$REMOTE" --prune
}

remote_train_exists() {
    git rev-parse -q --verify "refs/remotes/$REMOTE/$TRAIN" >/dev/null 2>&1
}

unshipped() {
    # Commits on the train that main does not have.
    git rev-list "$REMOTE/main..$REMOTE/$TRAIN"
}

main_ahead() {
    # Commits on main that the train does not have.
    git rev-list "$REMOTE/$TRAIN..$REMOTE/main"
}

# ci_token prints the access token on stdout and returns 0, or returns 1
# with nothing printed when none is configured. It does not die: callers
# that need the token (verify's CI wait) check explicitly and die with a
# clear message; callers for whom CI info is a nice-to-have (status) treat
# a missing token as "skip the CI line" rather than a hard failure.
ci_token() {
    if [ -n "${SCHAUFENSTER_TOKEN:-}" ]; then
        printf '%s' "$SCHAUFENSTER_TOKEN"
        return 0
    fi
    if [ -f "$HOME/.config/schaufenster/token" ]; then
        cat "$HOME/.config/schaufenster/token"
        return 0
    fi
    return 1
}

# api_get <path> issues an authenticated GET below $api_base and prints the
# JSON body. curl reads the token from a file descriptor, which keeps it out
# of the process list.
api_get() {
    curl -fsS --max-time 90 -H @<(printf 'Authorization: Bearer %s' "$(ci_token 2>/dev/null)") \
        -H "Accept: application/json" "${api_base}$1"
}

urlencode() {
    jq -rn --arg v "$1" '$v | @uri'
}

run_address() {
    printf '%s/%s/builds/%s' "$api_base" "$ci_project" "$1"
}

# find_ci_run <sha> prints the number of the newest ci run for commit <sha>
# on the $TRAIN branch, or fails.
find_ci_run() {
    local sha=$1 body number
    body=$(api_get "/${ci_project}/builds?pipeline=${ci_pipeline}&commit=$(urlencode "$sha")&ref=$(urlencode "refs/heads/$TRAIN")") || return 1
    number=$(printf '%s' "$body" | jq -r '.[0]?.number // empty')
    [ -n "$number" ] || return 1
    printf '%s\n' "$number"
}

run_get() {
    api_get "/${ci_project}/builds/$1"
}

# run_get_persistent <number> prints the run JSON, re-trying while the
# fetch keeps failing. A CI run is watched for twenty minutes or more, so
# a transient DNS or network failure during that window is expected;
# ending the watch on one would discard a run that is still progressing
# and leave the batch unstamped even when it goes on to succeed. Only
# $ci_fetch_attempts consecutive failures end it, which distinguishes a
# blip from the server being genuinely unreachable.
run_get_persistent() {
    local number=$1 body attempt=1
    while :; do
        if body=$(run_get "$number" 2>/dev/null); then
            printf '%s' "$body"
            return 0
        fi
        if [ "$attempt" -ge "$ci_fetch_attempts" ]; then
            return 1
        fi
        echo "train: [$(date +%H:%M:%S)] run status fetch failed (attempt $attempt/$ci_fetch_attempts); retrying in ${poll_interval}s" >&2
        attempt=$((attempt + 1))
        sleep "$poll_interval"
    done
}

# ci_run_in_progress <state> returns 0 (true) while the run is still
# planned or executing. Anything else -- passed, failed, cancelled, or a
# state this script doesn't know about -- is treated as terminal so
# `verify` never polls forever on an unrecognised state.
ci_run_in_progress() {
    case "$1" in
        waiting | ready | running) return 0 ;;
        *) return 1 ;;
    esac
}

# print_ci_status <sha> prints a one-line "ci run: ..." summary for the
# newest ci run of commit <sha>, or nothing at all when no token is
# configured or no run is found yet -- this is best-effort status
# decoration, not something `status` should fail over.
print_ci_status() {
    local sha=$1 number run_json
    ci_token >/dev/null 2>&1 || return 0
    number=$(find_ci_run "$sha" 2>/dev/null) || return 0
    run_json=$(run_get "$number" 2>/dev/null) || return 0
    echo "ci run:     #$number $(printf '%s' "$run_json" | jq -r '.state') ($(run_address "$number"))"
}

# print_steps <run_json> prints one "state TAB name" line per step. A
# reused step took over the outcome of an earlier run with the same files.
print_steps() {
    printf '%s' "$1" | jq -r '.steps[]? | "  " + .state + "\t" + .name'
}

# summarize_ci_failure <run_json> prints the failure summary for a run
# that did not pass: what the server says about the run itself (a pipeline
# that could not be planned has no steps), one "failed step" line with the
# address of its log per step that genuinely failed, then one "did not
# run" line per step that was skipped or cancelled as a consequence. The
# two are kept apart so the real failure stands out (see #466).
summarize_ci_failure() {
    local run_json=$1 number failed blocked problem
    number=$(printf '%s' "$run_json" | jq -r '.number')
    problem=$(printf '%s' "$run_json" | jq -r '.problem // empty')
    failed=$(printf '%s' "$run_json" | jq -r --arg run "$(run_address "$number")" \
        '.steps[]? | select(.state == "failed") | "  failed step: " + .name + " (" + $run + "/steps/" + (.name | @uri) + ")"')
    blocked=$(printf '%s' "$run_json" | jq -r '.steps[]? | select(.state != "passed" and .state != "reused" and .state != "failed") | "  did not run (" + .state + "), a consequence of the failure above: " + .name')
    if [ -n "$problem" ]; then
        printf '  %s\n' "$problem"
    fi
    if [ -n "$failed" ]; then
        printf '%s\n' "$failed"
    else
        echo "  (no step reported state \"failed\"; inspect the run itself)"
    fi
    if [ -n "$blocked" ]; then
        printf '%s\n' "$blocked"
    fi
}

# watch_run <number> polls a run until it reaches a terminal state,
# printing step-level progress each poll, and leaves its JSON in
# $watched_run and its state in $watched_state.
watch_run() {
    local number=$1
    echo "train: watching $(run_address "$number")"
    while :; do
        watched_run=$(run_get_persistent "$number") || die "could not fetch run $number from $api_base after $ci_fetch_attempts consecutive attempts; the watch is abandoned, not the run ($(run_address "$number"))"
        watched_state=$(printf '%s' "$watched_run" | jq -r '.state')
        echo "train: [$(date +%H:%M:%S)] run state: $watched_state"
        print_steps "$watched_run"
        ci_run_in_progress "$watched_state" || break
        sleep "$poll_interval"
    done
}

# wait_for_ci_run <sha> watches the ci run for commit <sha>. If it passes,
# <sha> goes into the stamp file; any other end prints the failure summary
# (summarize_ci_failure) and exits 1.
wait_for_ci_run() {
    local sha=$1 number
    ci_token >/dev/null 2>&1 || die "no access token: set \$SCHAUFENSTER_TOKEN or ~/.config/schaufenster/token"
    echo "train: locating the ci run for $(git rev-parse --short "$sha") on $TRAIN..."
    number=$(find_ci_run "$sha") || die "no ci run found yet for $(git rev-parse --short "$sha"); the push may not have registered yet -- retry in a few seconds (a tip marked [skip ci] starts none)"
    watch_run "$number"
    if [ "$watched_state" = "passed" ]; then
        echo "$sha" >"$stamp_file"
        echo "train: CI run #$number passed for $(git rev-parse --short "$sha"); run 'train.sh ship'"
    else
        echo "train: CI run #$number ended with state $watched_state" >&2
        summarize_ci_failure "$watched_run" >&2
        exit 1
    fi
}

cmd_open() {
    fetch
    if remote_train_exists && [ -n "$(unshipped)" ]; then
        die "$(unshipped | wc -l | tr -d ' ') unshipped commit(s) on $REMOTE/$TRAIN; run 'train.sh status', then ship or abort"
    fi
    git push -q --force-with-lease="refs/heads/$TRAIN" "$REMOTE" "$REMOTE/main:refs/heads/$TRAIN"
    rm -f "$stamp_file"
    echo "train: $TRAIN opened at $(git rev-parse --short "$REMOTE/main")"
}

cmd_status() {
    fetch
    remote_train_exists || die "$REMOTE/$TRAIN does not exist; run 'train.sh open'"
    local tip
    tip=$(git rev-parse "$REMOTE/$TRAIN")
    echo "train tip:  $(git rev-parse --short "$tip")"
    echo "main tip:   $(git rev-parse --short "$REMOTE/main")"
    local n
    n=$(unshipped | wc -l | tr -d ' ')
    echo "unshipped:  $n commit(s)"
    if [ "$n" -gt 0 ]; then
        git log --oneline "$REMOTE/main..$REMOTE/$TRAIN"
    fi
    if [ -n "$(main_ahead)" ]; then
        echo "main moved: $(main_ahead | wc -l | tr -d ' ') commit(s) on main are not on the train; verify rebases"
    fi
    if [ -f "$stamp_file" ]; then
        local stamped
        stamped=$(cat "$stamp_file")
        if [ "$stamped" = "$tip" ]; then
            echo "verified:   yes ($(git rev-parse --short "$stamped")), ready to ship"
        else
            echo "verified:   stale ($(git rev-parse --short "$stamped") is not the tip)"
        fi
    else
        echo "verified:   no"
    fi
    print_ci_status "$tip"
}

ensure_worktree() {
    fetch
    remote_train_exists || die "$REMOTE/$TRAIN does not exist; run 'train.sh open'"
    if [ ! -d "$worktree" ]; then
        git worktree add -q "$worktree" "$REMOTE/$TRAIN"
    fi
    git -C "$worktree" checkout -q -B "$TRAIN" "$REMOTE/$TRAIN"
    if [ -n "$(git -C "$worktree" status --porcelain)" ]; then
        die "train worktree $worktree is dirty"
    fi
}

cmd_land() {
    [ $# -ge 1 ] || usage
    ensure_worktree
    git -C "$worktree" cherry-pick -x "$@"
    git -C "$worktree" push -q "$REMOTE" "$TRAIN:$TRAIN"
    echo "train: landed $# commit(s); tip $(git -C "$worktree" rev-parse --short HEAD)"
}

rebase_train() {
    if [ -n "$(main_ahead)" ]; then
        echo "train: rebasing onto $REMOTE/main ($(main_ahead | wc -l | tr -d ' ') new commit(s) on main)"
        git -C "$worktree" rebase -q "$REMOTE/main"
        git -C "$worktree" push -q --force-with-lease="refs/heads/$TRAIN:refs/remotes/$REMOTE/$TRAIN" "$REMOTE" "$TRAIN:$TRAIN"
        fetch
    fi
}

ensure_pg_dsn() {
    if [ -n "${HEROLD_PG_DSN:-}" ]; then
        return
    fi
    local admin=${TRAIN_PG_ADMIN_USER:-$(id -un)}
    if ! command -v psql >/dev/null 2>&1; then
        die "HEROLD_PG_DSN is unset and psql is not installed; the batch gate needs both backends"
    fi
    if ! psql -X -U "$admin" -d postgres -tAc "select 1" >/dev/null 2>&1; then
        die "HEROLD_PG_DSN is unset and psql -U $admin cannot reach the local server; the batch gate needs both backends"
    fi
    if [ "$(psql -X -U "$admin" -d postgres -tAc "select 1 from pg_database where datname='herold_train'")" != "1" ]; then
        psql -X -U "$admin" -d postgres -qc "CREATE DATABASE herold_train OWNER herold"
    fi
    export HEROLD_PG_DSN="postgres://herold:herold@127.0.0.1:5432/herold_train?sslmode=disable"
    echo "train: postgres leg uses herold_train"
}

cmd_verify() {
    if [ "${1:-}" = "--local" ]; then
        cmd_verify_local
        return
    fi
    [ $# -eq 0 ] || usage
    ensure_worktree
    rebase_train
    local tip
    tip=$(git -C "$worktree" rev-parse HEAD)
    [ "$tip" = "$(git rev-parse "$REMOTE/$TRAIN")" ] || die "train worktree is not at $REMOTE/$TRAIN"
    if [ -z "$(unshipped)" ]; then
        echo "train: nothing to verify, train equals main"
        exit 0
    fi
    rm -f "$stamp_file"
    echo "train: verifying $(unshipped | wc -l | tr -d ' ') commit(s) via CI, tip $(git rev-parse --short "$tip")"
    git log --oneline "$REMOTE/main..$tip"
    wait_for_ci_run "$tip"
}

cmd_verify_local() {
    ensure_worktree
    rebase_train
    local tip
    tip=$(git -C "$worktree" rev-parse HEAD)
    [ "$tip" = "$(git rev-parse "$REMOTE/$TRAIN")" ] || die "train worktree is not at $REMOTE/$TRAIN"
    if [ -z "$(unshipped)" ]; then
        echo "train: nothing to verify, train equals main"
        exit 0
    fi
    ensure_pg_dsn
    rm -f "$stamp_file"
    echo "train: verifying $(unshipped | wc -l | tr -d ' ') commit(s) locally, tip $(git rev-parse --short "$tip")"
    git log --oneline "$REMOTE/main..$tip"
    local started
    started=$(date +%s)
    if (cd "$worktree" && make verify-batch); then
        echo "$tip" >"$stamp_file"
        echo "train: verified $(git rev-parse --short "$tip") in $(( $(date +%s) - started ))s; run 'train.sh ship'"
    else
        echo "train: batch gate failed for $(git rev-parse --short "$tip")" >&2
        echo "train: find the culprit with: git -C $worktree bisect start $tip $REMOTE/main; git bisect run make verify-batch" >&2
        exit 1
    fi
}

cmd_ship() {
    fetch
    remote_train_exists || die "$REMOTE/$TRAIN does not exist"
    local tip verified
    tip=$(git rev-parse "$REMOTE/$TRAIN")
    [ -f "$stamp_file" ] || die "no verified tip recorded; run 'train.sh verify'"
    verified=$(cat "$stamp_file")
    # The train may have moved on since the gate ran; the verified commit
    # ships as long as it is still an ancestor of the train tip, and the
    # newer commits stay on the train for the next batch.
    git merge-base --is-ancestor "$verified" "$tip" || die "verified tip $(git rev-parse --short "$verified") is no longer on $REMOTE/$TRAIN; run 'train.sh verify'"
    git merge-base --is-ancestor "$REMOTE/main" "$verified" || die "main moved since verification; run 'train.sh verify'"
    local n rest
    n=$(git rev-list "$REMOTE/main..$verified" | wc -l | tr -d ' ')
    rest=$(git rev-list "$verified..$tip" | wc -l | tr -d ' ')
    git push -q "$REMOTE" "$verified:main"
    rm -f "$stamp_file"
    echo "train: shipped $n commit(s); main is at $(git rev-parse --short "$verified")"
    if [ "$rest" -gt 0 ]; then
        echo "train: $rest newer commit(s) stay on the train for the next batch"
    fi
}

cmd_hotfix() {
    [ -t 0 ] && [ -t 1 ] || die "hotfix is the maintainer's button: run it from an interactive terminal"
    fetch
    remote_train_exists || die "$REMOTE/$TRAIN does not exist"
    local tip
    tip=$(git rev-parse "$REMOTE/$TRAIN")
    [ -n "$(unshipped)" ] || die "nothing to ship, train equals main"
    git merge-base --is-ancestor "$REMOTE/main" "$tip" || die "main is not an ancestor of the train tip; run 'train.sh verify' to rebase the train first"
    echo "train: hotfix would ship $(unshipped | wc -l | tr -d ' ') commit(s) to production, tip $(git rev-parse --short "$tip"):"
    git log --oneline "$REMOTE/main..$tip"
    local answer
    read -r -p "type 'hotfix' to ship them after fast gates only: " answer
    [ "$answer" = hotfix ] || die "aborted"
    ci_token >/dev/null 2>&1 || die "no access token: set \$SCHAUFENSTER_TOKEN or ~/.config/schaufenster/token (scope write)"
    local started number
    started=$(curl -fsS --max-time 60 -X POST \
        -H @<(printf 'Authorization: Bearer %s' "$(ci_token)") -H "Content-Type: application/json" \
        "${api_base}/${ci_project}/builds" \
        -d "{\"pipeline\":\"hotfix\",\"ref\":\"$TRAIN\"}") || die "starting the hotfix failed"
    number=$(printf '%s' "$started" | jq -r '.number')
    watch_run "$number"
    if [ "$watched_state" = "passed" ]; then
        echo "train: the hotfix is live and main is at its commit; the full suite runs on main (${api_base}/${ci_project}/builds?ref=main)"
    else
        echo "train: hotfix run #$number ended with state $watched_state" >&2
        summarize_ci_failure "$watched_run" >&2
        exit 1
    fi
}

cmd_abort() {
    [ "${1:-}" = "--yes" ] || die "abort drops every unshipped commit on $REMOTE/$TRAIN; re-run with --yes"
    fetch
    git push -q --force-with-lease="refs/heads/$TRAIN" "$REMOTE" "$REMOTE/main:refs/heads/$TRAIN"
    rm -f "$stamp_file"
    echo "train: $TRAIN reset to $(git rev-parse --short "$REMOTE/main")"
}

[ $# -ge 1 ] || usage
cmd=$1
shift
case "$cmd" in
    open) cmd_open "$@" ;;
    status) cmd_status "$@" ;;
    land) cmd_land "$@" ;;
    verify) cmd_verify "$@" ;;
    ship) cmd_ship "$@" ;;
    abort) cmd_abort "$@" ;;
    hotfix) cmd_hotfix "$@" ;;
    *) usage ;;
esac
