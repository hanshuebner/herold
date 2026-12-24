---
description: Drain the herold open-issue queue — fix bugs, implement enhancements, park decision-blocked tickets
argument-hint: (none)
---

Work through every actionable open ticket in the herold repo
(`herold/herold` at code.netzhansa.com). The calls below use the function `code`
and the address `$R` from the section "Code host" of `CLAUDE.md`.

## Comment discipline — read this first

**Tickets carry work product, never process narration.** The maintainer reads
tickets to learn what a feature is and what is left to do — not to learn what an
agent did or did not do on a given pass. So:

- **Never post a comment about the pass itself.** No "triage (bugfix-agent
  pass)", no "this is out of scope for a bugfix pass", no "no code changed", no
  "routing to `<agent>`", no "recommend the root agent picks this up". Whether an
  agent worked a ticket, and why it declined, is a fact about the *drain*, not
  about the *work* — it belongs in your final report to the maintainer and
  nowhere else.
- **Analysis that a future implementor needs goes into the DESCRIPTION**, as a
  refinement — a sharpened Work section, a named prerequisite, an Open questions
  section. A finding worth keeping is worth putting where the next person will
  read it.
- The one comment a ticket may carry is the **single substantive analysis
  comment** on a bug being fixed: the reproduction, the checklist, and the
  post-fix result, edited in place. That comment describes the *defect*, not the
  agent.

If you catch yourself writing a sentence whose subject is an agent, delete it.

## 1. Build the work-list

Build the list with one command:

```
scripts/open-issues.sh
```

It pages through every open issue and prints one line per actionable issue —
`number<TAB>labels<TAB>updated<TAB>title`, oldest first — leaving out the
parked ones (`waiting-for-feedback`, `decisions-required`, `deferred`,
`superseded`); the ball is not in your court on those. `--all` includes them.
It authenticates with `$SCHAUFENSTER_TOKEN` or the token in
`~/.config/schaufenster/token` and exits non-zero when any page fails, so a
non-zero exit means the list is unknown: report the error and stop. Use this
script and nothing else for the listing — no hand-written API loop. Read
individual issues with `code -H 'Accept: text/plain' $R/issues/<N>`.

Run step 1b on every issue carrying `triage` before building the rest of the
list. Also set
aside any pure **tracking epic** (an umbrella issue with no buildable Work
section of its own, whose real work lives in child tickets) — surface it in the
report but do not dispatch an implementor to "build the epic." Sort the
survivors ascending by number (oldest first; they have waited longest).

Report the resulting work-list to me before processing: issue number, title,
labels, and the class you assigned it in step 2. If the list is empty, say so
and stop.

## 1b. Triage raw reports (`triage` label)

The herold-triage browser panel files each report straight to code.netzhansa.com as an
issue labelled `triage` plus `bug` or `enhancement`. Its body is raw: the
maintainer's description as typed, an Environment line, the captured context and
logs in `<details>` blocks, and the screenshots. Phone reports arrive the same
way. Turn each one into a house-style ticket before it enters the work-list,
oldest first:

