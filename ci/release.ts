import { pipeline } from "https://code.netzhansa.com/pipeline.ts";
import { build, targets } from "./_ship.ts";
import { buildWeb, fetched, go, sbom } from "./_tools.ts";

// For a tag v<version>: the binaries for all systems, each with a list of its
// contents, and a signature for every file. The run keeps them.
pipeline({ on: { tags: ["v*"] } }, (p) => {
  p.step("build and sign", { timeout: 60, files: ["dist/*"], secrets: ["COSIGN_PRIVATE_KEY", "COSIGN_PASSWORD"] }, async (c) => {
    const { $, secrets, temp } = c;
    await go(c);
    await buildWeb(c);
    // One target at a time lies in dist/, so its list has no other binaries.
    await Deno.mkdir(`${temp}/done`);
    for (const target of targets) {
      await build(c, target);
      await sbom(c, `dist/sbom-${target}.cdx.json`);
      await $`mv ${c.glob("dist/*")} ${temp}/done/`;
    }
    await $`mv ${c.glob(`${temp}/done/*`)} dist/`;

    const cosign = await fetched(c, "cosign"), env = { COSIGN_PRIVATE_KEY: secrets.COSIGN_PRIVATE_KEY, COSIGN_PASSWORD: secrets.COSIGN_PASSWORD };
    for (const file of c.glob("dist/*")) await $`${cosign} sign-blob --yes --key env://COSIGN_PRIVATE_KEY --output-signature ${file}.sig ${file}`.env(env);
    await $`${cosign} public-key --key env://COSIGN_PRIVATE_KEY --outfile dist/cosign.pub`.env(env);
  });
});
