// Tools and habits that herold's pipelines share.
import type { Command, Context, Service } from "https://code.netzhansa.com/pipeline.ts";

const first = (dir: string) => Deno.env.set("PATH", `${dir}:${Deno.env.get("PATH")}`);

/**
 * Every file and directory at the top of the repository except ci/, which
 * always counts. A step with these `sources` depends on the whole tree: a push
 * takes its outcome from an earlier run only if that run had the same files.
 */
export const tree = [
  ".claude", ".dockerignore", ".editorconfig", ".github", ".gitignore", ".mcp.json", ".pre-commit-config.yaml",
  "AGENTS.md", "CLAUDE.md", "LICENSE", "Makefile", "README.md", "STANDARDS.md",
  "cmd", "deploy", "docs", "go.mod", "go.sum", "internal", "mobile", "plugins", "scripts", "test", "third_party", "web",
];

/** Fails if the repository has something at its top that `tree` does not name. */
export async function checkTree({ $ }: Context): Promise<void> {
  const missing = (await $`git ls-tree --name-only HEAD`.text()).split("\n").filter((name) => name !== "ci" && !tree.includes(name));
  if (missing.length) throw new Error(`add ${missing.join(", ")} to "tree" in ci/_tools.ts: steps are reused while the files it names are the same`);
}

/** Runs all parts, records each as a test, and fails at the end if one of them did. */
export async function each({ test }: Context, parts: Record<string, () => Promise<unknown>>): Promise<void> {
  const failed: string[] = [];
  for (const [name, run] of Object.entries(parts)) {
    console.log(`\n=== ${name}`);
    const start = Date.now(), seconds = () => (Date.now() - start) / 1000;
    try {
      await run();
      test(name, "passed", { seconds: seconds() });
    } catch (e) {
      const message = e instanceof Error ? e.message : String(e);
      console.log(`=== ${name} failed: ${message}`);
      test(name, "failed", { seconds: seconds(), message });
      failed.push(name);
    }
  }
  if (failed.length) throw new Error(`failed: ${failed.join(", ")}`);
}

/**
 * Go in the version that go.mod names, gofmt included, and placeholders for the
 * web pages that internal/webspa embeds.
 */
export async function go({ $, retry }: Context): Promise<void> {
  const version = (await Deno.readTextFile("go.mod")).match(/^go (\S+)$/m)![1];
  Deno.env.set("GOTOOLCHAIN", `go${version}`);
  const root = await retry(3, () => $`go env GOROOT`.text());
  first(`${await $`go env GOPATH`.text()}/bin`);
  first(`${root}/bin`);
  await $`go version`;
  await $`make prep-web`;
}

/** Node and pnpm for the workspace in web/. */
export async function pnpm({ $, retry, temp, use }: Context): Promise<void> {
  await use({ node: "20" });
  await retry(3, async () => await $`npm install --global --no-fund --no-audit --prefix ${temp}/pnpm pnpm@10`);
  first(`${temp}/pnpm/bin`);
}

/** The same with the workspace's packages. */
export async function web(c: Context): Promise<void> {
  await pnpm(c);
  await c.$`pnpm --dir web install --frozen-lockfile`;
}

/** Builds both apps and the manual into internal/webspa/dist; their service workers carry the commit. */
export async function buildWeb(c: Context): Promise<void> {
  await pnpm(c);
  await c.$`./scripts/build-web.sh`.env({ GITHUB_SHA: c.run.commit });
}

/** Installs Chromium and the libraries it needs for the Playwright tests of an app. */
export async function chromium({ $, retry }: Context, app: string): Promise<void> {
  // The machine has just started and may be updating itself: apt waits for the
  // lock, and an update that was cut short is completed.
  await Deno.writeTextFile("/etc/apt/apt.conf.d/99lock-timeout", 'DPkg::Lock::Timeout "300";\n');
  await $`systemctl mask unattended-upgrades.service apt-daily.service apt-daily-upgrade.service apt-daily.timer apt-daily-upgrade.timer`.ok();
  await $`systemctl stop unattended-upgrades.service`.ok();
  await $`systemctl kill --kill-who=all unattended-upgrades.service`.ok();
  await $`dpkg --configure -a`;
  await $`apt-get -f install -y`;
  await retry(3, async () => await $`pnpm --dir web --filter ${app} test:e2e:install`);
}

/**
 * Runs pre-commit on all files. Its hooks are installed on the way, and only a
 * failure of that is tried again: a finding fails at once.
 */
