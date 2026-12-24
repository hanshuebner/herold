import { pipeline } from "https://code.netzhansa.com/pipeline.ts";

// Keeps github.com/hanshuebner/herold the same as this repository: all branches
// and tags, also those that a push without pipelines brought, once a day.
const github = "github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl";
pipeline({ on: { push: ["*"], tags: ["*"], schedule: ["40 4 * * *"] }, cancelOlder: true }, (p) => {
  p.step("mirror", { secrets: ["MIRROR_KEY"], exclusive: "mirror", timeout: 20 }, async ({ $, secrets, ssh }) => {
    const by = await ssh(secrets.MIRROR_KEY, github);
    await $`git push --prune ssh://git@github.com/hanshuebner/herold.git +refs/remotes/origin/*:refs/heads/* +refs/tags/*:refs/tags/*`.env({ GIT_SSH_COMMAND: by.join(" ") });
  });
});
