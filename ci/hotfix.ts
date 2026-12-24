import { pipeline } from "https://code.netzhansa.com/pipeline.ts";
import { ship } from "./_ship.ts";
import { besidePostgres, buildGo, each, go, hookTools, lints, postgres, preCommit, testOnPostgres, web } from "./_tools.ts";

// The maintainer's hotfix button: started by hand on the branch train, or with
// `scripts/train.sh hotfix`, it takes the train's tip into production after
// fast gates only. Agents never start it; an urgent fix is named in the agent's
// report and the maintainer decides (CLAUDE.md, train rules).
//
// The run moves main to the tip, and then releases and deploys the tip itself.
// main's own run (deploy.ts) starts with that push and runs the full suite; it
// finds the release published. A failure there is fixed on the next train.
//
// With the input dry_run=true the tip goes to the branch hotfix-dry-run and
// nothing is released. That may be started from any branch.
pipeline({}, (p) => {
  const { branch, commit, inputs } = p.run, dry = inputs.dry_run === "true";
  if (!dry && branch !== "train") throw new Error("start the hotfix on the branch train");

  // One hotfix at a time: a second one waits until the first is over.
  const plan = p.step("plan", { timeout: 10, inTurn: true }, async ({ $ }) => {
    if (!await $`git merge-base --is-ancestor origin/main ${commit}`.ok()) {
      throw new Error("main is not an ancestor of this commit: run scripts/train.sh verify, which rebases the train, and try again");
    }
    console.log(`${await $`git rev-list --count origin/main..${commit}`.text()} commits ahead of main`);
    await $`./scripts/test-hotfix-plan.sh`;
    const said = Object.fromEntries((await $`./scripts/hotfix-plan.sh origin/main all`.text()).split("\n").map((l) => l.split("=", 2)));
    console.log(said);
    return { packages: (said.packages as string).split(" ").filter(Boolean), store: said.store === "true", web: said.web === "true" };
  });

  const checks = p.step("static checks", { needs: [plan], timeout: 40 }, async (c) => {
    await go(c);
    await hookTools(c);
    await each(c, { "pre-commit": () => preCommit(c), ...lints(c), "build": () => buildGo(c) });
  });

  // The Go packages that changed since main; Postgres if a store package did,
  // the web workspace if web/ did.
  const tests = p.step("changed parts", { needs: [plan], timeout: 60, services: { postgres } }, async (c) => {
    const { $, from, goTest } = c, { packages, store, web: pages } = from(plan), parts: Record<string, () => Promise<unknown>> = {};
    if (packages.length) {
      parts["go test, sqlite"] = async () => {
        Deno.env.set("HEROLD_TEST_STORE", "sqlite");
        await goTest("-count=1", "-timeout", "20m", ...packages);
      };
    }
    if (store) {
      parts["go test, postgres"] = async () => {
        Deno.env.set("HEROLD_TEST_STORE", "postgres");
        await testOnPostgres(c);
        const others = packages.length ? await besidePostgres(c, packages) : [];
        if (others.length) await goTest("-count=1", "-timeout", "20m", ...others);
      };
    }
    if (pages) {
      parts["web"] = async () => {
        await web(c);
        await $`pnpm --dir web run build`;
        await $`pnpm --dir web run check`;
        await $`node scripts/check-css-tokens.mjs`;
        await $`pnpm --dir web run test`;
      };
    }
    if (packages.length || store) await go(c);
    await each(c, parts);
  });

  // The push has the maintainer's token, so main's own pipelines start with it.
  const target = dry ? "hotfix-dry-run" : "main";
  const push = p.step(`push to ${target}`, { needs: [plan, checks, tests], timeout: 10, secrets: ["RELEASE_TOKEN"] }, async ({ $, secrets }) => {
    const env = { GIT_TERMINAL_PROMPT: "0", GIT_CONFIG_COUNT: "1", GIT_CONFIG_KEY_0: "http.extraHeader", GIT_CONFIG_VALUE_0: `Authorization: Bearer ${secrets.RELEASE_TOKEN}` };
    await $`git fetch --quiet origin +refs/heads/main:refs/remotes/origin/main`.env(env);
    if (!await $`git merge-base --is-ancestor origin/main ${commit}`.ok()) {
      throw new Error("main moved while the gates ran: run scripts/train.sh verify and try again");
    }
    // main only moves forward: git refuses anything else.
    await $`git push ${dry ? ["--force"] : []} origin ${commit}:refs/heads/${target}`.env(env);
  });
  if (!dry) ship(p, { gate: [push], proven: [push] });
});
