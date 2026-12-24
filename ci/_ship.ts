// From a proven commit to the running server: binaries, container image,
// release ci-<commit>, its activation on outpost, and the mail about it.
import type { Context, Pipeline, Step } from "https://code.netzhansa.com/pipeline.ts";
import { buildWeb, checkTree, go } from "./_tools.ts";

const systems = ["linux", "darwin"], processors = ["amd64", "arm64"];

/** Names like linux-amd64, for all that herold is built for. */
export const targets = systems.flatMap((s) => processors.map((a) => `${s}-${a}`));

/** The plugins that belong to herold. */
export const plugins = () => [...Deno.readDirSync("plugins")].filter((e) => e.isDirectory && e.name.startsWith("herold-")).map((e) => e.name).sort();

/** Builds the server and its plugins for a target into dist/. The web pages have to be there. */
export async function build({ $ }: Context, target: string): Promise<void> {
  const [GOOS, GOARCH] = target.split("-");
  await Deno.mkdir("dist", { recursive: true });
  for (const [name, source] of [["herold", "./cmd/herold"], ...plugins().map((x) => [x, `./plugins/${x}`])]) {
    await $`go build -trimpath -buildvcs=true -ldflags ${"-s -w"} -o dist/${name}-${target} ${source}`.env({ GOOS, GOARCH });
  }
}

export function binaries(p: Pipeline, needs: Step[]): Step {
  return p.step("binaries", { needs, files: ["dist/*"] }, async (c) => {
    await go(c);
    await buildWeb(c);
    for (const target of targets) await build(c, target);
  });
}

/** Builds the image for both processors, tries it out, and publishes it if `push` says so. */
export function image(p: Pipeline, needs: Step[], push: boolean): Step {
  return p.step("image", { needs, publish: push }, async ({ $, run, registry }) => {
    const name = push ? await registry() : "herold", tags = [`${name}:sha-${run.commit.slice(0, 12)}`];
    // "main" and "latest" follow the branch, and an older run leaves them alone.
    if (await $`git rev-parse origin/main`.text() === run.commit) tags.push(`${name}:main`, `${name}:latest`);
    else console.log("main is at another commit: only the image of this commit is tagged");
    const options = ["--file", "deploy/docker/Dockerfile", "--provenance=false", ...tags.flatMap((t) => ["--tag", t])];
    await $`docker buildx create --use --driver docker-container`;
    await $`docker buildx build --platform linux/amd64 --load ${options} .`;
    await $`./scripts/smoke-docker.sh ${tags[0]}`;
    await $`docker buildx build --platform linux/amd64,linux/arm64 ${push ? ["--push"] : []} ${options} .`;
  });
}

/**
 * Publishes and activates the run's commit. `proven` are the steps that vouch
 * for it; `gate` those among them after which building may start.
 */
