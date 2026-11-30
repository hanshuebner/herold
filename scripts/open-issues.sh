#!/usr/bin/env bash
# open-issues.sh -- one line per open herold issue, for building the
# /work-tickets work-list.
#
# Usage: scripts/open-issues.sh [--all]
#
# Prints `number<TAB>labels<TAB>updated_at<TAB>title`, sorted ascending by
# number, labels comma-separated. By default the parked issues (labels
# waiting-for-feedback, decisions-required, deferred, superseded) are left
# out; --all prints every open issue.
#
# Authenticates with $FORGEJO_TOKEN, which carries the read:issue scope.
# Any response that is not a JSON array (an HTTP error, a scope refusal, a
# truncated body) stops the script with a non-zero exit and the response on
# stderr, so a failed listing never reads as a short or empty queue.
#
# Environment:
#   FORGEJO_TOKEN  required
#   FORGEJO_API    default https://code.netzhansa.com/api/v1/repos/herold/herold

set -euo pipefail

all=0
case "${1:-}" in
    --all) all=1 ;;
    "") ;;
    *)
        echo "usage: $0 [--all]" >&2
        exit 2
        ;;
esac

: "${FORGEJO_TOKEN:?open-issues.sh: FORGEJO_TOKEN is not set}"
api=${FORGEJO_API:-https://code.netzhansa.com/api/v1/repos/herold/herold}
parked='["waiting-for-feedback","decisions-required","deferred","superseded"]'
# A queue far beyond the repo's size means the end-of-list signal is not
# arriving; stop there with an error.
max_pages=100

rows=""
page=1
while :; do
    if ((page > max_pages)); then
        echo "open-issues.sh: no empty page after $max_pages pages" >&2
        exit 1
    fi
    if ! body=$(curl -sS --fail-with-body --max-time 30 \
        -H "Authorization: token $FORGEJO_TOKEN" \
        "$api/issues?state=open&type=issues&limit=50&page=$page"); then
        echo "open-issues.sh: page $page request failed: $body" >&2
        exit 1
    fi
    if ! jq -e 'type == "array"' >/dev/null 2>&1 <<<"$body"; then
        echo "open-issues.sh: page $page is not an issue list: ${body:0:300}" >&2
        exit 1
    fi
    [[ $(jq length <<<"$body") -eq 0 ]] && break
    rows+=$(jq -r --argjson parked "$parked" --argjson all "$all" '
        .[]
        | [.labels[].name] as $names
        | select($all == 1 or ($names - $parked) == $names)
        | [.number, ($names | join(",")), .updated_at, .title]
        | @tsv' <<<"$body")$'\n'
    page=$((page + 1))
done

printf '%s' "$rows" | sed '/^$/d' | sort -n -k1,1
