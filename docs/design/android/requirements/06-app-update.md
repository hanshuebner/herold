# Android requirements: app update distribution

The Android app learns of new builds from herold, which serves them itself:
the repository that publishes the builds is private, so the phone cannot read
its releases directly. REQ-AND-UPD-01..06 are the server's distribution
and REQ-AND-UPD-10..12 the client's check and install (issue #583).

| ID | Requirement |
|----|-------------|
| REQ-AND-UPD-01 | The `[android_update]` system-config section (`releases_api_url`, `token_ref`, `poll_interval`, default `1h`) turns the feature on. An absent section or an empty `releases_api_url` leaves it off; `token_ref` follows the secrets convention (`$VAR` or `file:/path`). |
| REQ-AND-UPD-02 | herold polls the releases list `GET /{owner}/{name}/releases` of the code server with `Authorization: Bearer` and selects the newest non-prerelease release whose tag matches `android-vX.Y.Z` and that carries the assets `herold-android-X.Y.Z.apk` and `herold-android-X.Y.Z.apk.sha256` (`sha256sum` format). `versionCode = X*10000 + Y*100 + Z`, the formula in `mobile/androidApp/build.gradle.kts`. |
| REQ-AND-UPD-03 | The APK and its checksum are downloaded into `<data_dir>/android-update/` and the digest is verified before the build is served. A mismatch discards the download, logs it, and keeps the previously verified release. A failed poll logs a warning, keeps the previously verified release, and leaves every other service running. A restart restores the verified release after re-checking its digest. The API token is sent only to the host of `releases_api_url`. |
| REQ-AND-UPD-04 | `GET /api/v1/android/update` (bearer or session auth) answers `200` with `{"versionName","versionCode","sha256","downloadUrl"}` once a verified release is on disk and `204` when the feature is off or no release is available. `GET /api/v1/android/update/apk` (same auth) streams the verified APK as `application/vnd.android.package-archive` with `Content-Length`, and answers `404` when none is available. `downloadUrl` is relative to the server origin. |
| REQ-AND-UPD-05 | When a release is newly verified, herold sends an FCM data-only message to every verified FCM push subscription with `data.payload` = `{"kind":"app-update","versionName":"X.Y.Z","versionCode":N}`. A restart does not re-announce a release already held. The client answers `kind == "app-update"` by running its update check. |
| REQ-AND-UPD-06 | The dev instance (`scripts/dev-instance.sh`) starts an in-tree fake of the code server's releases API (`internal/testfakes/fakereleases`) publishing `android-v99.0.0` and points `[android_update]` at it, so the endpoints answer `200` without the real server. |

## Client

| ID | Requirement |
|----|-------------|
| REQ-AND-UPD-10 | The app runs its update check when the signed-in shell starts, once a day through a periodic WorkManager job with a network constraint, and on an `app-update` push (FCM or UnifiedPush). The check is `GET /api/v1/android/update` on the session's bearer token. A `200` whose `versionCode` is higher than the installed build's `versionCode` is an offer; `204`, an equal or a lower `versionCode`, or an answer lacking a field or a 64-hex `sha256` offers nothing. A failed check keeps the previous answer. |
| REQ-AND-UPD-11 | While an offer stands the inbox shows a bar "Update available: X.Y.Z" under the mailbox row, with an Install button. Each release is announced once in the shade on the "App updates" channel; tapping the notification opens the app. An answer that offers nothing removes the bar and the notification. |
| REQ-AND-UPD-12 | Install, first use: without the "install unknown apps" permission the tap opens that setting for the app and the bar asks for another tap once it is allowed. With it, the APK is downloaded from `downloadUrl` (resolved against the server origin) on the bearer token into the app's cache, streamed through SHA-256, and compared with the announced `sha256`. A match is written into a `PackageInstaller` session and committed, and the system's confirmation is shown. A mismatch or a failed download deletes the file, installs nothing, and the bar says why in the error colour; Install stays available. |
