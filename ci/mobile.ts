import { type Context, pipeline } from "https://code.netzhansa.com/pipeline.ts";

const gradle = ({ $ }: Context, ...args: string[]) => $`./gradlew --no-daemon ${args}`.in("mobile");
const tools = ({ use }: Context) => use({ java: "17", android: ["platforms;android-36", "build-tools;36.0.0"] });

// The Android app. It stands apart from the server's pipelines, so a failure
// here holds no deployment up.
pipeline({ on: { push: ["main", "android-*"], tags: ["android-v*"] }, cancelOlder: true }, (p) => {
  const { tag } = p.run;

  // The app and its tests on the JVM, for pushes that change them.
  // JmapClientLiveTest skips what needs a server. The tests that need a device
  // are compiled here; developers run them by hand (#256).
  if (!tag) {
    p.step("build and test", { timeout: 40, sources: ["mobile", "docs/design/android"] }, async (c) => {
      await tools(c);
      await gradle(c, ":shared:build");
      await gradle(c, ":androidApp:testDebugUnitTest");
      // Without the Firebase project, this build has no push notifications.
      await gradle(c, ":androidApp:assembleDebug");
      await gradle(c, ":androidApp:assembleDebugAndroidTest");
      // Tasks that touch a device refuse to run with several attached (#484).
      await c.$`scripts/check-attached-devices-guard-test.sh`.in("mobile");
    });
    return;
  }

  // A tag android-v<version>, which the maintainer pushes, publishes the signed
  // app. Version name and code come from the tag.
  if (!tag.startsWith("android-v")) throw new Error(`${tag} is no tag of the Android app`);
  const signing = ["ANDROID_KEYSTORE_B64", "ANDROID_KEYSTORE_PASSWORD", "ANDROID_KEY_ALIAS", "ANDROID_KEY_PASSWORD"];
  p.step("release", { publish: true, secrets: [...signing, "ANDROID_GOOGLE_SERVICES_JSON_B64"] }, async (c) => {
    const { $, release, secrets, temp } = c, version = tag.slice("android-v".length);
    await tools(c);
    const firebase = `${temp}/google-services.json`;
    await Deno.writeTextFile(firebase, await $`base64 -d`.input(secrets.ANDROID_GOOGLE_SERVICES_JSON_B64).text());
    if (!Deno.statSync(firebase).size) throw new Error("ANDROID_GOOGLE_SERVICES_JSON_B64 holds an empty file");
    const env = { ANDROID_VERSION_TAG: tag, HEROLD_GOOGLE_SERVICES_JSON: firebase, ...Object.fromEntries(signing.map((n) => [n, secrets[n]])) };

    // The released app needs the Firebase project for push notifications (#499).
    const facts = await gradle(c, ":androidApp:printBuildFacts").env(env).text();
    console.log(facts);
    if (facts.includes("firebase: absent")) throw new Error("the build does not find the Firebase project: see ANDROID_GOOGLE_SERVICES_JSON_B64");
    await gradle(c, ":androidApp:assembleRelease").env(env);

    const apk = `herold-android-${version}.apk`;
    await Deno.copyFile("mobile/androidApp/build/outputs/apk/release/androidApp-release.apk", apk);
    await $`${Deno.env.get("ANDROID_SDK_ROOT")!}/build-tools/36.0.0/apksigner verify --print-certs -v ${apk}`;
    await Deno.writeTextFile(`${apk}.sha256`, await $`sha256sum ${apk}`.text() + "\n");
    await release({ tag, name: `herold Android ${version}`, files: [apk, `${apk}.sha256`], replace: true });
  });
});
