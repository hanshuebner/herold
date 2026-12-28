package com.netzhansa.herold.android.usage

import android.app.Activity
import android.app.Application
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.HandlerThread
import android.os.SystemClock
import com.netzhansa.herold.android.BuildConfig
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL
import java.security.SecureRandom

private const val REPORT_EVERY_MS = 60_000L

/** How soon to look again while the stored session is being opened. */
private const val NO_SESSION_YET_MS = 5_000L

private const val TIMEOUT_MS = 10_000

/**
 * Tells the server of the session, where its operator keeps statistics, that
 * the app was opened and how long it was on the screen (REQ-AND-SYS-55). A
 * report holds a random id of the one use, the app's version and Android's. A
 * report that does not get through is dropped.
 */
class UsageReporter private constructor(private val baseUrl: () -> String?) : Application.ActivityLifecycleCallbacks {
    private val worker = Handler(HandlerThread("usage").apply { start() }.looper)
    private val meter = UsageMeter {
        ByteArray(12).also { SecureRandom().nextBytes(it) }.joinToString("") { "%02x".format(it) }
    }

    private val tick = object : Runnable {
        override fun run() {
            worker.postDelayed(this, if (baseUrl() == null) NO_SESSION_YET_MS else REPORT_EVERY_MS)
            report(meter.activeSeconds(SystemClock.elapsedRealtime()))
        }
    }

    private fun report(seconds: Long) {
        val url = baseUrl()?.let(::usageReportUrl) ?: return
        val body = JSONObject()
            .put("id", meter.id)
            .put("app", "mail")
            .put("active", seconds)
            .put("android", Build.VERSION.RELEASE)
            .put("version", BuildConfig.VERSION_NAME)
            .toString()
            .toByteArray()
        runCatching {
            val connection = URL(url).openConnection() as HttpURLConnection
            try {
                connection.connectTimeout = TIMEOUT_MS
                connection.readTimeout = TIMEOUT_MS
                connection.instanceFollowRedirects = false
                connection.doOutput = true
                connection.setRequestProperty("Content-Type", "application/json")
                connection.outputStream.use { it.write(body) }
                connection.responseCode
            } finally {
                connection.disconnect()
            }
        }
    }

    override fun onActivityStarted(activity: Activity) {
        val at = SystemClock.elapsedRealtime()
        worker.post { if (meter.started(at)) tick.run() }
    }

    override fun onActivityStopped(activity: Activity) {
        val at = SystemClock.elapsedRealtime()
        worker.post {
            if (meter.stopped(at)) {
                worker.removeCallbacks(tick)
                report(meter.activeSeconds(at))
            }
        }
    }

    override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) = Unit
    override fun onActivityResumed(activity: Activity) = Unit
    override fun onActivityPaused(activity: Activity) = Unit
    override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) = Unit
    override fun onActivityDestroyed(activity: Activity) = Unit

    companion object {
        /** [baseUrl] is the server of the open session, null without one. Debug builds report nothing. */
        fun start(application: Application, baseUrl: () -> String?) {
            if (BuildConfig.DEBUG) return
            application.registerActivityLifecycleCallbacks(UsageReporter(baseUrl))
        }
    }
}
