import { pipeline } from "https://code.netzhansa.com/pipeline.ts";
import { binaries, image, ship } from "./_ship.ts";
import { suite } from "./_suite.ts";

// Brings main into production. The suite's steps are there again: those that
// passed on the train for the same files are taken over ("unchanged"), any
// other runs first, so nothing is released that has not passed all of them.
//
// Every run goes on to its end: a newer push does not end it, so a row of
// pushes cannot keep a release from being deployed. Restarting a run repeats
// what failed; `{"from": "deploy"}` deploys its release again.
//
// Started by hand for another branch it builds what a release would hold and
// publishes nothing.
pipeline({ on: { push: ["main"] } }, (p) => {
  const { gate, all } = suite(p);
  if (p.run.branch === "main") return ship(p, { gate, proven: all });
  binaries(p, gate);
  image(p, gate, false);
});
