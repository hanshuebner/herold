# Herold — working agreement for Claude Code

This file is the operating context the root agent reads first.

## Read these, in order, before any substantive work

1. `docs/design/00-scope.md` — goals, non-goals, simplification themes.
2. `STANDARDS.md` — global coding and development rules. Authoritative.
3. `AGENTS.md` — the specialist subagent roster and when to delegate.
4. The requirements file(s) for the subsystem you are about to touch, under `docs/design/server/requirements/` (server-side) or `docs/design/web/requirements/` (frontend).
5. The matching architecture file under `docs/design/server/architecture/` or `docs/design/web/architecture/`.
6. For frontend work: `web/CLAUDE.md` — workspace-specific rules for the in-tree Svelte SPAs.

## Code host

`herold/herold` lives on code.netzhansa.com: git, issues, builds, releases and
container images. GitHub is a mirror; never use `gh`. Agents use the HTTP API
from Bash. Every instruction under `.claude/` refers to these names; define them
in each Bash call that uses them, because a new call starts with a new shell:

```sh
code() { curl -sS --fail-with-body -H @<(printf 'Authorization: Bearer %s' "$(cat ~/.config/schaufenster/token)") "$@"; }
C=https://code.netzhansa.com R=$C/herold/herold
code -H 'Accept: text/plain' $R/issues/12        # an issue with its comments and history
code --json '{"comment":"...","add_labels":["bug"],"remove_labels":["triage"]}' $R/issues/12
code -F 'comment=<text.md' -F files=@shot.png $R/issues/12
code "$R/builds?commit=$(git rev-parse HEAD)"    # the CI runs of a commit
code "$R/results?run=7&bad=true"                 # what failed in run 7
```

One POST to an issue comments, labels and attaches files in one step. Never
print the token. An error answers with `error` and `detail`; `detail` says what
to do. Long texts go through a file:
`jq -n --rawfile b text.md '{comment:$b}' | code --json @- $R/issues/12`.

## Delegation posture

- Any substantive implementation work in a subsystem goes to that subsystem's specialist agent (see `AGENTS.md`). The root agent does not implement SMTP parsers, IMAP state machines, or store schemas directly.
- Cross-subsystem work: the root agent sketches the interface, delegates the two sides in parallel, then integrates.
- The optional `reviewer`, `security-reviewer`, and `conformance-fuzz-engineer` agents from `STANDARDS.md` exist for explicit invocation but are NOT a merge gate during pre-release iteration.

## Grounding discipline (observation over inference)

The recurring failure mode on this project is acting on a plausible-sounding story instead of a verified one — a guessed root cause, a "should work", a subagent's self-report repeated as fact. Guard against it:

- **State only what you have observed. Label inferences as inferences.** "I observed the request return 404" is a fact; "the route is probably unregistered" is a hypothesis — say which it is. Never present a guessed cause, a deploy state, or a verification you did not perform as established.
- **Reproduce/observe a reported failure before proposing or accepting a cause or a fix.** Reading the code and concluding "this looks wrong" is a hypothesis, not a diagnosis. The actual failing signal (the status code, the response body, the console error, the pixels) is the ground truth. No fix — yours or a delegated one — starts before the failure has been observed.
- **Answer code-answerable questions yourself; do not defer them to the maintainer.** Whether a route is registered, what a payload sends, what the dev instance seeds, which listener serves a path — these are `grep`/`Read` questions. Ask the maintainer only for what the repo genuinely cannot tell you: their device's behaviour, their intent, or external-account/deployed-environment state.
- **Verify delegated outcomes against artifacts before relaying "done".** Confirm the commit is on `main`, the label is applied, the screenshot is attached, the reproduction now passes — do not repeat a subagent's summary as fact. Under-claim when evidence is missing; over-claiming is what drives the rework rounds.
- **A verification environment that cannot exercise the failing surface has not verified anything.** If the dev instance lacks the config the flow needs (e.g. no OAuth provider, so the start endpoint returns 503 where prod returns the real error), that is a "cannot reproduce" condition — fix the environment or work against a faithful target; do not ship against the wrong signal.

## Verification and done-state (how work converges)