1. **Dedup.** Search open issues (and recently closed ones, for a regression)
   for the same problem. When one clearly matches, post a single comment on the
   original carrying the new detail and the screenshot embeds from the raw
   issue (reuse the `/attachments/<id>` addresses), then close the raw issue in
   one request: `code --json '{"comment":"Duplicate of
   #N.","state":"closed","remove_labels":["triage"]}' $R/issues/<raw>`. When the original carries
   `waiting-for-feedback` and the fix shipped before the report's Environment
   date, the report is a hand-back: say so in that comment ("Still failing --
   handed back.") and remove `waiting-for-feedback` from the original.
2. **Rewrite.** Otherwise dispatch the **ticket-clerk** agent to rewrite the
   issue IN PLACE (a POST to `$R/issues/<N>`, same number): a lean house-style title and
   description per the ticket standards, keeping the screenshot embeds, the
   Environment line, and the `<details>` blocks a developer needs. It sets
   exactly one type label and one area label and removes `triage`. A
   description that is too thin to state the expected behaviour goes to
   `decisions-required` with the open question, per 3c.
3. **Personal data.** Reports are often pastes of a real mail. The rewrite
   carries over only what the defect needs, describing messages by kind,
   structure and identifiers (thread id, UID, Message-ID); a third party's
   names, addresses, phone numbers or credentials do not survive it. A
   screenshot showing a credential gets a redacted copy uploaded in its place
   and the original deleted: `code -X DELETE $R/issues/<N>/comments/<ID>`
   deletes a comment with its files. A file attached to the issue itself has no
   such call: take its embed out of the description and name the issue and the
   attachment in the report, first thing, for the maintainer to delete.

A rewritten issue joins the work-list below like any other.

## 2. Classify before you dispatch

The drain is not a bugfix queue. Read each issue in full, with every comment,
and put it in exactly one class:

- **Defect** — something is broken and a reporter has observed it. Has a
  reproduction, or one can be constructed. Typically labelled `bug`.
- **Enhancement** — new behaviour that does not exist yet. Typically labelled
  `enhancement`. There is nothing to reproduce; the ticket's Work section (or the
  gap where it should be) is the target.
- **Decision-blocked** — the ticket cannot be built to a single obvious outcome
  because a call only the maintainer can make is open: a scope cut, a mechanism
  choice, a schema question, a "do we even want this". This class cuts across the
  other two — a defect whose *correct behaviour* is undecided is decision-blocked,
  not a defect.

Classify on the ticket's content, not its labels — labels are frequently missing
or wrong. If a ticket is genuinely two tickets, split it (a POST to `$R/issues`, proper
type + area labels, cross-reference both) rather than forcing one class on it.

## 3. Route by class

Every fix commits to `origin/train`, never to `main` (see the train section
below). Run at most two or three implementing agents at a time, each with
`isolation: "worktree"`, one browser-driving agent and one emulator at a time;
more than that saturates the host and the per-commit hooks start timing out.

**Stay in the run until every dispatched agent has returned.** The drain runs
unattended (`claude -p` from a systemd unit on brick), and the run ends when
your turn ends: an agent still working at that point is stopped and its
uncommitted work is lost. After dispatching, wait for each agent's completion
notification, verify and label what it shipped, and only then end your turn. Do
not end a turn with "I'll continue when they report back".

**Each ticket gets 90 minutes.** The whole run is stopped at 4 hours, and
everything still uncommitted dies with it, so one stuck ticket must not use up
the run. When you dispatch the first agent for a ticket, start a background
timer for it (`sleep 5400` with `run_in_background: true`); its completion
wakes you even while you wait for agents. The budget covers the ticket, not
the agent: a retry sent with SendMessage, a verifier pass and a second agent
all draw on the same 90 minutes. When a ticket's timer fires and its work is
not yet on the train and verified:

1. Stop its running agents (TaskStop).
2. Fold what the agents established into the ticket's description: the
   reproduction, the cause if found, what was tried and why it did not land,
   and the open question that blocks it. The description states the work as
   it now stands; the timeout itself is not mentioned there.
3. Label it `decisions-required`, so it leaves this queue and the maintainer
   picks it up with `/unblock`.
4. Name it in the report, with the time spent and where the work stood.

Commits a timed-out ticket already put on the train stay there; verify and ship
them with the batch only if they pass on their own, and otherwise revert them on
the train before `train.sh verify`.

### 3a. Defect -> bugfix-issues

Dispatch the **bugfix-issues** agent (`subagent_type: "bugfix-issues"`): "Work
issue #N on herold/herold." Instruct it to:

- Read the issue AND every comment, and address the **latest** maintainer
  feedback (bounced tickets are the norm here — the opening description is often
  not the current target).
