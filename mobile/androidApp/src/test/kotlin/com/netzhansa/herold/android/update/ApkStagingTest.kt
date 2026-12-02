package com.netzhansa.herold.android.update

import com.netzhansa.herold.shared.update.ApkDownload
import com.netzhansa.herold.shared.update.AppUpdateClient
import kotlinx.coroutines.runBlocking
import java.io.File
import java.nio.file.Files
import java.security.MessageDigest
import kotlin.test.AfterTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertIs
import kotlin.test.assertTrue

/**
 * The install gate of the update flow (issue #583, REQ-AND-UPD-10..12): the
 * APK reaches the package installer only when its bytes hash to the
 * sha256 the server announced. A mismatch refuses the install with a
 * message for the bar and leaves no file behind.
 */
class ApkStagingTest {

    private val directory: File = Files.createTempDirectory("apk-staging").toFile()

    private val apk = ByteArray(200_000) { (it * 31 + 7).toByte() }

    @AfterTest
    fun cleanUp() {
        directory.deleteRecursively()
    }

    private fun sha256(bytes: ByteArray): String =
        MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }

    /** Streams [apk] in chunks, as the download does, and judges it against [announced]. */
    private fun stage(announced: String): StagedApk = runBlocking {
        ApkStaging(directory).stage("99.0.0") { sink ->
            apk.toList().chunked(8_192).forEach { chunk ->
                val bytes = chunk.toByteArray()
                sink.write(bytes, 0, bytes.size)
            }
            AppUpdateClient.verdict(announced, sha256(apk))
        }
    }

    @Test
    fun matchingBytesAreReadyToInstall() {
        val staged = assertIs<StagedApk.Ready>(stage(sha256(apk)))
        assertTrue(staged.file.readBytes().contentEquals(apk))
    }

    @Test
    fun aSha256MismatchRefusesTheInstallAndDropsTheFile() {
        val wrong = "0".repeat(64)
        val refused = assertIs<StagedApk.Refused>(stage(wrong))
        assertEquals(ApkStaging.CHECKSUM_REFUSAL, refused.message)
        assertFalse(File(directory, "herold-android-99.0.0.apk").exists(), "the refused APK is still on disk")
        assertEquals(0, directory.listFiles()?.size ?: 0)
    }

    @Test
    fun aFailedDownloadRefusesTheInstall() {
        val refused = runBlocking {
            ApkStaging(directory).stage("99.0.0") { ApkDownload.Failed("connection reset") }
        }
        assertIs<StagedApk.Refused>(refused)
        assertEquals(0, directory.listFiles()?.size ?: 0)
    }
}