export async function preCommit({ $ }: Context, ...args: string[]): Promise<void> {
  for (let n = 1;; n++) {
    let broken = false;
    const code = await $`pre-commit run --all-files --show-diff-on-failure ${args}`.lines((line) => {
      console.log(line);
      broken ||= /an unexpected error has occurred/i.test(line);
    });
    if (!code) return;
    if (!broken) throw new Error("pre-commit has findings");
    if (n === 3) throw new Error("pre-commit could not install its hooks");
    await new Promise((r) => setTimeout(r, 5000));
  }
}

/** Formatting, go vet, staticcheck and known vulnerabilities. */
export function lints({ $, retry }: Context): Record<string, () => Promise<unknown>> {
  return {
    "gofmt": async () => {
      const files = await $`gofmt -l .`.text();
      if (files) throw new Error(`gofmt needs to be run on:\n${files}`);
    },
    "go vet": async () => await $`go vet ./...`,
    "staticcheck": async () => {
      await retry(3, async () => await $`go install honnef.co/go/tools/cmd/staticcheck@latest`);
      await $`staticcheck ./...`;
    },
    "govulncheck": async () => {
      await retry(3, async () => await $`go install golang.org/x/vuln/cmd/govulncheck@latest`);
      await $`govulncheck ./...`;
    },
  };
}

/** What the pre-commit hooks call. */
export async function hookTools(c: Context): Promise<void> {
  await web(c);
  for (const tool of ["golang.org/x/tools/cmd/goimports", "honnef.co/go/tools/cmd/staticcheck"]) {
    await c.retry(3, async () => await c.$`go install ${tool}@latest`);
  }
}

export async function buildGo({ $ }: Context): Promise<void> {
  await $`go build -trimpath ./...`;
  await $`go build -trimpath -tags nofrontend ./...`;
}

/** The readiness check goes over TCP, where the server listens only once it is set up. */
export const postgres: Service = {
  image: "postgres:16",
  port: 5432,
  env: { POSTGRES_USER: "herold", POSTGRES_PASSWORD: "herold", POSTGRES_DB: "herold" },
  ready: ["pg_isready", "-h", "127.0.0.1", "-U", "herold", "-d", "herold"],
};

/** Packages that open the Postgres database. They run one after another, because storepg's tests end all other connections to it. */
const onPostgres = ["./internal/storepg/...", "./internal/diag/migrate/...", "./internal/protojmap/calendars", "./test/e2e/..."];

export async function testOnPostgres({ goTest, services }: Context): Promise<void> {
  const { host, port } = services.postgres;
  Deno.env.set("HEROLD_PG_DSN", `postgres://herold:herold@${host}:${port}/herold?sslmode=disable`);
  try {
    await goTest("-count=1", "-timeout", "20m", "-p", "1", ...onPostgres);
  } finally {
    Deno.env.delete("HEROLD_PG_DSN");
  }
}

/** The packages that these patterns stand for, without those that testOnPostgres covers. */
export async function besidePostgres({ $ }: Context, patterns: string[]): Promise<string[]> {
  return (await packages($`go list ${patterns}`)).filter((p) => !/\/(internal\/storepg|internal\/diag\/migrate|internal\/protojmap\/calendars(?!\/)|test\/e2e)($|\/)/.test(p));
}

export async function packages(list: Command): Promise<string[]> {
  return [...new Set((await list.text()).split("\n").filter(Boolean))].sort();
}

const downloads = {
  syft: ["https://github.com/anchore/syft/releases/download/v1.58.0/syft_1.58.0_linux_amd64.tar.gz", "8bf6b1b9f1cd0b9eaca595f8f4b45f5d2815850a5b0f78d31fac0023772d24e8"],
  cosign: ["https://github.com/sigstore/cosign/releases/download/v2.6.6/cosign-linux-amd64", "5fa3aa8eb78b8bdb29f129ee080a7581b411fa2240e270174f8b0ce18ef78905"],
} as const;

/** Fetches a program with a known SHA-256 sum and gives its path. */
export async function fetched({ $, retry, temp }: Context, name: keyof typeof downloads): Promise<string> {
  const [address, sum] = downloads[name], file = `${temp}/${name}-download`;
  await retry(4, async () => {
    await $`curl -fsSL -o ${file} ${address}`;
    await $`sha256sum --check --quiet`.input(`${sum}  ${file}\n`);
  });
  if (address.endsWith(".tar.gz")) await $`tar -xzf ${file} -C ${temp} ${name}`;
  else await Deno.rename(file, `${temp}/${name}`);
  await $`chmod +x ${temp}/${name}`;
  return `${temp}/${name}`;
}

/** Lists what the checkout contains as a CycloneDX file. */
export async function sbom(c: Context, file: string): Promise<void> {
  await c.$`${await fetched(c, "syft")} scan dir:. --output cyclonedx-json=${file}`;
}