The project's dominant failure mode has been non-convergence: a feature is
"delivered", then accumulates a long tail of follow-up bugs that never close,
because the only thing that actually exercises the feature is the maintainer's
real-world session. Two months of this produced a feature (external identity /
OAuth / external SMTP submission) that was worked for seven weeks and never once
ran end-to-end. These rules exist to break that pattern.

- **"Closed" means an acceptance check is green — never "a fix was pushed."** An
  issue closes only when a test or a captured puppeteer flow demonstrates the
  reported behaviour is now correct. Pushing a commit is not closure.
- **`waiting-for-feedback` keeps an issue OPEN.** If a fix still needs the
  maintainer's eyes, the issue stays open under `waiting-for-feedback` and does
  not count as done. Closing an issue that still carries `waiting-for-feedback`
  is prohibited: it manufactures a fictional done-state.
- **Fakes before fixes for surfaces the dev instance cannot exercise.** If a
  feature depends on an external service the ephemeral instance does not provide
  (an external IdP, a foreign SMTP server, a third-party OAuth provider), the
  first work item is a deterministic in-tree fake of that service wired into
  `scripts/dev-instance.sh` and into one CI end-to-end test that drives the whole
  flow. Guessed fixes validated only against the maintainer's real account are
  not permitted for these surfaces — they are the engine of non-convergence.
- **Batch the maintainer's real-world verification.** Accumulate a stack of fixes
  all green against the fakes, then hand the maintainer ONE real-world session per
  feature milestone. Do not hand back one guessed fix at a time; that makes the
  maintainer the integration harness and sets the loop's clock rate to their
  availability.
- **Cap fix-on-fix depth.** When a feature spawns its third follow-up bug, stop
  fixing symptoms: write the missing end-to-end acceptance test first, make it
  pass, and only then resume. Symptom-chasing (field name, then deadline, then
  gating, then cookie policy — all one flow) is the signal that the flow's
  contract was never captured as a test.
- **One analysis comment per ticket; the diff and the passing test are the
  record.** Agents post a single RCA/analysis comment and edit it in place.
  Growing long comment threads and re-narrating status is entropy, not progress.

## Hard rules (restated because they are frequently overlooked)

- **No pull requests during pre-release iteration. None. At all.** The maintainer is the sole reviewer; the PR surface adds friction without value. Commits land on the `train` branch (`git fetch origin && git rebase origin/train && git push origin HEAD:train`) once local verification is done (puppeteer for UI, targeted tests for backend, both backends for store changes). `scripts/train.sh verify` pushes the train and watches its `ci` run to completion; `scripts/train.sh ship` then fast-forwards `main` to the verified tip, so one CI run proves a batch and one deploy follows the ship: the `deploy` run on `main` takes over the steps that passed on the train for the same files and goes straight to binaries and the release, without repeating the suite. Nobody pushes to `main` directly; a failure on `main` is fixed forward on the next train, not reverted. Restated by the maintainer twice on 2026-05-05 after the agent kept opening PRs. This rule reverses only at release.
- **No emojis anywhere.** Code, commits, CLI output, logs, docs — all plain ASCII.
- **No CGO in the default build.** Pure-Go SQLite, Postgres, Bleve, NATS.
- **Both SQLite and Postgres in CI.** Code that only works on one is not mergeable.
- **Out-of-process plugins only.** JSON-RPC 2.0 on stdio. No in-process loader, no Wasm.
- **No in-process event bus.** Direct calls or store change feed. The only "bus" that exists is the `protoevents` → event-publisher-plugin dispatch.
- **System config (`/etc/herold/system.toml`) is never mutated at runtime.** Domains, principals, aliases, Sieve scripts, DKIM keys, etc. live in the DB.
- **Full test coverage is the standard** (see `STANDARDS.md` §8). Every wire parser has a fuzz target; every integration test runs on both backends; tests are deterministic; documentation examples are executable tests.
- **Requirements documents at the repo root are currently authoritative and frozen.** They will move under `docs/` in a future session; do not rearrange or edit them until then.
- **Tests.** The only thing worse than a failing test is a reduction in test coverage.
- **UI changes must be verified in a real browser via the puppeteer MCP server.** Vitest + svelte-check are necessary but not sufficient — they cannot catch CSS layout bugs, drag-event browser quirks, focus traps, animation glitches, or visual regressions that only surface against a live ProseMirror / WebSocket / IndexedDB stack. Any change to a `.svelte` file or to `web/apps/{suite,admin}/src/**/*.{ts,css}` that affects what the user sees or interacts with MUST be exercised end-to-end with `mcp__puppeteer__puppeteer_navigate` + `_click` / `_fill` / `_screenshot` against an ephemeral instance (see next bullet). Capture at least one screenshot of the new behaviour in the post-fix issue comment so the maintainer can compare without re-reproducing.
  - **If the puppeteer MCP server is not in your tool list, pause the implementation, report the missing MCP, and wait for it to be restored.** Do not ship a UI change with test-only verification when puppeteer is the documented requirement. Pre-commit and CI catch type errors and snapshot drift; only the live browser catches the bugs the maintainer actually files.
