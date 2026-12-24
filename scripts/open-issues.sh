#!/usr/bin/env bash
# open-issues.sh -- one line per open herold issue, for building the
# /work-tickets work-list.
#
# Usage: scripts/open-issues.sh [--all]
#
# Prints `number<TAB>labels<TAB>updated<TAB>title`, sorted ascending by
# number, labels comma-separated. By default the parked issues (labels
# waiting-for-feedback, decisions-required, deferred, superseded) are left
# out; --all prints every open issue.
#
# Authenticates with $SCHAUFENSTER_TOKEN, or else with the token in
# ~/.config/schaufenster/token; the scope `read` is enough. Any response that
# is not a JSON array (an HTTP error, a refusal, a truncated body) stops the
# script with a non-zero exit and the response on stderr, so a failed listing
# never reads as a short or empty queue.
#
# Environment:
#   SCHAUFENSTER_TOKEN    default: the content of ~/.config/schaufenster/token
#   SCHAUFENSTER_PROJECT  default https://code.netzhansa.com/herold/herold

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

token=${SCHAUFENSTER_TOKEN:-$(cat ~/.config/schaufenster/token 2>/dev/null || true)}
if [[ -z $token ]]; then
    echo "open-issues.sh: no token: set SCHAUFENSTER_TOKEN or write ~/.config/schaufenster/token" >&2
    exit 1
fi
project=${SCHAUFENSTER_PROJECT:-https://code.netzhansa.com/herold/herold}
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
        -H @<(printf 'Authorization: Bearer %s' "$token") \
        -H "Accept: application/json" \
        "$project/issues?state=open&limit=100&page=$page"); then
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
        | select(.pull_request | not)
        | .labels as $names
        | select($all == 1 or ($names - $parked) == $names)
        | [.number, ($names | join(",")), .updated, .title]
        | @tsv' <<<"$body")$'\n'
    page=$((page + 1))
done

printf '%s' "$rows" | sed '/^$/d' | sort -n -k1,1
