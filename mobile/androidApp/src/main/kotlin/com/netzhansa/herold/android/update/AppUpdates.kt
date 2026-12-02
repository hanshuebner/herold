package com.netzhansa.herold.android.update

import android.content.Context
import androidx.annotation.VisibleForTesting
import com.netzhansa.herold.android.BuildConfig
import com.netzhansa.herold.android.SessionScope
import com.netzhansa.herold.android.diag.DiagLog
import com.netzhansa.herold.shared.update.AppUpdate
import com.netzhansa.herold.shared.update.AppUpdateCheck
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.io.File

/** Where the install the bar offers stands. */
sealed interface UpdateInstallState {
    data object Idle : UpdateInstallState

    /** The user was sent to "Install unknown apps"; the next tap continues. */
    data object NeedsPermission : UpdateInstallState

    data object Downloading : UpdateInstallState

    /** The APK is with the system installer, which asks the user to confirm. */
    data object Installing : UpdateInstallState

    data class Failed(val message: String) : UpdateInstallState
}

/**
 * The app's own update flow (REQ-AND-UPD-10..12, issue #583): the check
 * against the account server's `GET /api/v1/android/update` - on start,
 * daily through [UpdateCheckWorker] and on an `app-update` push - the
 * offer the inbox's bar renders, the announcement in the shade, and the
 * install the bar's button starts.
 */
class AppUpdates(
    private val context: Context,
    private val session: () -> SessionScope?,
    private val scope: CoroutineScope,
) {

    /**
     * The versionCode the server's release is compared with: the
     * installed build's own, unless [installedVersionCodeOverride] names
     * another.
     */
    val installedVersionCode: Long
        get() = installedVersionCodeOverride ?: BuildConfig.VERSION_CODE.toLong()

    private val _available = MutableStateFlow<AppUpdate?>(null)

    /** The release the bar offers, or null when the installed build is current. */
    val available: StateFlow<AppUpdate?> = _available.asStateFlow()

    private val _install = MutableStateFlow<UpdateInstallState>(UpdateInstallState.Idle)
    val install: StateFlow<UpdateInstallState> = _install.asStateFlow()

    private val checking = Mutex()

    /**
     * Asks the server whether a newer build exists and updates the offer.
     * A failed check keeps the last answer, so a moment without a
     * connection does not take an offer away.
     */
    suspend fun check(): AppUpdateCheck? = checking.withLock {
        val current = session() ?: return null
        val result = current.updates.check(installedVersionCode)
        when (result) {
            is AppUpdateCheck.Available -> {
                if (_available.value != result.update) {
                    DiagLog.i(TAG, "update available: ${result.update.versionName} (${result.update.versionCode})")
                }
                _available.value = result.update
                UpdateNotifier.announce(context, result.update)
            }
            AppUpdateCheck.UpToDate -> {
                _available.value = null
                _install.value = UpdateInstallState.Idle
                UpdateNotifier.withdraw(context)
            }
            is AppUpdateCheck.Failed -> DiagLog.w(TAG, "update check failed: ${result.message}")
        }
        result
    }

    /**
     * The bar's Install: the first use routes to the "Install unknown
     * apps" setting; after that the APK is downloaded, checked against
     * the announced sha256 and handed to the system installer. A
     * mismatch refuses the install and says so on the bar.
     */
    fun startInstall() {
        val update = _available.value ?: return
        val state = _install.value
        if (state == UpdateInstallState.Downloading || state == UpdateInstallState.Installing) return
        if (!ApkInstaller.mayInstall(context)) {
            _install.value = UpdateInstallState.NeedsPermission
            ApkInstaller.openInstallPermissionSettings(context)
            return
        }
        val current = session() ?: return
        _install.value = UpdateInstallState.Downloading
        scope.launch {
            val staged = ApkStaging(File(context.cacheDir, STAGING_DIR)).stage(update.versionName) { sink ->
                current.updates.download(update, sink)
            }
            when (staged) {
                is StagedApk.Refused -> {
                    DiagLog.w(TAG, "install of ${update.versionName} refused: ${staged.message}")
                    _install.value = UpdateInstallState.Failed(staged.message)
                }
                is StagedApk.Ready -> {
                    _install.value = UpdateInstallState.Installing
                    runCatching { ApkInstaller.install(context, staged.file) }
                        .onFailure { installFailed("The update could not be handed to the installer: ${it.message}") }
                }
            }
        }
    }

    /** The installer refused or failed; the bar says why and offers the install again. */
    fun installFailed(message: String) {
        _install.value = UpdateInstallState.Failed(message)
    }

    /** The user cancelled the system's confirmation; the offer stays. */
    fun installAborted() {
        _install.value = UpdateInstallState.Idle
    }

    companion object {
        private const val TAG = "herold.update"
        private const val STAGING_DIR = "updates"

        /**
         * The installed versionCode the instrumented run compares with.
         * Its runner pins it above every release before the application
         * starts, so the dev instance's release offers no bar to the
         * suites that do not exercise it; the update acceptance check
         * sets it below and equal to the served release.
         */
        @Volatile
        @VisibleForTesting
        var installedVersionCodeOverride: Long? = null
    }
}
