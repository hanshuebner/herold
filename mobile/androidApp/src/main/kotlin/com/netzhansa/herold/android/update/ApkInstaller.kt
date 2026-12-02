package com.netzhansa.herold.android.update

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.net.Uri
import android.os.Build
import android.provider.Settings
import com.netzhansa.herold.android.HeroldApplication
import com.netzhansa.herold.android.diag.DiagLog
import java.io.File

/**
 * Hands a verified APK to the platform's package installer
 * (REQ-AND-UPD-10..12). The install is a [PackageInstaller] session; the
 * system's own confirmation comes back to [UpdateInstallReceiver] as a
 * pending user action and is started from there.
 */
object ApkInstaller {

    /**
     * Whether this app may ask for installs. The first install needs the
     * user to allow it under "Install unknown apps".
     */
    fun mayInstall(context: Context): Boolean =
        Build.VERSION.SDK_INT < Build.VERSION_CODES.O || context.packageManager.canRequestPackageInstalls()

    /** Opens the "Install unknown apps" setting for this app. */
    fun openInstallPermissionSettings(context: Context) {
        val intent = Intent(
            Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
            Uri.parse("package:${context.packageName}"),
        ).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        context.startActivity(intent)
    }

    /** Writes [apk] into an install session and commits it. */
    fun install(context: Context, apk: File) {
        val installer = context.packageManager.packageInstaller
        val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL)
        params.setSize(apk.length())
        val sessionId = installer.createSession(params)
        installer.openSession(sessionId).use { session ->
            session.openWrite("herold.apk", 0, apk.length()).use { out ->
                apk.inputStream().use { it.copyTo(out) }
                session.fsync(out)
            }
            val status = Intent(context, UpdateInstallReceiver::class.java)
                .setAction(UpdateInstallReceiver.ACTION_STATUS)
            // Mutable: the installer adds the status and the confirmation
            // intent to it as extras.
            val flags = PendingIntent.FLAG_UPDATE_CURRENT or
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0
            val pending = PendingIntent.getBroadcast(context, sessionId, status, flags)
            session.commit(pending.intentSender)
        }
        DiagLog.i(TAG, "install session $sessionId committed for ${apk.name}")
    }

    internal const val TAG = "herold.update"
}

/**
 * The package installer's answer to a committed session: the system's
 * confirmation screen to show, or how the install ended.
 */
class UpdateInstallReceiver : BroadcastReceiver() {

    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != ACTION_STATUS) return
        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
        val updates = (context.applicationContext as HeroldApplication).container.updates
        when (status) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                @Suppress("DEPRECATION")
                val confirm: Intent? = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java)
                } else {
                    intent.getParcelableExtra(Intent.EXTRA_INTENT)
                }
                if (confirm == null) {
                    updates.installFailed("The system installer did not open.")
                    return
                }
                context.startActivity(confirm.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            }
            PackageInstaller.STATUS_SUCCESS -> DiagLog.i(ApkInstaller.TAG, "update installed")
            PackageInstaller.STATUS_FAILURE_ABORTED -> updates.installAborted()
            else -> {
                val message = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)
                DiagLog.w(ApkInstaller.TAG, "install failed with status $status: $message")
                updates.installFailed("The update was not installed" + (message?.let { ": $it" } ?: "."))
            }
        }
    }

    companion object {
        const val ACTION_STATUS = "com.netzhansa.herold.android.update.INSTALL_STATUS"
    }
}
