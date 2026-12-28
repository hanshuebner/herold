package com.netzhansa.herold.android

import android.app.Application
import com.netzhansa.herold.android.diag.CrashRecorder
import com.netzhansa.herold.android.diag.DiagLog
import com.netzhansa.herold.android.diag.DiagPreferences
import com.netzhansa.herold.android.home.HomeSurfaces
import com.netzhansa.herold.android.push.FirebaseSetup
import com.netzhansa.herold.android.push.NotificationChannels
import com.netzhansa.herold.android.update.UpdateCheckWorker
import com.netzhansa.herold.android.usage.UsageReporter
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob

/**
 * Owns the process-wide object graph. The local store and the Keystore-backed
 * token store outlive any activity, so a configuration change or a
 * back-stack pop never rebuilds them, and an instrumented test can reach the
 * same container the UI reads.
 */
class HeroldApplication : Application() {
    val container: AppContainer by lazy { AppContainer(applicationContext) }

    override fun onCreate() {
        super.onCreate()
        // Whether anything is kept in the diagnostic ring is the user's
        // setting, and it applies from the first line of the process
        // (REQ-AND-SYS-52).
        DiagPreferences.apply(this)
        // An uncaught exception is written down before the process goes,
        // so the next bug report carries the trace and the ring that led
        // to it (REQ-AND-SYS-52, issue #420).
        CrashRecorder.install(container.crashRecords, BuildConfig.VERSION_NAME, BuildConfig.GIT_COMMIT)
        DiagLog.i(
            TAG,
            "herold ${BuildConfig.VERSION_NAME} (${BuildConfig.GIT_COMMIT}) starting on " +
                "Android ${android.os.Build.VERSION.RELEASE} ${android.os.Build.MODEL}",
        )
        // The per-kind channels exist before the first notification, so the
        // user finds them in system settings straight away (REQ-AND-PUSH-10).
        NotificationChannels.create(this)
        // Firebase is initialised from the values the build read, rather
        // than by the google-services plugin, so a build without
        // credentials runs with push switched off.
        FirebaseSetup.initialise(this)
        // The widget and the launcher's conversation shortcuts follow the
        // local store, so a push, a sync or an action the user took is
        // reflected on the home screen (REQ-AND-SYS-20/22).
        HomeSurfaces(this, container, CoroutineScope(SupervisorJob() + Dispatchers.Default)).start()
        // A newer build is looked for once a day with the app closed as
        // well as on every start (REQ-AND-UPD-10..12).
        UpdateCheckWorker.schedule(this)
        // The operator of mail.netzhansa.com keeps usage statistics; a session
        // against any other server reports nothing (REQ-AND-SYS-55).
        UsageReporter.start(this) { container.session.value?.baseUrl }
    }

    private companion object {
        const val TAG = "herold.app"
    }
}
