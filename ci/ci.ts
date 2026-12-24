import { pipeline } from "https://code.netzhansa.com/pipeline.ts";
import { suite } from "./_suite.ts";

// The batch gate: the full suite for every push to the train, which
// `scripts/train.sh verify` waits for. A newer push ends the older run. Started
// by hand it runs the suite for any branch and publishes nothing.
pipeline({ on: { push: ["train"] }, cancelOlder: true }, (p) => {
  suite(p);
});
