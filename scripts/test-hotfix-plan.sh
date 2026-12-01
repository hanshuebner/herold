#!/usr/bin/env bash
# test-hotfix-plan.sh -- exercises scripts/hotfix-plan.sh against a
# scratch repository: Go package mapping (including testdata and deleted
# files), the store and web flags, and the go.mod "everything" case.

set -euo pipefail

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
PLAN="$SCRIPT_DIR/hotfix-plan.sh"
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

expect() {
    local what=$1 want=$2 got
    got=$("$PLAN" base "$what")
    [ "$got" = "$want" ] || fail "$what: want [$want], got [$got]"
}

new_case() {
    rm -rf "$WORK/repo"
    mkdir -p "$WORK/repo"
    cd "$WORK/repo"
    git init -q -b main
    git config user.email t@example.invalid
    git config user.name t
    mkdir -p internal/a/testdata internal/storepg internal/b cmd/herold web/apps docs
    : >internal/a/a.go
    : >internal/storepg/s.go
    : >internal/b/b.go
    : >cmd/herold/main.go
    : >web/apps/x.ts
    : >docs/d.md
    : >go.mod
    git add -A
    git commit -qm base
    git tag base
}

commit() {
    git add -A
    git commit -qm change
}

new_case
echo x >docs/d.md
commit
expect packages ""
expect store false
expect web false

new_case
echo x >internal/a/a.go
echo y >internal/a/testdata/fixture
echo z >cmd/herold/main.go
commit
expect packages "./cmd/herold ./internal/a"
expect store false

new_case
echo x >internal/storepg/s.go
commit
expect packages "./internal/storepg"
expect store true

new_case
echo x >web/apps/x.ts
commit
expect packages ""
expect web true

new_case
git rm -q internal/b/b.go
commit
expect packages ""

new_case
echo x >go.mod
commit
expect packages "./..."

new_case
echo x >internal/a/a.go
echo x >web/apps/x.ts
commit
all=$("$PLAN" base all)
[ "$all" = "packages=./internal/a
store=false
web=true" ] || fail "all: got [$all]"

echo "test-hotfix-plan: ok"
