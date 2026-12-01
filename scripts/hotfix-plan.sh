#!/usr/bin/env bash
# hotfix-plan.sh -- decide which fast gates a hotfix needs, from the diff
# between a base ref (origin/main) and HEAD (the train tip).
#
#   hotfix-plan.sh <base> packages   Go packages to test, space separated
#                                    ("./..." when go.mod or go.sum changed)
#   hotfix-plan.sh <base> store      true when a store package changed, so
#                                    the Postgres lane runs
#   hotfix-plan.sh <base> web        true when anything under web/ changed
#   hotfix-plan.sh <base> all        the three above as key=value lines
#                                    (appendable to $GITHUB_OUTPUT)
#
# A changed file maps to the nearest enclosing directory that holds Go
# files, so a change to a testdata file tests the package that owns it. A
# path with no enclosing Go package (docs, deploy, web) contributes no Go
# package.
#
# Used by .forgejo/workflows/hotfix.yml; exercised by
# scripts/test-hotfix-plan.sh.

set -euo pipefail

base=${1:-}
what=${2:-all}
[ -n "$base" ] || { echo "usage: hotfix-plan.sh <base> packages|store|web|all" >&2; exit 2; }

cd "$(git rev-parse --show-toplevel)"
files=$(git diff --name-only "$base..HEAD")

packages() {
    local all=false dirs="" f d
    while IFS= read -r f; do
        [ -n "$f" ] || continue
        case "$f" in
            go.mod | go.sum) all=true ;;
        esac
        d=$(dirname "$f")
        while [ "$d" != "." ] && ! compgen -G "$d/*.go" >/dev/null; do
            d=$(dirname "$d")
        done
        [ "$d" != "." ] || continue
        dirs="$dirs
./$d"
    done <<<"$files"
    if $all; then
        echo "./..."
        return
    fi
    printf '%s\n' "$dirs" | sed '/^$/d' | sort -u | tr '\n' ' ' | sed 's/ $//'
    echo
}

store() {
    if printf '%s\n' "$files" | grep -qE '^internal/(store|storesqlite|storepg|storeblobfs|storefts|diag/migrate)(/|$)'; then
        echo true
    else
        echo false
    fi
}

web() {
    if printf '%s\n' "$files" | grep -q '^web/'; then
        echo true
    else
        echo false
    fi
}

case "$what" in
    packages) packages ;;
    store) store ;;
    web) web ;;
    all)
        echo "packages=$(packages)"
        echo "store=$(store)"
        echo "web=$(web)"
        ;;
    *) echo "hotfix-plan: unknown field $what" >&2; exit 2 ;;
esac
