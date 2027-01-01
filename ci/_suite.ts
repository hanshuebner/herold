// The full test suite. Its steps name the whole tree as their sources: a step
// that has passed on the train passes on main for the same files without
// running again, and one that has not runs there.
import type { Pipeline, Step } from "https://code.netzhansa.com/pipeline.ts";
import { besidePostgres, buildGo, checkTree, chromium, each, go, hookTools, lints, packages, postgres, preCommit, testOnPostgres, tree, web } from "./_tools.ts";

export interface Suite {
  /** What has to pass before anything is built for publication. */
  gate: Step[];
  /** What has to pass before a release. */
  all: Step[];
}

export function suite(p: Pipeline): Suite {
  // All hooks of .pre-commit-config.yaml, those of the batch gate (stage
  // manual) included, so that `make verify-batch` and this agree.
  const checks = p.step("static checks", { timeout: 40, sources: tree }, async (c) => {
    await checkTree(c);
    await go(c);
    await hookTools(c);
    await each(c, {
      "pre-commit": () => preCommit(c),
      "pre-commit, batch gate": () => preCommit(c, "--hook-stage", "manual"),
      ...lints(c),
    });
  });

  const pages = p.step("web", { timeout: 20, sources: tree }, async (c) => {
    const { $ } = c;
    await web(c);
    await $`pnpm --dir web run build`;
    await each(c, {
      "svelte-check": async () => await $`pnpm --dir web run check`,
      "css tokens": async () => await $`node scripts/check-css-tokens.mjs`,
      "vitest": async () => await $`pnpm --dir web run test`,
      "web lint": async () => await $`pnpm --dir web run lint`,
    });
  });

  // The race detector costs 5 to 30 times the time, so it watches the packages
  // with much concurrency (test/race-packages.txt); the others run without it.
  const sqlite = p.step("test sqlite", { timeout: 60, sources: tree, env: { HEROLD_TEST_STORE: "sqlite" } }, async (c) => {
    const { $, goTest } = c;
    await go(c);
    await buildGo(c);
    const patterns = (await Deno.readTextFile("test/race-packages.txt")).split("\n").map((l) => l.trim()).filter((l) => l && !l.startsWith("#"));
    const race = await packages($`go list ${patterns.map((l) => `./${l}`)}`);
    if (!race.length) throw new Error("test/race-packages.txt names no packages");
    const others = (await packages($`go list ./...`)).filter((x) => !race.includes(x));
    console.log(`${race.length} packages with the race detector, ${others.length} without`);
    await goTest("-race", "-count=1", "-timeout", "30m", ...race);
    await goTest("-count=1", "-timeout", "15m", ...others);
  });

  const pg = p.step("test postgres", { timeout: 60, sources: tree, env: { HEROLD_TEST_STORE: "postgres" }, services: { postgres } }, async (c) => {
    await go(c);
    await testOnPostgres(c);
    await c.goTest("-count=1", "-timeout", "20m", ...await besidePostgres(c, ["./..."]));
  });

  // Both apps in Chromium: the admin app against stubs, the suite against an
  // instance of the server.
  const browser = p.step("browser", { needs: [pages], timeout: 35, sources: tree, files: ["report/**"] }, async (c) => {
    const { $ } = c;
    await go(c);
    await web(c);
    await chromium(c, "@herold/admin");
    await chromium(c, "@herold/suite");
    // With the SPAs embedded: the live suite drives the admin app the binary serves.
    await $`make build`;
    await Deno.mkdir("report");
    await each(c, {
      "admin": async () => await $`pnpm --dir web --filter @herold/admin test:e2e`,
      "suite, live": async () => {
        // A separable identity, and a fake SMTP server that it submits to
        // (sub-account-external-submission.spec.ts); a fake OIDC provider the
        // sign-in page redirects to (oidc-auto-redirect.spec.ts), which also
        // confirms step-ups (step-up-provider.spec.ts). The fakes that refuse a
        // sign-in serve external-accounts.spec.ts.
        const instance = new Deno.Command("bash", {
          args: ["-c", "exec scripts/dev-instance.sh start > report/instance.out 2> report/instance.log"],
          env: {
            HEROLD_DEV_SUB_ACCOUNTS: "1",
            HEROLD_DEV_EXTERNAL_SUBMISSION: "1",
            HEROLD_DEV_OIDC_AUTOPROVISION: "1",
            HEROLD_DEV_OIDC_AUTO_REDIRECT: "1",
          },
          stdin: "null",
        }).spawn();
        try {
          const said = await ready(instance);
          const env = Object.fromEntries([
            "SUITE_URL", "SMTP_ADDR", "FAKESMTP_HTTP_ADDR", "ADMIN_TOTP_SECRET", "STATE_DIR", "FAKEGCAL_URL",
            "FAKEIMAP_ADDR", "FAKEIMAP_USER", "FAKEIMAP_PASSWORD", "FAKEIMAP_CONTROL_URL",
          ].map((name) => [name, said[name]]));
          console.log("the instance is up", env);
          await $`pnpm --dir web --filter @herold/suite exec playwright test --config=playwright.live.config.ts`.env(env);
        } finally {
          try {
            instance.kill("SIGTERM");
          } catch { /* it has ended */ }
          await instance.status;
          for (const dir of ["playwright-report", "test-results"]) {
            if (await $`test -d web/apps/suite/${dir}`.ok()) await $`cp -r web/apps/suite/${dir} report/`;
          }
        }
      },
    });
  });

  // Every fuzz target for a moment, and test/interop/scripted: a corpus of SMTP
  // dialogues, Pigeonhole's and the mail authentication vectors.
  const protocols = p.step("protocols", { timeout: 50, sources: tree }, async (c) => {
    await go(c);
    await each(c, {
      "conformance": () => c.goTest("-count=1", "./test/interop/..."),
      "fuzz": async () => await c.$`make fuzz-short FUZZTIME=5s`,
    });
  });

  const jmap = p.step("jmap conformance", { timeout: 30, sources: tree, files: ["test/interop/logs/**"] }, async ({ $ }) => {
    try {
      await $`make interop-jmaptest`;
    } finally {
      await $`rm -f test/interop/logs/latest`; // a link to a directory: only files are kept
    }
  });

  return { gate: [checks, pages, sqlite, pg], all: [checks, pages, sqlite, pg, browser, protocols, jmap] };
}

/** Waits until an instance has said where it listens; it compiles its programs first. */
async function ready(instance: Deno.ChildProcess): Promise<Record<string, string>> {
  let ended = false;
  instance.status.then(() => ended = true);
  for (let n = 0; n < 300 && !ended; n++) {
    const out = await Deno.readTextFile("report/instance.out").catch(() => "");
    // The last line of what it says.
    if (/^EXTERNAL_IMAGES_MODE=.*\n/m.test(out)) return Object.fromEntries(out.split("\n").filter((l) => l.includes("=")).map((l) => [l.slice(0, l.indexOf("=")), l.slice(l.indexOf("=") + 1)]));
    await new Promise((r) => setTimeout(r, 1000));
  }
  console.log(await Deno.readTextFile("report/instance.log").catch(() => ""));
  throw new Error(ended ? "the instance ended at once" : "the instance was not up within five minutes");
}
