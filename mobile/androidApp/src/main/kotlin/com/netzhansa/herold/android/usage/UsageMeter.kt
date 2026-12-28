package com.netzhansa.herold.android.usage

import java.net.URI

/** The server whose operator keeps usage statistics; the app reports to no other. */
private const val STATISTICS_HOST = "mail.netzhansa.com"

/** After this long away from the screen, the app coming back is a new use. */
private const val AWAY_MS = 30 * 60 * 1000L

/**
 * Where the use of a session against [baseUrl] is reported, or null when it is
 * not: only the operator of [STATISTICS_HOST] keeps statistics
 * (REQ-AND-SYS-55).
 */
fun usageReportUrl(baseUrl: String): String? {
    val uri = runCatching { URI(baseUrl) }.getOrNull() ?: return null
    if (uri.scheme != "https" || uri.host != STATISTICS_HOST || uri.port !in setOf(-1, 443)) return null
    return "https://$STATISTICS_HOST/_stats/use"
}

/**
 * Measures how long the app is on the screen. Times are milliseconds of a
 * clock that never goes back; [newId] names each use at random.
 */
class UsageMeter(private val newId: () -> String) {
    private var visible = 0
    private var before = 0L
    private var since = 0L
    private var left = 0L

    /** The current use, empty before the first. */
    var id = ""
        private set

    /** An activity came up; true when that brought the app to the screen. */
    fun started(at: Long): Boolean {
        if (visible++ > 0) return false
        if (id.isEmpty() || at - left > AWAY_MS) {
            id = newId()
            before = 0
        }
        since = at
        return true
    }

    /**
     * An activity went away; true when the app left the screen. The next
     * activity of the app starts before the one it covers stops.
     */
    fun stopped(at: Long): Boolean {
        if (--visible > 0) return false
        before += at - since
        left = at
        return true
    }

    /** Seconds of the current use on the screen. */
    fun activeSeconds(at: Long): Long = (before + if (visible > 0) at - since else 0) / 1000
}