export function ship(p: Pipeline, { gate, proven }: { gate: Step[]; proven: Step[] }): void {
  const { commit } = p.run, tag = `ci-${commit.slice(0, 10)}`;
  const archive = `herold-${tag}.tar.gz`, sum = `herold-${tag}.sha256`;
  const built = binaries(p, gate), container = image(p, gate, true);

  // The archive as outpost unpacks it into releases/<tag>/: herold, plugins/
  // with a MANIFEST of SHA-256 sums, and post-install.sh, which outpost runs
  // before it activates the release and which installs the plugins.
  const publish = p.step("publish", { needs: [...proven, built, container], publish: true }, async (c) => {
    const { $, from, glob, release, keepReleases, temp } = c;
    await checkTree(c);
    const dist = `${from(built).dir}/dist`, names = plugins();
    const missing = ["herold", ...names].filter((x) => !glob(`${dist}/${x}-linux-amd64`).length);
    if (missing.length) throw new Error(`not built: ${missing.join(", ")}`);
    await $`./scripts/test-release-post-install.sh`;
    await $`./scripts/test-deploy-decide.sh`;
    await $`./scripts/test-release-notes.sh`;

    const root = `${temp}/release`;
    await Deno.mkdir(`${root}/plugins`, { recursive: true });
    await $`install -m 0755 ${dist}/herold-linux-amd64 ${root}/herold`;
    await $`install -m 0755 scripts/release-post-install.sh ${root}/post-install.sh`;
    for (const x of names) await $`install -m 0755 ${dist}/${x}-linux-amd64 ${root}/plugins/${x}`;
    await Deno.writeTextFile(`${root}/plugins/MANIFEST`, await $`sha256sum ${names}`.in(`${root}/plugins`).text() + "\n");

    // post-install.sh installs exactly these files.
    const trial = `${temp}/trial`;
    await $`cp -r ${root} ${trial}`;
    await $`./post-install.sh`.in(trial).env({ HEROLD_PLUGIN_DIR: `${trial}/installed` });
    for (const x of names) await $`test -x ${trial}/installed/${x}`;

    await $`tar -czf ${archive} -C ${root} herold plugins post-install.sh`;
    await Deno.writeTextFile(sum, await $`sha256sum ${archive}`.text() + "\n");
    await $`tar -tvzf ${archive}`;

    // A commit is released once: after a hotfix, main's own run finds the release.
    if (await $`git tag --list ${tag}`.text()) return console.log(`${tag} is published already`);
    await release({ tag, prerelease: true, replace: true, files: [archive, sum] });
    await keepReleases("ci-", 5);
  });

  // The key can ask the host for two things: which release is live, and to
  // activate a published one.
  const deploy = p.step("deploy", { needs: [publish], secrets: ["DEPLOY_SSH_KEY"], exclusive: "deploy" }, async ({ $, secrets, ssh }) => {
    const by = await ssh(secrets.DEPLOY_SSH_KEY, "[outpost.netzhansa.com]:2222 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIE41kYCtseXJI/f+xfcHL92R95mcShg258KcqLMsXlVK");
    const host = ["-p", "2222", "deploy@outpost.netzhansa.com"];
    const status = async (): Promise<[number, string]> => {
      try {
        return [0, await $`${by} ${host} status`.text()];
      } catch {
        return [1, ""];
      }
    };
    const [code, live] = await status();
    console.log(`outpost runs ${live || "an unknown release"}`);
    // The tag of the live release leads to its commit.
    const other = !code && live && live !== "none" && live !== tag;
    const at = other ? await $`git rev-parse --verify --quiet refs/tags/${live}^{commit}`.text().catch(() => "") : "";
    // Never an older release than the live one, and nothing if that is unclear.
    const decision = await $`./scripts/deploy-decide.sh ${code} ${live} ${tag} ${commit} ${at} .`.text();
    console.log(`decision: ${decision}`);
    if (decision === "skip") return { live: live === tag };
    if (decision !== "deploy") throw new Error("it is unclear whether this release may be activated");
    await $`${by} ${host} ${`deploy ${tag}`}`;
    const [after, now] = await status();
    if (after || now !== tag) throw new Error(`outpost runs ${now || "an unknown release"} after the deployment of ${tag}`);
    console.log(`outpost runs ${tag}`);
    return { live: true };
  });

  // Mails the changes since the last announced release, by ticket, and keeps
  // them as the release's text: a release with a text has been announced.
  p.step("announce", { needs: [deploy], secrets: ["RELEASE_TOKEN", "RELEASE_NOTES_API_KEY", "RELEASE_NOTES_ADDRESS"] }, async (c) => {
    const { $, from, retry, secrets, temp } = c;
    if (!from(deploy).live) return console.log(`${tag} is not live: nothing to announce`);
    const project = (await $`git remote get-url origin`.text()).replace(/\.git$/, "");
    const ask = async (path: string, change?: unknown) => {
      const r = await fetch(project + path, {
        method: change ? "POST" : "GET", body: change ? JSON.stringify(change) : undefined,
        headers: { Authorization: `Bearer ${secrets.RELEASE_TOKEN}`, Accept: "application/json", "Content-Type": "application/json" },
      });
      if (!r.ok) throw new Error(`${path}: ${r.status} ${(await r.text()).slice(0, 300)}`);
      return await r.json();
    };
    // The newest come first.
    const all = (await retry(3, () => ask("/releases?limit=100")) as { tag: string; commit: string; body: string }[]).filter((r) => r.tag.startsWith("ci-"));
    const here = all.findIndex((r) => r.tag === tag);
    if (here < 0) throw new Error(`there is no release ${tag}`);
    if (all[here].body) return console.log(`${tag} is announced already`);
    const older = all.slice(here + 1), before = (older.find((r) => r.body) ?? older[0])?.commit;
    if (!before || before === commit) return console.log(`there is no earlier release to compare ${tag} with`);

    // release-notes.sh reads tickets from files; one that is missing is listed by its number.
    const issues = `${temp}/issues`;
    await Deno.mkdir(issues);
    const messages = await $`git log --format=%B ${before}..${commit}`.text();
    for (const n of new Set([...messages.matchAll(/#(\d+)/g)].map((m) => m[1]))) {
      try {
        const { title, labels } = await ask(`/issues/${n}`) as { title: string; labels: string[] };
        await Deno.writeTextFile(`${issues}/${n}.json`, JSON.stringify({ number: Number(n), title, labels: labels.map((name) => ({ name })) }));
      } catch (e) {
        console.log(`ticket ${n} cannot be read: ${e instanceof Error ? e.message : e}`);
      }
    }
    const notes = (await $`./scripts/release-notes.sh . ${before} ${commit} ${tag}`.env({ RELEASE_NOTES_ISSUES_DIR: issues }).text()).split("\n");
    const subject = notes[0], text = notes.slice(2).join("\n"), address = secrets.RELEASE_NOTES_ADDRESS;
    await retry(3, async () => {
      const r = await fetch("https://mail.netzhansa.com/api/v1/mail/send", {
        method: "POST",
        headers: { Authorization: `Bearer ${secrets.RELEASE_NOTES_API_KEY}`, "Content-Type": "application/json" },
        // The key keeps a second attempt from sending a second mail.
        body: JSON.stringify({ source: address, destination: { toAddresses: [address] }, message: { subject, body: { text } }, idempotencyKey: `announce-${tag}` }),
      });
      if (!r.ok) throw new Error(`the mail was not accepted: ${r.status} ${(await r.text()).slice(0, 300)}`);
    });
    console.log(`mailed: ${subject}`);
    await retry(3, () => ask(`/releases/${tag}`, { body: text }));
  });
}