- **Subagents must use ephemeral herold instances for puppeteer verification.** Ports `8080` (backend) and `5173` (Vite) are reserved for the user's manual session; subagents MUST NOT bind them. Run `scripts/dev-instance.sh start` to provision a fresh tempdir-based instance on kernel-picked ports, drive puppeteer against the printed `SUITE_URL`, and tear down by killing the start invocation (the EXIT trap cleans up) or `scripts/dev-instance.sh stop <id>`. Seeded principals are `admin@example.local` / `alice@example.local` / `filip@example.local` / `bob@example.local`, all with password `testpass123...` (the three trailing dots are part of the password, not an ellipsis). Full contract in `web/CLAUDE.md`.

## Task tracking

Use `TaskCreate` / `TaskUpdate` / `TaskList` to coordinate. Agents claim unowned tasks in their surface area; `reviewer` closes them.

## Commit etiquette

- One logical change per commit.
- Commit message `subsystem: short imperative subject` on the first line, body explaining the *why*, affected REQ IDs, and the test plan run locally.
- **Always reference the related issue(s) in commit messages, but never in a form that auto-closes.** code.netzhansa.com and GitHub close issues whose number appears with any of `close`, `closes`, `closed`, `fix`, `fixes`, `fixed`, `resolve`, `resolves`, `resolved` (case-insensitive) in a commit pushed to the default branch. Use neutral phrasing instead: `re #N`, `refs #N`, `(see #N)`, `(addresses #N)`, `(part of #N)`. Issues are closed manually after the fix has been verified in a deployed build, not by the merge.
- **Run pre-commit before every commit.** One-time setup: `make install-hooks`. The per-commit chain runs gofmt, goimports, go vet, go mod tidy, staticcheck, the schema-version invariant, gitleaks, and generic file hygiene; it takes seconds. The test suites (the diag round-trip, the race lane, the CI test lanes, svelte-check, vitest) are the batch gate: `ci/ci.ts` runs them on every push to `train` (the same steps that `ci/deploy.ts` requires on `main`, minus the publishing ones); `scripts/train.sh verify` pushes the train and watches that CI run to completion (`verify --local` runs the same suites locally via `make verify-batch` instead). `git push` runs no hooks. CI also runs `pre-commit run --all-files` plus the manual stage so local and CI never drift. Never bypass a hook with `--no-verify`.
- **The train.** Every agent commit goes to `origin/train`; the orchestrator verifies the batch and ships it (`scripts/train.sh open | status | verify | ship`). Before pushing, run only the tests that cover your change (the failing test before the fix, the touched package on both backends where the store is involved); the whole-tree run happens once per batch, in the CI run on the train tip that `scripts/train.sh verify` watches.
- **The hotfix button is the maintainer's alone.** `ci/hotfix.ts` (started by hand on branch `train` on the project's builds page; `scripts/train.sh hotfix` from an interactive terminal) ships the train tip to production after fast gates only (pre-commit, lint, `go build`, `go test` of the changed packages, plus Postgres when a store package changed and the web build when `web/` changed), about 15 minutes to deploy; the full suite then runs on `main` without blocking the release. Agents never start the pipeline `hotfix`, by page or by API, and never run `scripts/train.sh hotfix`. When a fix is urgent, the agent says so in its report, names the commit and why it cannot wait for the batch, and the maintainer decides.

## When in doubt

Re-read `STANDARDS.md`. If the rule is not there and it should be, propose an edit in a PR against the standards document rather than working around the gap in implementation.
