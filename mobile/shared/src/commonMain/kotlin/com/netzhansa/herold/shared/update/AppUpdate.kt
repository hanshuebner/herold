package com.netzhansa.herold.shared.update

import com.netzhansa.herold.shared.auth.BearerCalls
import com.netzhansa.herold.shared.auth.TokenProvider
import io.ktor.client.HttpClient
import io.ktor.client.plugins.timeout
import io.ktor.client.request.get
import io.ktor.client.request.header
import io.ktor.client.request.prepareGet
import io.ktor.client.statement.bodyAsChannel
import io.ktor.http.HttpHeaders
import io.ktor.utils.io.readAvailable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.longOrNull

/**
 * The newest Android release the account server distributes
 * (`GET /api/v1/android/update`, issue #583, REQ-AND-UPD-10..12).
 * [versionCode] follows the build's formula, `X*10000 + Y*100 + Z` for
 * `X.Y.Z`; [downloadUrl] is relative to the server origin.
 */
data class AppUpdate(
    val versionName: String,
    val versionCode: Long,
    val sha256: String,
    val downloadUrl: String,
) {
    /** True when this release outranks the installed build. */
    fun isNewerThan(installedVersionCode: Long): Boolean = versionCode > installedVersionCode

    companion object {
        private val wireJson = Json { ignoreUnknownKeys = true }

        /**
         * Reads the endpoint's 200 body. Null when a field the install
         * depends on is missing or malformed, so a broken answer offers
         * nothing.
         */
        fun parse(body: String): AppUpdate? {
            val root = runCatching { wireJson.parseToJsonElement(body).jsonObject }.getOrNull() ?: return null
            fun text(key: String): String? =
                runCatching { root[key]?.jsonPrimitive?.content }.getOrNull()?.takeIf { it.isNotBlank() }
            val versionName = text("versionName") ?: return null
            val versionCode = runCatching { root["versionCode"]?.jsonPrimitive?.longOrNull }.getOrNull()
                ?: return null
            val sha256 = text("sha256")?.lowercase()?.takeIf { SHA256_HEX.matches(it) } ?: return null
            val downloadUrl = text("downloadUrl") ?: return null
            return AppUpdate(versionName, versionCode, sha256, downloadUrl)
        }

        private val SHA256_HEX = Regex("[0-9a-f]{64}")
    }
}

/** What one update check ended in. */
sealed interface AppUpdateCheck {
    /** The server distributes a build newer than the installed one. */
    data class Available(val update: AppUpdate) : AppUpdateCheck

    /**
     * Nothing to offer: the server has no release (`204`), or its
     * release is the installed build or an older one.
     */
    data object UpToDate : AppUpdateCheck

    data class Failed(val message: String) : AppUpdateCheck
}

/** A running SHA-256 over the bytes a download streams through it. */
interface StreamingDigest {
    fun update(bytes: ByteArray, offset: Int, length: Int)

    /** The digest of everything passed to [update]. */
    fun finish(): ByteArray
}

/** The platform's SHA-256 (JCE `MessageDigest` on Android). */
expect fun newSha256(): StreamingDigest

/** Where a download's bytes go as they arrive: a file in the app's storage on Android. */
fun interface ApkSink {
    fun write(bytes: ByteArray, offset: Int, length: Int)
}

/** What one APK download ended in. Only [Verified] may reach the installer. */
sealed interface ApkDownload {
    /** The bytes hash to the sha256 the server announced. */
    data object Verified : ApkDownload

    /** The bytes hash to something else; the install is refused. */
    data class Mismatch(val expected: String, val actual: String) : ApkDownload

    data class Failed(val message: String) : ApkDownload
}

/**
 * The update endpoints of the account server, on the session's bearer
 * token. The check goes through [calls], which refreshes a token the
 * server refused once; the APK download streams into an [ApkSink] while
 * a running SHA-256 covers every byte, so the file is verified without
 * a second read and is never held in memory whole.
 */
