#!/usr/bin/env bash
# test-train-ci-summary.sh -- exercises wait_for_ci_run's failure summary
# against a run whose steps mix passed, reused, failed, skipped and
# cancelled states (re #466).
#
# The summary must name the failed step with the address of its log, must
# not mention a step that passed or was reused, and must report the steps
# that did not run apart from the failure. A run that could not be planned
# has no steps; the summary then gives what the server says about it.
#
# The stub serves canned JSON, so no network is involved.

set -euo pipefail

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

mkdir -p "$WORK/bin"
cat >"$WORK/bin/curl" <<'STUB'
#!/usr/bin/env bash
url=${*: -1}
case "$url" in
    *"/herold/herold/builds?pipeline=ci&commit=deadbeef"*)
        printf '[{"number":2530,"state":"failed"}]'
        exit 0
        ;;
    *"/herold/herold/builds/2530")
        cat "$RUN_FIXTURE"
        exit 0
        ;;
esac
exit 1
STUB
chmod +x "$WORK/bin/curl"

cat >"$WORK/run.json" <<'JSON'
{"number":2530,"state":"failed","problem":"web failed","steps":[
  {"state":"passed","name":"static checks"},
  {"state":"reused","name":"test sqlite"},
  {"state":"failed","name":"web"},
  {"state":"skipped","name":"browser"},
  {"state":"cancelled","name":"protocols"}
]}
JSON
cat >"$WORK/unplanned.json" <<'JSON'
{"number":2530,"state":"failed","problem":"ci.ts:3: Unexpected token"}
JSON

cat >"$WORK/harness.sh" <<'HARNESS'
set -euo pipefail
api_base=${TRAIN_API_BASE:-https://stub.invalid}
ci_project=herold/herold
ci_pipeline=ci
poll_interval=0
ci_fetch_attempts=1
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
    set +e
    SCHAUFENSTER_TOKEN=stub-token \
    STAMP_FILE="$WORK/stamp" \
    TRAIN_SH="$SCRIPT_DIR/train.sh" \
    SHA=deadbeefdeadbeefdeadbeefdeadbeefdeadbeef \
    RUN_FIXTURE=$1 \
    PATH="$WORK/bin:$PATH" \
        bash "$WORK/harness.sh" >"$WORK/out.log" 2>"$WORK/err.log"
    rc=$?
    set -e
    [ "$rc" -ne 0 ] || fail "a run that failed must exit non-zero"
    [ -f "$WORK/stamp" ] && fail "a failed run must not stamp the batch as verified"
    return 0
}

drive "$WORK/run.json"
grep -q "  failed step: web (https://stub.invalid/herold/herold/builds/2530/steps/web)" "$WORK/err.log" \
    || fail "the failed step was not named with the address of its log"
[ "$(grep -c "failed step:" "$WORK/err.log")" -eq 1 ] \
    || fail "a step that did not fail was reported as failed"
grep -qE "static checks|test sqlite" "$WORK/err.log" \
    && fail "a step that passed or was reused appears in the failure summary"
grep -q "did not run (skipped).*browser" "$WORK/err.log" \
    || fail "the skipped step was not reported as a consequence"
grep -q "did not run (cancelled).*protocols" "$WORK/err.log" \
    || fail "the cancelled step was not reported as a consequence"

drive "$WORK/unplanned.json"
grep -q "ci.ts:3: Unexpected token" "$WORK/err.log" \
    || fail "the reason why a run could not be planned is missing"

echo "PASS: the failure summary names the failed step, leaves out what passed, and reports what did not run apart"
