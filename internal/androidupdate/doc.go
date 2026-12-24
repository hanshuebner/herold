// Package androidupdate distributes the Android app's release builds
// (re #583). A Poller reads the releases of a project from the API of
// code.netzhansa.com, selects the newest android-vX.Y.Z release carrying an
// APK and its .sha256, downloads both into the data directory, verifies the
// digest, and holds the result for the /api/v1/android/update endpoints.
// FCMAnnouncer pushes an "app-update" data message to the registered Android
// subscriptions when a new build is verified.
package androidupdate
