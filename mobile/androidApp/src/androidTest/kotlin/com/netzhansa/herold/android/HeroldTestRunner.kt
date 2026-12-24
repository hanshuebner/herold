package com.netzhansa.herold.android

import android.app.Application
import androidx.test.runner.AndroidJUnitRunner
import com.netzhansa.herold.android.update.AppUpdates

/**
 * The instrumented run's runner. Every dev instance serves a release
 * (`android-v99.0.0` from its fake releases API, issue #583), and the inbox
 * shows the update bar for it, which moves the message list under the
 * suites that measure it. The installed versionCode is pinned above
 * every release before the application starts - ahead of the shell's
 * start check and the daily job - so no suite sees the bar unless it
 * asks for it, as [AppUpdateAcceptanceTest] does.
 */
class HeroldTestRunner : AndroidJUnitRunner() {

    override fun callApplicationOnCreate(app: Application) {
        AppUpdates.installedVersionCodeOverride = NO_UPDATE_OFFERED
        super.callApplicationOnCreate(app)
    }

    companion object {
        /** An installed versionCode no release outranks. */
        const val NO_UPDATE_OFFERED = Long.MAX_VALUE
    }
}
