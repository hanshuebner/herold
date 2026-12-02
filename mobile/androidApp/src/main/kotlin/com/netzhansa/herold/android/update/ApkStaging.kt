package com.netzhansa.herold.android.update

import com.netzhansa.herold.shared.update.ApkDownload
import com.netzhansa.herold.shared.update.ApkSink
import java.io.File

/** What staging a downloaded APK ended in. Only [Ready] reaches the package installer. */
sealed interface StagedApk {
    /** [file] holds the release whose sha256 the server announced. */
    data class Ready(val file: File) : StagedApk

    /** Nothing is installed; [message] is what the bar shows. */
    data class Refused(val message: String) : StagedApk
}

/**
 * Writes a downloaded APK into [directory] and keeps it only when the
 * download verified (REQ-AND-UPD-10..12). A sha256 mismatch or a broken
 * download deletes the file, so the bytes that failed the check are
 * never handed to the package installer.
 */
class ApkStaging(private val directory: File) {

    suspend fun stage(versionName: String, download: suspend (ApkSink) -> ApkDownload): StagedApk {
        directory.mkdirs()
        // One staged APK at a time: an earlier version's file is of no use.
        directory.listFiles()?.forEach { it.delete() }
        val file = File(directory, "herold-android-$versionName.apk")
        val result = file.outputStream().buffered().use { out ->
            download { bytes, offset, length -> out.write(bytes, offset, length) }
        }
        return when (result) {
            ApkDownload.Verified -> StagedApk.Ready(file)
            is ApkDownload.Mismatch -> {
                file.delete()
                StagedApk.Refused(CHECKSUM_REFUSAL)
            }
            is ApkDownload.Failed -> {
                file.delete()
                StagedApk.Refused("The update could not be downloaded: ${result.message}")
            }
        }
    }

    companion object {
        const val CHECKSUM_REFUSAL =
            "The downloaded update does not match its checksum and was not installed."
    }
}