class AppUpdateClient(
    private val httpClient: HttpClient,
    private val baseUrl: String,
    private val tokens: TokenProvider,
    private val calls: BearerCalls,
) {

    /** Asks the server for its newest release and compares it with [installedVersionCode]. */
    suspend fun check(installedVersionCode: Long): AppUpdateCheck {
        val answered = try {
            calls.call { token ->
                httpClient.get("${origin()}$CHECK_PATH") {
                    header(HttpHeaders.Authorization, "Bearer $token")
                }
            }
        } catch (t: Throwable) {
            return AppUpdateCheck.Failed(t.message ?: "cannot reach the server")
        }
        if (answered.status == NO_CONTENT) return AppUpdateCheck.UpToDate
        if (!answered.isSuccess) return AppUpdateCheck.Failed("the update check was refused (${answered.status})")
        val update = AppUpdate.parse(answered.body)
            ?: return AppUpdateCheck.Failed("the server's update answer could not be read")
        return decide(update, installedVersionCode)
    }

    /**
     * Streams [update]'s APK into [sink] and checks it against the
     * announced sha256. A [ApkDownload.Mismatch] or [ApkDownload.Failed]
     * means the bytes in the sink are not to be installed.
     */
    suspend fun download(update: AppUpdate, sink: ApkSink): ApkDownload {
        val url = resolve(update.downloadUrl)
        val digest = newSha256()
        val status = try {
            httpClient.prepareGet(url) {
                header(HttpHeaders.Authorization, "Bearer ${tokens.accessToken()}")
                // The engine's own read timeout is sized for JMAP calls; a
                // slow link streaming a large APK can stall longer between
                // chunks.
                timeout { socketTimeoutMillis = DOWNLOAD_READ_TIMEOUT_MS }
            }.execute { response ->
                val code = response.status.value
                if (code in 200..299) {
                    val channel = response.bodyAsChannel()
                    val buffer = ByteArray(BUFFER_BYTES)
                    while (true) {
                        val read = channel.readAvailable(buffer, 0, buffer.size)
                        if (read < 0) break
                        if (read == 0) {
                            if (channel.isClosedForRead) break
                            continue
                        }
                        digest.update(buffer, 0, read)
                        sink.write(buffer, 0, read)
                    }
                }
                code
            }
        } catch (t: Throwable) {
            return ApkDownload.Failed(t.message ?: "the download was interrupted")
        }
        if (status !in 200..299) return ApkDownload.Failed("the server refused the download ($status)")
        val actual = digest.finish().toHex()
        return verdict(update.sha256, actual)
    }

    private fun origin(): String = baseUrl.trimEnd('/')

    private fun resolve(downloadUrl: String): String =
        if (downloadUrl.startsWith("http://") || downloadUrl.startsWith("https://")) {
            downloadUrl
        } else {
            origin() + "/" + downloadUrl.trimStart('/')
        }

    companion object {
        const val CHECK_PATH = "/api/v1/android/update"

        private const val NO_CONTENT = 204
        private const val BUFFER_BYTES = 64 * 1024
        private const val DOWNLOAD_READ_TIMEOUT_MS = 60_000L

        /** The offer a server answer makes against the installed build. */
        fun decide(update: AppUpdate, installedVersionCode: Long): AppUpdateCheck =
            if (update.isNewerThan(installedVersionCode)) AppUpdateCheck.Available(update) else AppUpdateCheck.UpToDate

        /** Whether the bytes that hash to [actual] are the release that announced [expected]. */
        fun verdict(expected: String, actual: String): ApkDownload =
            if (expected.equals(actual, ignoreCase = true)) {
                ApkDownload.Verified
            } else {
                ApkDownload.Mismatch(expected.lowercase(), actual.lowercase())
            }
    }
}

private fun ByteArray.toHex(): String {
    val digits = "0123456789abcdef"
    val out = StringBuilder(size * 2)
    for (b in this) {
        val v = b.toInt() and 0xFF
        out.append(digits[v ushr 4]).append(digits[v and 0x0F])
    }
    return out.toString()
}
