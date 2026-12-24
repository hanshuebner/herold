#!/usr/bin/env bash
# test-open-issues.sh -- exercises scripts/open-issues.sh against a stub
# curl that serves canned issue pages.
#
# Covers: paging until an empty page, parked labels filtered by default and
# kept with --all, pull requests left out, ascending sort, the token from the
# environment and from its file, and the failure paths: an answer that is an
# error object, an HTTP error, and no token at all. Each must fail the script,
# so that it never reads as a short list.

set -euo pipefail

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

mkdir -p "$WORK/bin" "$WORK/pages"
cat >"$WORK/bin/curl" <<'STUB'
#!/usr/bin/env bash
url=${*: -1}
auth=""
for a in "$@"; do
    [[ $a == @* ]] && auth=$(cat "${a#@}")
done
if [[ $auth != "Authorization: Bearer stub" ]]; then
    echo "stub curl: unexpected authorization: $auth" >&2
    exit 22
fi
refusal='{"detail":"Create one at /account.","error":"Token not valid"}'
case $STUB_MODE in
    refuse) printf '%s' "$refusal"; exit 0 ;;
    http-error) printf '%s' "$refusal"; exit 22 ;;
esac
page=${url##*page=}
f="$STUB_PAGES/$page.json"
if [[ -f $f ]]; then cat "$f"; else printf '[]'; fi
STUB
chmod +x "$WORK/bin/curl"

cat >"$WORK/pages/1.json" <<'JSON'
[
  {"number": 574, "title": "Calendar card", "updated": "2026-11-30T12:32:41+01:00",
   "labels": ["enhancement", "webmail"]},
  {"number": 573, "title": "Next unread", "updated": "2026-11-30T07:00:00+01:00",
   "labels": ["enhancement", "waiting-for-feedback"]},
  {"number": 400, "title": "A pull request", "updated": "2026-11-30T07:00:00+01:00",
   "pull_request": true, "labels": []}
]
JSON
cat >"$WORK/pages/2.json" <<'JSON'
[
  {"number": 12, "title": "Old bug", "updated": "2026-05-01T00:00:00+02:00",
   "labels": ["bug", "triage"]},
  {"number": 11, "title": "Blocked", "updated": "2026-05-01T00:00:00+02:00",
   "labels": ["decisions-required"]}
]
JSON

run() {
    PATH="$WORK/bin:$PATH" STUB_PAGES="$WORK/pages" HOME="$WORK/home" \
        SCHAUFENSTER_TOKEN="${token-stub}" SCHAUFENSTER_PROJECT=https://stub.invalid/o/r \
        "$SCRIPT_DIR/open-issues.sh" "$@"
}

tab=$'\t'

STUB_MODE=ok
export STUB_MODE
out=$(run)
expected="12${tab}bug,triage${tab}2026-05-01T00:00:00+02:00${tab}Old bug
574${tab}enhancement,webmail${tab}2026-11-30T12:32:41+01:00${tab}Calendar card"
[[ $out == "$expected" ]] || fail "actionable listing:
got:
$out
expected:
$expected"

out=$(run --all)
numbers=$(cut -f1 <<<"$out" | paste -sd' ' -)
[[ $numbers == "11 12 573 574" ]] || fail "--all listing numbers: got '$numbers'"

if err=$(token="" run 2>&1); then
    fail "run without a token exited 0 with output: $err"
fi
[[ $err == *"no token"* ]] || fail "message without a token: $err"

mkdir -p "$WORK/home/.config/schaufenster"
echo stub >"$WORK/home/.config/schaufenster/token"
[[ $(token="" run) == "$expected" ]] || fail "listing with the token from its file"

STUB_MODE=refuse
if err=$(run 2>&1); then
    fail "refusal exited 0 with output: $err"
fi
[[ $err == *"not an issue list"* ]] || fail "refusal message: $err"

STUB_MODE=http-error
if err=$(run 2>&1); then
    fail "HTTP error exited 0 with output: $err"
fi
[[ $err == *"request failed"*"Token not valid"* ]] || fail "HTTP error message: $err"

echo "test-open-issues.sh: ok"
