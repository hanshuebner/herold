package com.netzhansa.herold.shared.update

import com.netzhansa.herold.shared.auth.BearerCalls
import com.netzhansa.herold.shared.auth.FakeHttp
import com.netzhansa.herold.shared.auth.TokenProvider
import com.netzhansa.herold.shared.auth.respondJson
import io.ktor.client.engine.mock.respond
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import io.ktor.utils.io.ByteReadChannel
import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertNull
import kotlin.test.assertTrue

/**
 * The client half of the update flow (issue #583, REQ-AND-UPD-10..12): the
 * versionCode comparison that decides whether a bar is offered, and the
 * sha256 check that decides whether downloaded bytes may be installed.
 */
class AppUpdateClientTest {

    private object Tokens : TokenProvider {
        override suspend fun accessToken(): String = "hk_access"
        override suspend fun refreshAfterUnauthorized(staleToken: String): String? = null
    }

    private val apk = "not really an apk, but bytes all the same".encodeToByteArray()

    /** sha256 of [apk], as `sha256sum` prints it. */
    private val apkSha = sha256Hex(apk)

    private fun updateBody(versionCode: Long, sha: String = apkSha) =
        """{"versionName":"99.0.0","versionCode":$versionCode,"sha256":"$sha","downloadUrl":"/api/v1/android/update/apk"}"""

    private fun client(handler: suspend io.ktor.client.engine.mock.MockRequestHandleScope.(
        io.ktor.client.request.HttpRequestData,
    ) -> io.ktor.client.request.HttpResponseData): AppUpdateClient {
        val http = FakeHttp.client(handler)
        return AppUpdateClient(http, "https://mail.example/", Tokens, BearerCalls(Tokens))
    }

    @Test
    fun aHigherVersionCodeIsOffered() = runTest {
        val check = client { request ->
            assertEquals("/api/v1/android/update", request.url.encodedPath)
            assertEquals("Bearer hk_access", request.headers[HttpHeaders.Authorization])
            respondJson(updateBody(990000))
        }.check(installedVersionCode = 1105)
        val available = assertIs<AppUpdateCheck.Available>(check)
        assertEquals("99.0.0", available.update.versionName)
        assertEquals(990000, available.update.versionCode)
    }

    @Test
    fun anEqualVersionCodeOffersNothing() = runTest {
        val check = client { respondJson(updateBody(990000)) }.check(installedVersionCode = 990000)
        assertEquals(AppUpdateCheck.UpToDate, check)
    }

    @Test
    fun aLowerVersionCodeOffersNothing() = runTest {
        val check = client { respondJson(updateBody(1104)) }.check(installedVersionCode = 1105)
        assertEquals(AppUpdateCheck.UpToDate, check)
    }

    @Test
    fun noContentOffersNothing() = runTest {
        val check = client { respond("", HttpStatusCode.NoContent) }.check(installedVersionCode = 1)
        assertEquals(AppUpdateCheck.UpToDate, check)
    }

    @Test
    fun anAnswerWithoutAUsableSha256OffersNothing() = runTest {
        assertNull(AppUpdate.parse(updateBody(990000, sha = "abc")))
        val check = client { respondJson(updateBody(990000, sha = "abc")) }.check(installedVersionCode = 1)
        assertIs<AppUpdateCheck.Failed>(check)
    }

    @Test
    fun matchingBytesAreVerified() = runTest {
        val written = mutableListOf<Byte>()
        val update = assertIs<AppUpdateCheck.Available>(
            AppUpdateClient.decide(AppUpdate.parse(updateBody(990000))!!, 1),
        ).update
        val result = client { request ->
            assertEquals("https://mail.example/api/v1/android/update/apk", request.url.toString())
            respond(
                ByteReadChannel(apk),
                HttpStatusCode.OK,
                headersOf(HttpHeaders.ContentType, "application/vnd.android.package-archive"),
            )
        }.download(update) { bytes, offset, length -> written += bytes.copyOfRange(offset, offset + length).toList() }
        assertEquals(ApkDownload.Verified, result)
        assertTrue(written.toByteArray().contentEquals(apk))
    }

    @Test
    fun aSha256MismatchRefusesTheInstall() = runTest {
        val announced = "0".repeat(64)
        val update = AppUpdate.parse(updateBody(990000, sha = announced))!!
        val result = client {
            respond(ByteReadChannel(apk), HttpStatusCode.OK)
        }.download(update) { _, _, _ -> }
        val mismatch = assertIs<ApkDownload.Mismatch>(result)
        assertEquals(announced, mismatch.expected)
        assertEquals(apkSha, mismatch.actual)
    }

    @Test
    fun aRefusedDownloadIsNotVerified() = runTest {
        val update = AppUpdate.parse(updateBody(990000))!!
        val result = client { respond("", HttpStatusCode.NotFound) }.download(update) { _, _, _ -> }
        assertIs<ApkDownload.Failed>(result)
    }

    @Test
    fun theDigestIsSha256() {
        // FIPS 180-2 appendix B.1.
        assertEquals(
            "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
            sha256Hex("abc".encodeToByteArray()),
        )
    }

    private fun sha256Hex(bytes: ByteArray): String {
        val digest = newSha256()
        digest.update(bytes, 0, bytes.size)
        return digest.finish().joinToString("") { (it.toInt() and 0xFF).toString(16).padStart(2, '0') }
    }
}
