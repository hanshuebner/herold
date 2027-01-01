package com.netzhansa.herold.android

import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL

/**
 * The external accounts of the dev instance's principal and the fakes
 * that refuse their sign-in, driven from the test process (issue #603).
 * [token] is a bearer token of a session other than the app's.
 */
class ExternalAccountsApi(private val baseUrl: String, private val token: String) {

    /** One entry of `GET /api/v1/me/external-accounts`. */
    data class Entry(val kind: String, val id: String, val state: String)

    fun list(): List<Entry> {
        val items = JSONObject(herold("GET", "/api/v1/me/external-accounts")).getJSONArray("items")
        return (0 until items.length()).map { items.getJSONObject(it) }.map {
            Entry(it.getString("kind"), it.getString("id"), it.getString("state"))
        }
    }

    /** Signs in to [identityId]'s mail server now; the account's state follows the answer. */
    fun testSubmission(identityId: String) {
        herold("POST", "/api/v1/identities/$identityId/submission/test", anyStatus = true)
    }

    /**
     * Whether the instance's fake SMTP server refuses every sign-in
     * (`FAKESMTP_HTTP_ADDR` of `scripts/dev-instance.sh`).
     */
    fun refuseSmtp(refuse: Boolean) {
        call("POST", "http://${DevInstance.fakeSmtpHttpAddr}/_reject?on=$refuse", null)
    }

    /** Revokes every authorisation the fake Google issued (`FAKEGCAL_URL`). */
    fun revokeGoogle() {
        call("POST", "http://${DevInstance.fakeGcalAddr}/_revoke", null)
    }

    /**
     * Runs the Google consent the Suite's calendar settings run: begin,
     * the fake's authorize page, which consents at once, and herold's
     * callback. Connects the calendar, and repairs a refused one.
     */
    fun connectGoogleCalendar() {
        val principal = JSONObject(herold("GET", "/api/v1/auth/whoami")).getLong("principal_id")
        val begun = herold("POST", "/api/v1/principals/$principal/calendar-grants/google/begin")
        val callback = redirectOf(onEmulator(JSONObject(begun).getString("redirect_url")))
        // The callback names the Suite's origin, a port the instance opens
        // to the host alone; herold's own listener serves the same path.
        val landing = redirectOf(baseUrl.trimEnd('/') + callback.substring(callback.indexOf("/api/v1/")))
        check("calendar_grant=connected" in landing) { "the consent ended on $landing" }
    }

    /** An address of the host as the emulator reaches it. */
    private fun onEmulator(url: String): String =
        url.replaceFirst("://127.0.0.1:", "://10.0.2.2:")

    private fun redirectOf(url: String): String {
        val connection = (URL(url).openConnection() as HttpURLConnection).apply {
            instanceFollowRedirects = false
            connectTimeout = TIMEOUT_MS
            readTimeout = TIMEOUT_MS
        }
        val location = connection.getHeaderField("Location")
        val status = connection.responseCode
        connection.disconnect()
        return location ?: error("$url answered $status without a redirect")
    }

    private fun herold(method: String, path: String, anyStatus: Boolean = false): String =
        call(method, baseUrl.trimEnd('/') + path, token, anyStatus)

    private fun call(method: String, url: String, bearer: String?, anyStatus: Boolean = false): String {
        val connection = (URL(url).openConnection() as HttpURLConnection).apply {
            requestMethod = method
            connectTimeout = TIMEOUT_MS
            readTimeout = TIMEOUT_MS
            bearer?.let { setRequestProperty("Authorization", "Bearer $it") }
        }
        val status = connection.responseCode
        val body = (if (status >= 400) connection.errorStream else connection.inputStream)
            ?.bufferedReader()?.use { it.readText() }.orEmpty()
        connection.disconnect()
        check(anyStatus || status in 200..299) { "$method $url answered $status: $body" }
        return body
    }

    private companion object {
        const val TIMEOUT_MS = 30_000
    }
}