- **Reproduce/observe the reported failure before touching code.** If the
  environment cannot exercise the failure (e.g. a dev instance that lacks the
  flow's config), that is a cannot-reproduce condition — stop and report it, do
  not ship a speculative fix.
- Clear the verification gate for the bug's class and name anything it could not
  verify (the gates are listed in `bugfix-issues.md`; the recurring miss is a
  "verified" claim on evidence that cannot see the defect — a green unit run, a
  `getComputedStyle` read, a headless pass over an OS-integration flow).
- Post the analysis checklist as a SINGLE comment and **edit that same comment**
  with the results — do NOT post a second comment.
- Push a focused fix-commit to `origin/train` (`re #N`, never an auto-closing keyword).
- **NOT apply the `waiting-for-feedback` label** for a shipped fix — the label is
  applied in step 4 after verification. (For a cannot-reproduce outcome there is
  nothing to verify: the agent asks the reporter in its analysis comment, labels
  `waiting-for-feedback` itself, and you skip to the next issue.)

### 3b. Enhancement -> the owning specialist

An enhancement is real work, and the drain's job is to advance it, not to
observe that it is not a bug.

Read `AGENTS.md` and dispatch the implementor that owns the subsystem the ticket
touches (`jmap-implementor`, `storage-implementor`, `web-frontend-implementor`,
`mobile`, ...). Prompt it with the issue number and instruct it to:

- Read the issue and every comment; build what the **Work** and **Acceptance**
  sections describe.
- Follow the project's convergence rules: where the feature depends on an
  external service the dev instance does not provide, **the in-tree fake plus its
  CI end-to-end test is the first work item**, not an afterthought.
- Ship a focused commit to `origin/train` (`re #N`, never an auto-closing keyword), with
  the acceptance check green.
- **Post nothing on the ticket** unless it is refining the description.

**When the ticket spans two or more subsystems** (the AGENTS.md rule: a task
crossing one owner's boundary is coordinated from the root agent), you sketch the
interface — the enum arm, the delivery contract, the fake's shape — and dispatch
the two sides. That coordination happens in this conversation and in the ticket's
description. It does not happen in a comment.

**When the enhancement's Work section is too thin to build from**, that is not a
routing problem, it is a decision-blocked ticket: go to 3c.

### 3c. Decision-blocked -> sharpen the ticket, label, move on

Do not force work out of a ticket whose target is undecided, and do not write a
comment explaining that you didn't. Instead, leave the ticket better than you
found it:

1. **Ground your questions in the repo first.** Every question the code can
   answer, answer yourself — whether a seam exists, whether a schema column is
   already there, whether a commit landed. Only what the repo genuinely cannot
   settle is a maintainer decision. (Guessing which questions are open is how
   tickets accumulate false premises.)
2. **Edit the description** (`body`) to fold in what you established, and
   add an **Open questions** section: each question stated affirmatively, with
   the concrete options and what each one costs. Keep the description
   present-tense and free of pass history — it states the work as it now stands.
3. **Label `decisions-required`** (`add_labels`, in the same request). Do NOT label
   `waiting-for-feedback` — that label means "a fix shipped, please verify", and
   using it here is what buries decision-blocked tickets where no pass ever looks
   at them again.
4. Move on. The `/unblock` command drains the `decisions-required` queue, puts
   the questions to the maintainer, and folds the answers back into the
   description — after which the ticket returns to this drain as actionable.

## 4. Verify and label (shipped work only)

When bugfix-issues or a specialist returns having shipped a commit, dispatch the
**fix-verifier** agent (`subagent_type: "fix-verifier"`) with the issue number
and the commit SHA. It independently checks the work against the grounding
discipline, the bug-class gate, and STANDARDS, and returns `VERDICT: PASS |
DEVIATIONS`. Do not skip this and do not substitute your own glance for it — the
independent pass is the point.

- **PASS** -> apply `waiting-for-feedback` (`add_labels`) and move to the
  next issue.
- **DEVIATIONS** -> send the agent back **once** (via SendMessage to the same
  agent) with the deviation list, to address every item. Re-run **fix-verifier**
  on the new state.
  - Second verdict **PASS** -> apply `waiting-for-feedback`.
  - Second verdict still **DEVIATIONS** -> apply BOTH `waiting-for-feedback` AND
    `fix-failed`, so the maintainer knows this one did not clear verification.
    Record the outstanding deviations for the final report.

Only ONE retry round. A fix that fails twice gets `fix-failed` and is surfaced,
not endlessly re-attempted.

## 5. Ship the train

Work reaches `main` in batches. At the start of the drain run
`scripts/train.sh open` (it refuses while unshipped commits sit on the train;
`status` shows them). Agents push to `origin/train`; verifiers check the train
tip with the targeted tests only. When a wave of fixes has been verified, or
about every two hours, run `scripts/train.sh verify` (rebases the train onto
`origin/main`, pushes, and watches the `ci` run that push starts on the
train tip through to `success`, then records the tip) and then
`scripts/train.sh ship` (fast-forwards `main`; the train's CI run already
proved the batch, and the `deploy` run on `main` after the ship covers the
release and deploy). If the gate fails, `scripts/train.sh verify` prints the failed step
names; bisect the train (`git bisect run scripts/train.sh verify --local`),
drop the culprit back to its agent with the failure, and ship the rest. Label
`waiting-for-feedback` only after the commit is on the train and verified; the
report names the batch(es) shipped and the CI run that covered each.

A ship needs no second suite run: the `deploy` run on `main` takes over the
steps that passed on the train for the same files (they show as unchanged) and
goes straight to binaries and the release.

### Android releases

The maintainer verifies an Android fix on the phone, which runs a released
APK, so an Android fix is handed back only together with a release that
carries it. When a shipped batch contains commits under `mobile/`:

1. Tag the next patch version on the shipped `main` commit
   (`git tag android-vX.Y.Z <sha> && git push origin android-vX.Y.Z`; the
   newest existing tag is `git tag -l 'android-v*' --sort=-v:refname | head -1`).
2. Follow the tag's `mobile` run until its step `release` has passed (the step
   refuses a build whose `printBuildFacts` reports `firebase: absent`, so a
   green step carries push).
3. Then apply `waiting-for-feedback` to the Android tickets in the batch, with
   one comment line naming the version to install (`Fixed in android-vX.Y.Z.`),
   both in one request.

Android tickets wait for this step: their `waiting-for-feedback` label comes
after the release, not after the ship.

### Hotfix button

The hotfix button (the pipeline `ci/hotfix.ts`, or `scripts/train.sh
hotfix`) belongs to the maintainer alone. Neither the orchestrator nor any
agent dispatches it or runs the CLI equivalent. When a ticket is urgent,
say so in the report (the ticket, the commit on the train, why it cannot
wait for the next batch) and the maintainer decides.

## 6. Report

The report is where everything the tickets do not carry goes. When the queue is
drained, tell me:

- Which issues **passed verification** on the first pass.
- Which needed a **retry**, and whether it passed.
- Which are labelled **`fix-failed`** — with the outstanding deviations.
- Which are now **`decisions-required`** — and, for each, the one-line summary of
  what I have to decide. This is the list I act on with `/unblock`.
- Which **could not be reproduced**, and what the reporter was asked for.
- Any ticket you **split**, with the new issue numbers.

Every processed issue now carries exactly one queue label: `waiting-for-feedback`
(work shipped or a question asked, ball in the maintainer's court) or
`decisions-required` (blocked on a decision). Confirm the queue would come back
empty on a re-run.

End the report with exactly one of these as its last line:

- `DRAIN: COMPLETE` -- every dispatched agent returned, every shipped commit was
  verified and labelled, and the train is shipped (or empty).
- `DRAIN: INCOMPLETE -- <reason>` -- anything else: a ticket built only in part,
  a train held back from shipping, an agent that failed or was stopped.

The unattended runner records the queue as handled only on `DRAIN: COMPLETE`;
after `INCOMPLETE` it drains again on its next tick, so that run picks up the
open work (rebuild the work-list, check `origin/train` for the ticket's `re #N`
commits, and continue from there).
