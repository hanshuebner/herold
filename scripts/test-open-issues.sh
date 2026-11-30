#!/usr/bin/env bash
# test-open-issues.sh -- exercises scripts/open-issues.sh against a stub
# curl that serves canned issue pages.
#
# Covers: paging until an empty page, parked labels filtered by default and
# kept with --all, ascending sort, and the failure path for a response that
# is not an issue list -- the scope refusal Forgejo returns for a token
# without read:issue, which must fail the script instead of reading as a
# page of two entries.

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
if [[ $STUB_MODE == refuse ]]; then
    printf '{"message":"token does not have at least one of required scope(s): [read:issue]","url":"https://stub.invalid/api/swagger"}'
    exit 0
fi
page=${url##*page=}
f="$STUB_PAGES/$page.json"
if [[ -f $f ]]; then cat "$f"; else printf '[]'; fi
STUB
chmod +x "$WORK/bin/curl"

cat >"$WORK/pages/1.json" <<'JSON'
[
  {"number": 574, "title": "Calendar card", "updated_at": "2026-11-30T12:32:41+01:00",
   "labels": [{"name": "enhancement"}, {"name": "webmail"}]},
  {"number": 573, "title": "Next unread", "updated_at": "2026-11-30T07:00:00+01:00",
   "labels": [{"name": "enhancement"}, {"name": "waiting-for-feedback"}]}
]
JSON
cat >"$WORK/pages/2.json" <<'JSON'
[
  {"number": 12, "title": "Old bug", "updated_at": "2026-05-01T00:00:00+02:00",
   "labels": [{"name": "bug"}, {"name": "triage"}]},
  {"number": 11, "title": "Blocked", "updated_at": "2026-05-01T00:00:00+02:00",
   "labels": [{"name": "decisions-required"}]}
]
JSON

run() {
    PATH="$WORK/bin:$PATH" STUB_PAGES="$WORK/pages" FORGEJO_TOKEN=stub \
        FORGEJO_API=https://stub.invalid "$SCRIPT_DIR/open-issues.sh" "$@"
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

STUB_MODE=refuse
if err=$(run 2>&1); then
    fail "scope refusal exited 0 with output: $err"
fi
[[ $err == *"not an issue list"* ]] || fail "scope refusal message: $err"

echo "test-open-issues.sh: ok"
