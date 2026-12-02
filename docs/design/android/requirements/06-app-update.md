# Android requirements: app update distribution (server)

The Android app learns of new builds from herold, which serves them itself:
the repository that publishes the builds is private, so the phone cannot read
its releases directly. Server work for #583; the client-side requirements for
the update check and the install flow live with the client surfaces.

| ID | Requirement |
|----|-------------|
| REQ-AND-UPD-01 | The `[android_update]` system-config section (`releases_api_url`, `token_ref`, `poll_interval`, default `1h`) turns the feature on. An absent section or an empty `releases_api_url` leaves it off; `token_ref` follows the secrets convention (`$VAR` or `file:/path`). |
| REQ-AND-UPD-02 | herold polls the releases API and selects the newest non-draft, non-prerelease release whose tag matches `android-vX.Y.Z` and that carries the assets `herold-android-X.Y.Z.apk` and `herold-android-X.Y.Z.apk.sha256` (`sha256sum` format). `versionCode = X*10000 + Y*100 + Z`, the formula in `mobile/androidApp/build.gradle.kts`. |
| REQ-AND-UPD-03 | The APK and its checksum are downloaded into `<data_dir>/android-update/` and the digest is verified before the build is served. A mismatch discards the download, logs it, and keeps the previously verified release. A restart restores the verified release after re-checking its digest. The API token is sent only to the host of `releases_api_url`. |
| REQ-AND-UPD-04 | `GET /api/v1/android/update` (bearer or session auth) answers `200` with `{"versionName","versionCode","sha256","downloadUrl"}` once a verified release is on disk and `204` when the feature is off or no release is available. `GET /api/v1/android/update/apk` (same auth) streams the verified APK as `application/vnd.android.package-archive` with `Content-Length`, and answers `404` when none is available. `downloadUrl` is relative to the server origin. |
| REQ-AND-UPD-05 | When a release is newly verified, herold sends an FCM data-only message to every verified FCM push subscription with `data.payload` = `{"kind":"app-update","versionName":"X.Y.Z","versionCode":N}`. A restart does not re-announce a release already held. The client answers `kind == "app-update"` by running its update check. |
| REQ-AND-UPD-06 | The dev instance (`scripts/dev-instance.sh`) starts an in-tree fake of the Forgejo releases API (`internal/testfakes/fakeforgejo`) publishing `android-v99.0.0` and points `[android_update]` at it, so the endpoints answer `200` without a real Forgejo. |
