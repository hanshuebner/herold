#!/usr/bin/env bash
# test-train-ci-retry.sh -- exercises train.sh's CI watch against a server
# that fails intermittently (re #454-era gate hardening).
#
# A batch is watched for twenty minutes or more, so a transient DNS or
# network failure inside that window is expected. The watch must ride one
# out and go on to stamp a run that succeeds, and it must still give up
# when the server is unreachable for good. Both are asserted here, because
# a watch that ends on the first blip looks exactly like a watch
# reporting a failed batch.
#
# The stub serves canned JSON from files, so no network is involved.

set -euo pipefail

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

# A stub `curl` on PATH ahead of the real one. It fails for the first
# $STUB_FAILURES calls against the run endpoint, then answers success.
mkdir -p "$WORK/bin"
cat >"$WORK/bin/curl" <<'STUB'
#!/usr/bin/env bash
url=${*: -1}
counter=$STUB_COUNTER
case "$url" in
    *"/herold/herold/builds?pipeline=ci&commit=deadbeef"*"&ref=refs%2Fheads%2Ftrain")
        printf '[{"number":99,"state":"running"},{"number":98,"state":"cancelled"}]'
        exit 0
        ;;
    *"/herold/herold/builds/99")
        n=0
        [ -f "$counter" ] && n=$(cat "$counter")
        n=$((n + 1))
        printf '%s' "$n" >"$counter"
        if [ "$n" -le "${STUB_FAILURES:-0}" ]; then
            echo "curl: (6) Could not resolve host: stub.invalid" >&2
            exit 6
        fi
        printf '{"number":99,"state":"passed","steps":[{"name":"test sqlite","state":"passed"}]}'
        exit 0
        ;;
esac
exit 1
STUB
chmod +x "$WORK/bin/curl"

# train.sh runs a command when sourced, so drive wait_for_ci_run through a
# harness that defines only what it needs: the script's helpers, with git
# and the stamp file pointed at the scratch directory.
cat >"$WORK/harness.sh" <<'HARNESS'
set -euo pipefail
api_base=${TRAIN_API_BASE:-https://stub.invalid}
ci_project=herold/herold
ci_pipeline=ci
poll_interval=${TRAIN_CI_POLL_INTERVAL:-0}
ci_fetch_attempts=${TRAIN_CI_FETCH_ATTEMPTS:-12}
stamp_file=$STAMP_FILE
TRAIN=train

die() { echo "train: $*" >&2; exit 1; }
ci_token() { printf '%s' "${SCHAUFENSTER_TOKEN:-}"; }
git() { case "$*" in "rev-parse --short "*) printf 'deadbee\n' ;; *) command git "$@" ;; esac; }

# The functions under test, taken verbatim from train.sh.
functions=
for f in api_get urlencode run_address find_ci_run run_get run_get_persistent ci_run_in_progress print_steps summarize_ci_failure watch_run wait_for_ci_run; do
    functions="$functions
$(sed -n "/^$f() {/,/^}/p" "$TRAIN_SH")"
done
eval "$functions"

wait_for_ci_run "$SHA"
HARNESS

drive() {
    local failures=$1 attempts=$2 log=$3
    : >"$WORK/counter"
    rm -f "$WORK/stamp"
    set +e
    STUB_FAILURES=$failures \
    STUB_COUNTER="$WORK/counter" \
    TRAIN_CI_FETCH_ATTEMPTS=$attempts \
    TRAIN_CI_POLL_INTERVAL=0 \
    SCHAUFENSTER_TOKEN=stub-token \
    STAMP_FILE="$WORK/stamp" \
    TRAIN_SH="$SCRIPT_DIR/train.sh" \
    SHA=deadbeefdeadbeefdeadbeefdeadbeefdeadbeef \
    PATH="$WORK/bin:$PATH" \
        bash "$WORK/harness.sh" >"$log" 2>&1
    local rc=$?
    set -e
    return $rc
}

# 1. A transient failure inside the window must not end the watch: the
#    run succeeds afterwards and the batch is stamped.
if ! drive 2 12 "$WORK/transient.log"; then
    echo "--- output ---" >&2
    cat "$WORK/transient.log" >&2
    fail "a transient fetch failure ended the watch"
fi
grep -q "retrying" "$WORK/transient.log" || fail "the retry was not reported"
[ -f "$WORK/stamp" ] || fail "a run that succeeded after a blip was not stamped"

# 2. A server that never answers must still end the watch, rather than
#    polling forever, and must not stamp anything.
if drive 99 3 "$WORK/permanent.log"; then
    fail "an unreachable server did not end the watch"
fi
grep -q "after 3 consecutive attempts" "$WORK/permanent.log" \
    || fail "giving up did not say how many attempts were made"
[ -f "$WORK/stamp" ] && fail "an abandoned watch stamped the batch"

echo "PASS: train.sh's CI watch rides out a blip and still gives up on an outage"
