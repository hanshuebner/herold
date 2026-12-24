import { pipeline } from "https://code.netzhansa.com/pipeline.ts";
import { each, go, sbom, tree } from "./_tools.ts";

// What takes long, once a night. The scheduled steps name the whole tree as
// their sources, so a night after a day without commits repeats only what
// failed; started by hand, everything runs. The steps follow each other, the
// short ones first, and each runs whatever became of those before it.
//
// The schedule is in the server's time zone, Europe/Berlin.
pipeline({ on: { schedule: ["15 23 * * *"] } }, (p) => {
  const sources = p.run.event === "schedule" ? tree : undefined;

  const upstream = p.step("upstream", { timeout: 60, sources }, async (c) => {
    const { $, retry, glob } = c;
    await each(c, {
      // JMAPTEST_SHA is the newest commit of jmapio/jmap-test-suite.
      "jmap-test-suite is current": async () => {
        const file = "test/interop/config/jmaptest/Dockerfile";
        const pinned = (await Deno.readTextFile(file)).match(/^ARG JMAPTEST_SHA=([0-9a-f]+)/m)?.[1];
        if (!pinned) throw new Error(`${file} has no JMAPTEST_SHA`);
        const newest = await retry(3, async () => (await $`git ls-remote https://github.com/jmapio/jmap-test-suite refs/heads/master`.text()).split("\t")[0]);
        if (!newest) throw new Error("jmap-test-suite has no branch master");
        if (pinned !== newest) throw new Error(`set JMAPTEST_SHA in ${file} from ${pinned} to ${newest} and run make interop-jmaptest`);
      },
      "third-party interoperability": async () => {
        if (!glob("test/interop-external/**").length) return console.log("test/interop-external is not there yet");
        await go(c);
        await c.goTest("-count=1", "./test/interop-external/...");
      },
    });
  });

  const contents = p.step("sbom", { needs: [upstream], always: true, timeout: 20, sources, files: ["sbom.cdx.json"] }, (c) => sbom(c, "sbom.cdx.json"));

  // The load targets of REQ-NFR-01.
  const load = p.step("load", { needs: [contents], always: true, timeout: 180, sources }, async (c) => {
    await go(c);
    await c.goTest("-count=1", "-timeout=2h", "./test/load/...");
  });

  // Every fuzz target for five minutes: about 40 targets take 3 hours 15
  // minutes, and all of them get their turn within the limit.
  p.step("fuzz", { needs: [load], always: true, timeout: 360, sources }, async (c) => {
    await go(c);
    await c.$`make fuzz-short FUZZTIME=5m`;
  });
});
